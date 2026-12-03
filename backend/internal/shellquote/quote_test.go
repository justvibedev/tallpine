package shellquote

import (
	"os/exec"
	"strings"
	"testing"
)

// The copies Single replaced, verbatim. tmux, githubcreds and shellterm used
// the backslash-escaped quote; session_manager, review, agentlaunch and the codex hook
// used `'"'"'`.
func oldBackslash(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
func oldDoubleQ(s string) string   { return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'" }

var cases = []struct{ in, want string }{
	{"", `''`},
	{"plain", `'plain'`},
	{"two words", `'two words'`},
	{"it's", `'it'\''s'`},
	{"''", `''\'''\'''`},
	{`$HOME`, `'$HOME'`},
	{"$(id) `id`", "'$(id) `id`'"},
	{`back\slash "dq"`, `'back\slash "dq"'`},
	{"/Applications/My App.app/tallpine", `'/Applications/My App.app/tallpine'`},
	{"line\nbreak", "'line\nbreak'"},
	{"ünï €", "'ünï €'"},
}

func TestSingle(t *testing.T) {
	for _, tc := range cases {
		if got := Single(tc.in); got != tc.want {
			t.Errorf("Single(%q) = %s, want %s", tc.in, got, tc.want)
		}
	}
}

// tmux launch command lines and git's GIT_CONFIG_PARAMETERS keep their exact
// bytes: they already used this escape.
func TestSingleIsByteIdenticalToBackslashCopies(t *testing.T) {
	for _, tc := range cases {
		if got, old := Single(tc.in), oldBackslash(tc.in); got != old {
			t.Errorf("Single(%q) = %s, old %s", tc.in, got, old)
		}
	}
}

// The `'"'"'` copies differ in bytes only when the value holds a single quote,
// and sh reads both forms back as the same word, so one style is enough.
func TestSingleMatchesDoubleQuoteCopiesInShell(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	for _, tc := range cases {
		if !strings.Contains(tc.in, "'") && Single(tc.in) != oldDoubleQ(tc.in) {
			t.Errorf("Single(%q) bytes differ from the old copy without a quote in the value", tc.in)
		}
		for _, quoted := range []string{Single(tc.in), oldDoubleQ(tc.in)} {
			out, err := exec.Command(sh, "-c", "printf %s "+quoted).Output()
			if err != nil || string(out) != tc.in {
				t.Errorf("sh read %s back as %q (err %v), want %q", quoted, out, err, tc.in)
			}
		}
	}
}
