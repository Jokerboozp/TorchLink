package idgen

import "testing"

func TestUUIDNewAndParse(t *testing.T) {
	seen := make(map[string]bool, 64)
	for i := 0; i < 64; i++ {
		id := NewString()
		if len(id) != 36 || id[14] != '4' {
			t.Fatalf("unexpected v4 UUID %q", id)
		}
		if err := Parse(id); err != nil {
			t.Fatalf("Parse(%q) failed: %v", id, err)
		}
		if seen[id] {
			t.Fatalf("duplicate UUID %q", id)
		}
		seen[id] = true
	}
	if err := Parse("0123456789abcdef0123456789abcdef"); err != nil {
		t.Fatalf("32-char hex rejected: %v", err)
	}
	for _, bad := range []string{"", "not-a-uuid", "01234567-89ab-cdef-0123-456789abcdeg", "01234567_89ab-cdef-0123-456789abcdef"} {
		if err := Parse(bad); err == nil {
			t.Fatalf("Parse(%q) succeeded, want error", bad)
		}
	}
}
