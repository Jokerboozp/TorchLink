package knowledge

import (
	"slices"
	"testing"
)

func TestExtractSearchTermsChineseWithoutSpaces(t *testing.T) {
	terms := extractSearchTerms("消防水泵压力异常排查方法", maxLexicalSearchTerms)
	if len(terms) == 0 || len(terms) > maxLexicalSearchTerms {
		t.Fatalf("expected 1..%d terms, got %d: %v", maxLexicalSearchTerms, len(terms), terms)
	}
	for _, want := range []string{"消防", "水泵", "压力", "异常", "排查", "方法"} {
		if !slices.Contains(terms, want) {
			t.Fatalf("expected CJK bigram %q in %v", want, terms)
		}
	}

	// Shorter CJK phrase emits both 2-rune and 3-rune n-grams.
	short := extractSearchTerms("烟感误报排查", maxLexicalSearchTerms)
	for _, want := range []string{"烟感", "误报", "排查", "烟感误", "误报排"} {
		if !slices.Contains(short, want) {
			t.Fatalf("expected CJK n-gram %q in %v", want, short)
		}
	}

	// Mixed ASCII + CJK without spaces keeps the fault code and CJK n-grams.
	mixed := extractSearchTerms("E01消防水泵压力异常", maxLexicalSearchTerms)
	for _, want := range []string{"E01", "消防", "水泵", "压力", "异常"} {
		if !slices.Contains(mixed, want) {
			t.Fatalf("expected mixed token/n-gram %q in %v", want, mixed)
		}
	}

	// Shifted word boundaries (leading 1-rune preposition) still recall core terms.
	shifted := extractSearchTerms("在消防水泵压力异常时", maxLexicalSearchTerms)
	for _, want := range []string{"消防", "水泵", "压力", "异常"} {
		if !slices.Contains(shifted, want) {
			t.Fatalf("expected shifted CJK bigram %q in %v", want, shifted)
		}
	}

	// Single-character query still returns the character.
	single := extractSearchTerms("水", maxLexicalSearchTerms)
	if len(single) != 1 || single[0] != "水" {
		t.Fatalf("expected single char fallback, got %v", single)
	}
}
