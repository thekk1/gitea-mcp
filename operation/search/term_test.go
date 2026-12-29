package search

import (
	"slices"
	"strings"
	"testing"
)

func TestPassage(t *testing.T) {
	far := strings.Repeat("x ", 300)
	for _, c := range []struct {
		term, text string
		want       bool
	}{
		{"web iaa", "Die Web-IAA ist da", true},
		{"\"web_iaa\"", "web iaa", true},
		{"web iaa", "cobweb iaa", false},
		{"web iaa", "web-iaax", false},
		{"web iaa", "web und iaa", false},
		{"web iaa 1.2.2", "Datei web-iaa.jar enthält V 1.2.2", true},
		{"web iaa 1.2.2", "web-iaa-1.2.2.jar", true},
		{"web iaa 1.2.2", "web-iaa-1.2.23", false},
		{"web iaa 1.2", "web-iaa-1.2.2", false},
		{"web iaa 1.2.2", "web-iaa " + far + " 1.2.2", false},
		{"Änderung", "eine änderung", true},
	} {
		if got := passage(c.text, termParts(c.term)); (got != "") != c.want {
			t.Errorf("%q in %q: %q", c.term, c.text, got)
		}
	}
}

func TestNameSpellings(t *testing.T) {
	if got := nameSpellings("easy planning"); !slices.Equal(got, []string{"easy planning", "easy-planning", "easy_planning"}) {
		t.Error(got)
	}
	if got := nameSpellings("MB/easy-planning"); len(got) != 1 {
		t.Error(got)
	}
}
