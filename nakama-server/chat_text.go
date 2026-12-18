package main

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// M6-2B §7.3 — Go port of the original ChatText (eldmark-original
// scripts/shared/social/chat_text.gd), the reference implementation.
// The pipeline order, constants and semantics are identical:
//
//	other-spaces → strip invisibles → strip BBCode/brackets → drop
//	baseless marks → cap marks per base → collapse spaces → cap graphemes
//
// Shared fixtures: testdata/chat_sanitize.json is GENERATED from
// chat_sanitize_inputs.json by godot-client/tools/gen_chat_fixtures.gd
// using the ORIGINAL ChatText; chat_text_test.go asserts this port
// against the same file (and Godot's own test re-asserts it in engine).
//
// Porting notes (Unicode counting口径):
//   -255 counts CODE POINTS (utf8.RuneCountInString == Godot
//     String.length()); 768 counts UTF-8 BYTES (enforced by chat_send,
//     not by sanitize — mirrors the original transport limit).
//   - Go has no unicode.Cn table: unassigned code points are exactly the
//     complement of "printable" outside the assigned non-print categories
//     (Cc/Cf/Co/Cs/Zl/Zp), so `!unicode.IsPrint` covers them — every
//     assigned non-print rune IS in those categories, and every Zs except
//     U+0020 is already converted to a space in step 1 (the full Zs set
//     minus0x20 is in the space table).
//   - Default_Ignorable (PCRE2 \p{DI}) is embedded as an explicit range
//     table (Unicode derived property; see chatDefaultIgnorable).
//   - \X grapheme clusters come from github.com/rivo/uniseg (UAX#29),
//     vendored; the original's long-run gate is kept so plain text never
//     pays the walk.

const (
	// chatMaxChars is the message limit in code points (SOC-03).
	chatMaxChars = 255
	// chatMaxBytes is the message limit in UTF-8 bytes (SOC-03).
	chatMaxBytes = 768
	// chatMaxMarksPerBase consecutive combining marks kept per base.
	chatMaxMarksPerBase = 4
	// chatMaxCodePointsPerGrapheme = letter + its marks (original
	// ChatText.MAX_CODE_POINTS_PER_GRAPHEME).
	chatMaxCodePointsPerGrapheme = 1 + chatMaxMarksPerBase
)

// chatProblem mirrors ChatText.Problem.
type chatProblem int

const (
	chatOK      chatProblem = 0
	chatEmpty   chatProblem = 1
	chatTooLong chatProblem = 2
)

// chatProblemText is the original Spanish feedback (shared with the
// client's ChatText.problem_text).
func chatProblemText(p chatProblem) string {
	switch p {
	case chatEmpty:
		return "El mensaje está vacío."
	case chatTooLong:
		return "El mensaje es demasiado largo (255 caracteres como máximo)."
	}
	return ""
}

// chatOtherSpaces: the original _SPACES table minus the normal space
// (tab, line breaks, NBSP, ogham, en/em spaces, …, Braille blank, ideographic
// space) — they all collapse into a normal space BEFORE stripping, so the
// Cc/Cs family members among them are converted, not removed.
var chatOtherSpaces = map[rune]bool{
	0x09: true, 0x0A: true, 0x0B: true, 0x0C: true, 0x0D: true,
	0xA0: true, 0x1680: true,
	0x2000: true, 0x2001: true, 0x2002: true, 0x2003: true, 0x2004: true,
	0x2005: true, 0x2006: true, 0x2007: true, 0x2008: true, 0x2009: true,
	0x200A: true, 0x202F: true, 0x205F: true, 0x2800: true, 0x3000: true,
}

// chatDefaultIgnorable is Unicode's Default_Ignorable_Code_Point set
// (PCRE2 \p{DI}), embedded as ranges. Members that are already invisible
// (Cf etc.) are covered by !IsPrint as well; the ones that matter here
// are the PRINTABLE ignorables: U+034F, the Hangul fillers, the Khmer
// inherent vowels, the Mongolian variation selectors, U+3164, U+FFA0 and
// the variation selectors U+FE00–FE0F (U+FE0F itself is excepted below,
// like the original (?!\x{FE0F}) guard — it requests the color emoji).
var chatDefaultIgnorableRanges = [][2]rune{
	{0x00AD, 0x00AD}, {0x034F, 0x034F}, {0x061C, 0x061C},
	{0x115F, 0x1160}, {0x17B4, 0x17B5}, {0x180B, 0x180E},
	{0x200B, 0x200F}, {0x202A, 0x202E}, {0x2060, 0x206F},
	{0x3164, 0x3164}, {0xFE00, 0xFE0F}, {0xFEFF, 0xFEFF},
	{0xFFA0, 0xFFA0}, {0xFFF0, 0xFFF8},
	{0x1BCA0, 0x1BCA3}, {0x1D173, 0x1D17A}, {0xE0000, 0xE007F},
}

func chatDefaultIgnorable(r rune) bool {
	for _, rg := range chatDefaultIgnorableRanges {
		if r >= rg[0] && r <= rg[1] {
			return true
		}
	}
	return false
}

// chatNeedsWork mirrors the original fast-path pattern: printable ASCII
// (no brackets), no leading/trailing space, no doubled space.
func chatNeedsWork(s string) bool {
	if s == "" {
		return false
	}
	rs := []rune(s)
	if rs[0] == ' ' || rs[len(rs)-1] == ' ' {
		return true
	}
	prevSpace := false
	for _, r := range rs {
		if r == ' ' {
			if prevSpace {
				return true
			}
			prevSpace = true
			continue
		}
		prevSpace = false
		if r < 0x20 || r > 0x7E {
			return true
		}
		if r == '[' || r == ']' {
			return true
		}
	}
	return false
}

// chatClean is ChatText.clean: sanitizing WITHOUT the length check,
// idempotent (clean(clean(x)) == clean(x)).
func chatClean(text string) string {
	if !chatNeedsWork(text) {
		return text
	}
	rs := []rune(text)
	rs = chatConvertSpaces(rs)
	rs = chatStripInvisible(rs)
	rs = chatStripMarkup(rs)
	rs = chatDropBaselessMarks(rs)
	rs = chatCapMarks(rs)
	rs = chatCollapseSpaces(rs)
	rs = chatCapGraphemes(rs)
	return string(rs)
}

// chatSanitize is ChatText.sanitize: clean + the255 code point limit
// (empty when over — the caller's check() reports which of the two).
func chatSanitize(text string) string {
	cleaned := chatClean(text)
	if utf8.RuneCountInString(cleaned) > chatMaxChars {
		return ""
	}
	return cleaned
}

// chatCheck is ChatText.check.
func chatCheck(text string) chatProblem {
	cleaned := chatClean(text)
	if cleaned == "" {
		return chatEmpty
	}
	if utf8.RuneCountInString(cleaned) > chatMaxChars {
		return chatTooLong
	}
	return chatOK
}

// chatConvertSpaces step1a: tab/breaks/Unicode spaces/Braille → space.
func chatConvertSpaces(rs []rune) []rune {
	out := make([]rune, len(rs))
	changed := false
	for i, r := range rs {
		if chatOtherSpaces[r] {
			out[i] = ' '
			changed = true
			continue
		}
		out[i] = r
	}
	if !changed {
		return rs
	}
	return out
}

// chatStripInvisible step1b: !IsPrint (Cc/Cf/Co/Cs/Cn/Zl/Zp — see the
// porting notes) plus Default_Ignorable and the replacement characters;
// U+FE0F is always kept (color emoji request).
func chatStripInvisible(rs []rune) []rune {
	out := make([]rune, 0, len(rs))
	for _, r := range rs {
		if r == 0xFE0F {
			out = append(out, r)
			continue
		}
		if !unicode.IsPrint(r) || chatDefaultIgnorable(r) ||
			r == 0xFFFC || r == 0xFFFD {
			continue
		}
		out = append(out, r)
	}
	return out
}

// chatStripMarkup step2: single linear pass — every ']' drops back to
// the last unmatched '[' (content included), stray ']' drop alone, and
// any surviving '[' (never closed) is removed at the end. Identical to
// repeatedly removing the innermost pair, in O(n).
func chatStripMarkup(rs []rune) []rune {
	hasOpen, hasClose := false, false
	for _, r := range rs {
		if r == '[' {
			hasOpen = true
		}
		if r == ']' {
			hasClose = true
		}
	}
	if !hasOpen && !hasClose {
		return rs
	}
	kept := make([]rune, 0, len(rs))
	open := make([]int, 0, 8) // positions in kept of still-open '['
	for _, r := range rs {
		if r == ']' {
			if len(open) > 0 {
				kept = kept[:open[len(open)-1]]
				open = open[:len(open)-1]
			}
			continue
		}
		if r == '[' {
			open = append(open, len(kept))
		}
		kept = append(kept, r)
	}
	out := make([]rune, 0, len(kept))
	for _, r := range kept {
		if r == '[' {
			continue
		}
		out = append(out, r)
	}
	return out
}

func chatIsMark(r rune) bool {
	return unicode.Is(unicode.M, r)
}

// chatDropBaselessMarks step3a: `(^| )\p{M}+` → keep the separator.
func chatDropBaselessMarks(rs []rune) []rune {
	out := make([]rune, 0, len(rs))
	for i := 0; i < len(rs); {
		if chatIsMark(rs[i]) && (i == 0 || rs[i-1] == ' ') {
			for i < len(rs) && chatIsMark(rs[i]) {
				i++
			}
			continue
		}
		out = append(out, rs[i])
		i++
	}
	return out
}

// chatCapMarks step3b: `(\p{M}{4})\p{M}+` → keep the first four of any
// longer run (the "zalgo" bound — a letter with ~250 marks hangs Godot
// 4.7.2's layout on the receiving side).
func chatCapMarks(rs []rune) []rune {
	out := make([]rune, 0, len(rs))
	for i := 0; i < len(rs); {
		if !chatIsMark(rs[i]) {
			out = append(out, rs[i])
			i++
			continue
		}
		runStart := i
		for i < len(rs) && chatIsMark(rs[i]) {
			i++
		}
		run := rs[runStart:i]
		if len(run) > chatMaxMarksPerBase {
			run = run[:chatMaxMarksPerBase]
		}
		out = append(out, run...)
	}
	return out
}

// chatCollapseSpaces step4: `\x2{,}` → single space, then trim edges.
func chatCollapseSpaces(rs []rune) []rune {
	out := make([]rune, 0, len(rs))
	prevSpace := false
	for _, r := range rs {
		if r == ' ' {
			if prevSpace {
				continue
			}
			prevSpace = true
			out = append(out, r)
			continue
		}
		prevSpace = false
		out = append(out, r)
	}
	for len(out) > 0 && out[0] == ' ' {
		out = out[1:]
	}
	for len(out) > 0 && out[len(out)-1] == ' ' {
		out = out[:len(out)-1]
	}
	return out
}

// chatCapGraphemes step5: cap every UAX#29 cluster to five code points.
// The original's gate is kept: only walk the text grapheme by grapheme
// when a run of at least five consecutive runes above U+02FF exists
// (nothing that combines sits below it — accented Spanish never pays).
func chatCapGraphemes(rs []rune) []rune {
	if !chatNeedsLongRun(rs) {
		return rs
	}
	var out []rune
	g := uniseg.NewGraphemes(string(rs))
	for g.Next() {
		cluster := g.Str()
		if utf8.RuneCountInString(cluster) <= chatMaxCodePointsPerGrapheme {
			out = append(out, []rune(cluster)...)
			continue
		}
		count := 0
		for _, r := range cluster {
			out = append(out, r)
			count++
			if count == chatMaxCodePointsPerGrapheme {
				break
			}
		}
	}
	return out
}

// chatNeedsLongRun reports a run of >=5 consecutive runes above U+02FF
// (the original `_LONG_RUN_PATTERN` gate).
func chatNeedsLongRun(rs []rune) bool {
	run := 0
	for _, r := range rs {
		if r > 0x2FF {
			run++
			if run >= chatMaxCodePointsPerGrapheme {
				return true
			}
			continue
		}
		run = 0
	}
	return false
}

// chatWithinBytes is the SOC-03 transport limit (768 UTF-8 bytes),
// enforced alongside the code point limit by chat_send (the original
// enforces it in the encode/decode layer, not in ChatText).
func chatWithinBytes(s string) bool {
	return len(s) <= chatMaxBytes
}

// chatHasLink reports the public-channel link shape (SOC-27): a scheme
// (http:// https://) or a www. prefix, case-insensitive. Public channels
// refuse such messages (documented in CHAT_MIGRATION §7.3).
func chatHasLink(s string) bool {
	lower := strings.ToLower(s)
	return strings.Contains(lower, "http://") ||
		strings.Contains(lower, "https://") ||
		strings.Contains(lower, "www.")
}
