package model

import "strings"

// SanitizePGText replaces invalid UTF-8 sequences and strips NUL bytes so
// PostgreSQL text columns never reject error strings with SQLSTATE 22021.
func SanitizePGText(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	return strings.ReplaceAll(s, "\x00", "")
}

// TruncateRunes limits s to at most maxRunes valid UTF-8 runes.
func TruncateRunes(s string, maxRunes int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

// TruncateUTF8Bytes limits s to at most maxBytes bytes without splitting a
// UTF-8 rune, returning whether truncation occurred.
func TruncateUTF8Bytes(s string, maxBytes int) (string, bool) {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if maxBytes <= 0 {
		return "", s != ""
	}
	if len(s) <= maxBytes {
		return s, false
	}
	last := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		last = i
	}
	return s[:last], true
}
