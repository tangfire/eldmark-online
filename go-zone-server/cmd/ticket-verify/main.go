// Command ticket-verify checks a join ticket offline and, with -connect,
// performs the real UDP AUTH handshake against a running Go Zone. It is the
// glue check for the Nakama -> Go Zone control-plane flow.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/auth"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/protocol"
)

func main() {
	var (
		key     = flag.String("key", os.Getenv("ZONE_TICKET_KEY"), "HMAC ticket key (env ZONE_TICKET_KEY)")
		zoneID  = flag.String("zone-id", "vado_gris", "expected zone id")
		connect = flag.String("connect", "", "zone UDP address to authenticate against (e.g. 127.0.0.1:24700)")
	)
	flag.Parse()
	if flag.NArg() != 1 || *key == "" {
		fmt.Fprintln(os.Stderr, "usage: ticket-verify -key K [-zone-id Z] [-connect host:port] TICKET")
		os.Exit(2)
	}
	ticket := flag.Arg(0)

	claims, err := auth.Verify(ticket, []byte(*key), time.Now(), *zoneID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "verify failed: %v\n", err)
		os.Exit(1)
	}
	out, _ := json.Marshal(claims)
	fmt.Printf("ticket OK: %s\n", out)

	if *connect == "" {
		return
	}

	// Real handshake against the zone.
	addr, err := net.ResolveUDPAddr("udp", *connect)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	conn, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer conn.Close()

	authPkt, err := protocol.EncodeAuth(protocol.Header{
		Magic: protocol.Magic, Version: protocol.Version, Type: protocol.MsgAuth,
	}, protocol.Auth{Ticket: []byte(ticket), ClientNonce: uint64(time.Now().UnixNano())})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if _, err := conn.Write(authPkt); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 2048)
	n, err := conn.Read(buf)
	if err != nil {
		fmt.Fprintf(os.Stderr, "no reply from zone: %v\n", err)
		os.Exit(1)
	}
	hdr, err := protocol.DecodeHeader(buf[:n])
	if err != nil {
		fmt.Fprintf(os.Stderr, "bad reply: %v\n", err)
		os.Exit(1)
	}
	switch hdr.Type {
	case protocol.MsgWelcome:
		_, w, err := protocol.DecodeWelcome(buf[:n])
		if err != nil {
			fmt.Fprintf(os.Stderr, "bad welcome: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("WELCOME: zone=%s tick=%d sim=%d name=%q\n", w.ZoneID, w.ServerTick, w.SimVersion, w.Name)
	case protocol.MsgReject:
		_, r, err := protocol.DecodeReject(buf[:n])
		if err != nil {
			fmt.Fprintf(os.Stderr, "bad reject: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("REJECT: code=%d reason=%q\n", r.Code, r.Reason)
		os.Exit(1)
	default:
		fmt.Fprintf(os.Stderr, "unexpected message type %s\n", protocol.FormatType(hdr.Type))
		os.Exit(1)
	}
}
