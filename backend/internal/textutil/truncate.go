package textutil

import "unicode/utf8"

// TruncateUTF8 returns at most maxBytes bytes of s without splitting a UTF-8
// sequence: a cut that lands inside a rune backs up to that rune's start. A
// negative maxBytes is treated as zero.
func TruncateUTF8(s string, maxBytes int) string {
	head, _ := HeadBytes(s, maxBytes)
	return head
}

// HeadBytes is TruncateUTF8 that also reports whether anything was cut.
func HeadBytes(s string, limit int) (string, bool) {
	if limit < 0 {
		limit = 0
	}
	if len(s) <= limit {
		return s, false
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}
