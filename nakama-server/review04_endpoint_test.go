package main

// M6-2C-05 finding2 — the REAL cross-language loop: a live Godot
// ProbeEndpoint (started by the acceptance driver; its fresh address
// read from review_addr.txt and exported as REVIEW_ENDPOINT) must
//
//  1. answer Go's defaultStatusFetch with a status line Go's own HTTP
//     parser accepts and a payload defaultStatusFetch decodes into the
//     right zone + samples, and
//  2. answer a malformed request with a status line the SAME parser
//     accepts and the status code400.
//
// The fixed-string diagnostic of the review ("HTTP/1.1200 OK" parsed
// by hand) is gone: wrong formats are now rejected by construction,
// against the real serialization. A missing address SKIPS — the
// acceptance run always sets it, and a skip is reported as NOT RUN,
// never as a pass.

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestReview04GodotLive(t *testing.T) {
	addr := os.Getenv("REVIEW_ENDPOINT")
	if addr == "" {
		t.Skip("REVIEW_ENDPOINT not set — launch the Godot endpoint first (not a pass)")
	}
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("requires a loopback endpoint, got %q", addr)
	}

	//1. success path: the Go production fetch parses the samples
	resp, err := defaultStatusFetch(addr, []byte("test"))
	if err != nil {
		t.Fatalf("defaultStatusFetch: %v", err)
	}
	if resp.ZoneID != "z1" || len(resp.Samples) != 1 {
		t.Fatalf("payload = %+v, want zone z1 with exactly1 sample", resp)
	}

	//2. error path: an unparseable body must come back as a status
	//    line net/http itself accepts (a malformed status line makes
	//    http.Post fail outright) with code400
	bad, err := http.Post("http://"+addr+"/party_status",
		"application/json", strings.NewReader("{not json"))
	if err != nil {
		t.Fatalf("malformed request: the response must still be HTTP-parseable: %v", err)
	}
	defer bad.Body.Close()
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed request status = %d, want400", bad.StatusCode)
	}
}
