package model

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTextHelpersPreserveValidUTF8(t *testing.T) {
	raw := "中文错误" + string([]byte{0xff, 0x00}) + "结尾"
	clean := SanitizePGText(raw)
	if !utf8.ValidString(clean) || strings.ContainsRune(clean, 0) {
		t.Fatalf("SanitizePGText left invalid UTF-8 or NUL: %q", clean)
	}
	if got := TruncateRunes(strings.Repeat("错", 600), 512); !utf8.ValidString(got) || utf8.RuneCountInString(got) != 512 {
		t.Fatalf("TruncateRunes count=%d valid=%v", utf8.RuneCountInString(got), utf8.ValidString(got))
	}
	if got := TruncateRunesEllipsis("你好世界", 2); got != "你好…" {
		t.Fatalf("TruncateRunesEllipsis got %q", got)
	}
	if got := TruncateRunesEllipsis("你好", 2); got != "你好" {
		t.Fatalf("TruncateRunesEllipsis unexpected cut: %q", got)
	}
	short, cut := TruncateUTF8Bytes("a中文b", 4)
	if !cut || short != "a中" || len(short) > 4 || !utf8.ValidString(short) {
		t.Fatalf("TruncateUTF8Bytes got %q cut=%v", short, cut)
	}
	same, cut := TruncateUTF8Bytes("中文", 6)
	if cut || same != "中文" {
		t.Fatalf("TruncateUTF8Bytes exact fit got %q cut=%v", same, cut)
	}
	empty, cut := TruncateUTF8Bytes("中", 2)
	if !cut || empty != "" {
		t.Fatalf("TruncateUTF8Bytes smaller than first rune got %q cut=%v", empty, cut)
	}
}
