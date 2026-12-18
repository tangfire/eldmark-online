package main

// M6-2B §7.3 — the Go ChatText port must match the ORIGINAL ChatText
// output exactly: testdata/chat_sanitize.json is generated from the
// hand-written inputs by godot-client/tools/gen_chat_fixtures.gd (which
// runs the reference implementation), and Godot's own
// tests/test_chat_sanitize.gd re-asserts the same file in-engine.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf8"
)

type chatFixtureCase struct {
	Name       string `json:"name"`
	Input      string `json:"input"`
	Clean      string `json:"clean"`
	Sanitize   string `json:"sanitize"`
	Bytes      int    `json:"bytes"`
	PublicLink bool   `json:"public_link"`
	BytesRule  bool   `json:"bytes_rule"`
}

type chatFixtureFile struct {
	Cases []chatFixtureCase `json:"cases"`
}

func loadChatFixtures(t *testing.T) []chatFixtureCase {
	t.Helper()
	path := filepath.Join("..", "testdata", "chat_sanitize.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixtures: %v (run godot-client/tools/gen_chat_fixtures.gd first)", err)
	}
	var doc chatFixtureFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse fixtures: %v", err)
	}
	if len(doc.Cases) == 0 {
		t.Fatal("no fixture cases")
	}
	return doc.Cases
}

func TestChatCleanMatchesOriginalChatText(t *testing.T) {
	for _, tc := range loadChatFixtures(t) {
		got := chatClean(tc.Input)
		if got != tc.Clean {
			t.Errorf("%s: clean = %q, original = %q", tc.Name, got, tc.Clean)
		}
		gotSan := chatSanitize(tc.Input)
		if gotSan != tc.Sanitize {
			t.Errorf("%s: sanitize = %q, original = %q", tc.Name, gotSan, tc.Sanitize)
		}
		// Idempotence (the original documents it; the fixture doubles as
		// the proof that our pipeline reaches the same fixpoint).
		if again := chatClean(got); again != got {
			t.Errorf("%s: not idempotent: %q -> %q", tc.Name, got, again)
		}
	}
}

func TestChatLimitsAndRules(t *testing.T) {
	for _, tc := range loadChatFixtures(t) {
		switch tc.Name {
		case "max_255_ok":
			if p := chatCheck(tc.Input); p != chatOK {
				t.Errorf("255 code points must be OK, got %v", p)
			}
			if !chatWithinBytes(tc.Input) {
				t.Errorf("255 ASCII bytes must fit the768 byte rule")
			}
		case "max_256_too_long":
			if p := chatCheck(tc.Input); p != chatTooLong {
				t.Errorf("256 code points must be TOO_LONG, got %v", p)
			}
			if got := chatSanitize(tc.Input); got != "" {
				t.Errorf("over-limit sanitize must be empty, got %q", got)
			}
		case "empty":
			if p := chatCheck(tc.Input); p != chatEmpty {
				t.Errorf("empty must be EMPTY, got %v", p)
			}
		}
		if tc.BytesRule && chatWithinBytes(tc.Input) {
			t.Errorf("%s: %d bytes must exceed the768 byte rule", tc.Name, tc.Bytes)
		}
		if !tc.BytesRule && tc.Bytes > chatMaxBytes && chatWithinBytes(tc.Input) {
			t.Errorf("%s: %d bytes claimed over the limit but passed", tc.Name, tc.Bytes)
		}
		// The code point count口径:255 by runes, never by bytes.
		if runes := utf8.RuneCountInString(tc.Input); tc.Name == "max_255_ok" && runes != 255 {
			t.Fatalf("fixture drifted: max_255_ok has %d runes", runes)
		}
	}
}

func TestChatHasLinkShapes(t *testing.T) {
	for _, tc := range loadChatFixtures(t) {
		if got := chatHasLink(tc.Clean); got != tc.PublicLink {
			t.Errorf("%s: chatHasLink(%q) = %v, want %v", tc.Name, tc.Clean, got, tc.PublicLink)
		}
	}
}
