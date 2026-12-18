package main

import (
	"testing"
	"time"
)

// goldenTicket is the cross-repo compatibility contract: the Go Zone verifier
// (go-zone-server/internal/auth) pins the same vector in its own test, so any
// change to the claim encoding must break one of the two suites.
const goldenTicket = "eyJ1aWQiOiJ1c2VyLTEiLCJjaWQiOiJjaGFyLTEiLCJuYW1lIjoiQW5hIiwiem9uZSI6InZhZG9fZ3JpcyIsImlhdCI6MTcwMDAwMDAwMCwiZXhwIjoxNzAwMDAwMDMwLCJuIjoiZ29sZGVuLW5vbmNlLTAwMDEiLCJwdiI6MiwicmwiOjEsImNyIjoiY3JfZ29sZGVudmVjdG9yMDEifQ.VOjdeqmGE10oiLAZ0n1eSSVZQNxgAPH-BdRmFXVVv_Q"

func TestGoldenVector(t *testing.T) {
	c := ticketClaims{
		UserID: "user-1", CharacterID: "char-1", CharacterName: "Ana",
		ZoneID: "vado_gris", IssuedAt: 1700000000, ExpiresAt: 1700000030,
		Nonce: "golden-nonce-0001", Protocol: 2,
		Realm: 1, CharRef: "cr_goldenvector01",
	}
	tok, err := signTicket(c, []byte("golden-ticket-key-0123456789"))
	if err != nil {
		t.Fatal(err)
	}
	if tok != goldenTicket {
		t.Fatalf("golden vector changed: got %s want %s", tok, goldenTicket)
	}
}

func TestSignTicketShape(t *testing.T) {
	c := ticketClaims{
		UserID: "u", CharacterID: "c", CharacterName: "N",
		ZoneID: "z", IssuedAt: time.Now().Unix(), ExpiresAt: time.Now().Add(30 * time.Second).Unix(),
		Nonce: "n1", Protocol: 1,
	}
	tok, err := signTicket(c, []byte("key"))
	if err != nil {
		t.Fatal(err)
	}
	if len(tok) < 40 || tok[0] == '.' {
		t.Fatalf("malformed token %q", tok)
	}
}
