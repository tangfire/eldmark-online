package control

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
)

type reviewTransport func(*http.Request) (*http.Response, error)

func (f reviewTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// Exercise the production request/response path, including the default HTTP RPC envelope.
func TestReview04HeartbeatHTTP(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start bool
		inner string
		want  int
	}{
		{"join", false, `{"ok":true,"party_rosters":[{"party_id":"8","leader":"a","members":["a","b"]}]}`, 1},
		{"clear", true, `{"ok":true,"party_rosters":[]}`, 0},
		{"legacy", true, `{"ok":true}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New("localhost:1", "", []byte("fixture"), "z1", "localhost", 24700, 1, 32, time.Second, nil, slog.Default())
			r.token = "fixture"
			if tc.start {
				r.rosters = []PartyRosterSync{{PartyID: "7", Leader: "a", Members: []string{"a", "b"}}}
			}
			r.client.Transport = reviewTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/v2/rpc/zone_heartbeat" {
					t.Fatal(req.URL.Path)
				}
				enc := json.NewDecoder(req.Body)
				var body string
				if req.URL.Query().Has("unwrap") {
					b, e := io.ReadAll(req.Body)
					if e != nil {
						t.Fatal(e)
					}
					body = string(b)
				} else if err := enc.Decode(&body); err != nil {
					t.Fatal(err)
				}
				var h Heartbeat
				if err := json.Unmarshal([]byte(body), &h); err != nil || h.ZoneID != "z1" {
					t.Fatal("bad request shape", err)
				}
				raw := tc.inner
				if !req.URL.Query().Has("unwrap") {
					b, _ := json.Marshal(map[string]string{"payload": raw})
					raw = string(b)
				}
				t.Logf("response=%s", raw)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw))}, nil
			})
			r.beat()
			got := RosterParties(r.Rosters())
			if len(got) != tc.want {
				t.Fatalf("kill input %v: got %d parties, want %d", got, len(got), tc.want)
			}
		})
	}
}
