package textutil

import (
	"testing"
	"unicode/utf8"
)

func TestTruncateUTF8(t *testing.T) {
	cases := []struct {
		s    string
		max  int
		want string
	}{
		{"abc", 5, "abc"},
		{"abc", 3, "abc"},
		{"abcdef", 3, "abc"},
		{"abc", 0, ""},
		{"abc", -1, ""},
		{"", 4, ""},
		{"aé", 2, "a"},   // é is 2 bytes; the cut lands inside it
		{"aé", 3, "aé"},  // exactly on the end
		{"a€b", 2, "a"},  // € is 3 bytes
		{"a€b", 3, "a"},  // still inside €
		{"a€b", 4, "a€"}, // just after €
		{"😀x", 3, ""},    // 4-byte rune wider than max
		{"😀x", 4, "😀"},
		{"日本語", 7, "日本"},
	}
	for _, tc := range cases {
		if got := TruncateUTF8(tc.s, tc.max); got != tc.want {
			t.Errorf("TruncateUTF8(%q, %d) = %q, want %q", tc.s, tc.max, got, tc.want)
		}
		got, cut := HeadBytes(tc.s, tc.max)
		if got != tc.want || cut != (len(tc.s) > max(tc.max, 0)) {
			t.Errorf("HeadBytes(%q, %d) = %q, %v", tc.s, tc.max, got, cut)
		}
	}
}

// The copies TruncateUTF8 replaced, verbatim, so each call site provably keeps
// its output: lifecycle and chat backed up with utf8.RuneStart, session and
// trackerintake walked runes with range.
func oldLifecycle(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

func oldTrackerIntake(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		cut = i
	}
	return s[:cut]
}

func oldSession(in string, limit int) (string, bool) {
	if len(in) <= limit {
		return in, false
	}
	end := 0
	for i := range in {
		if i > limit {
			break
		}
		end = i
	}
	if end == 0 {
		end = limit
	}
	return in[:end], true
}

// The chat copy (truncateUTF8Head) was byte-for-byte oldLifecycle.

func TestTruncateUTF8MatchesReplacedCopies(t *testing.T) {
	inputs := []string{"", "plain ascii text", "aé€😀日本語z", "😀😀😀", "€a€b€", "é"}
	for _, s := range inputs {
		for limit := 0; limit <= len(s)+1; limit++ {
			got := TruncateUTF8(s, limit)
			if want := oldLifecycle(s, limit); got != want {
				t.Errorf("lifecycle/chat (%q, %d): %q, old %q", s, limit, got, want)
			}
			if want := oldTrackerIntake(s, limit); got != want {
				t.Errorf("trackerintake (%q, %d): %q, old %q", s, limit, got, want)
			}
			head, cut := HeadBytes(s, limit)
			oldHead, oldCut := oldSession(s, limit)
			if cut != oldCut {
				t.Errorf("session cut (%q, %d): %v, old %v", s, limit, cut, oldCut)
			}
			// The old session copy fell back to a raw byte cut when the first
			// rune was wider than the limit, returning invalid UTF-8. Its limits
			// are hundreds of KiB, so that never ran; elsewhere it must match.
			if utf8.ValidString(oldHead) && head != oldHead {
				t.Errorf("session (%q, %d): %q, old %q", s, limit, head, oldHead)
			}
			if !utf8.ValidString(head) {
				t.Errorf("(%q, %d) returned invalid UTF-8 %q", s, limit, head)
			}
		}
	}
}
