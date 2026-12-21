package model

import (
	"testing"
	"unicode/utf8"
)

func TestCutUTF8NeverSplitsCharacters(t *testing.T) {
	s := "héllo wörld ✓✓✓"
	for n := 0; n <= len(s)+2; n++ {
		if got := CutUTF8(s, n); !utf8.ValidString(got) || len(got) > n {
			t.Fatalf("n=%d got %q", n, got)
		}
	}
}

func TestLogSummaryMerge(t *testing.T) {
	a := LogSummary{TotalLines: 1, ErrorCount: 1}
	a.Merge(LogSummary{TotalLines: 2, FatalCount: 1, WarnCount: 3})
	if a.TotalLines != 3 || a.ErrorCount != 1 || a.FatalCount != 1 || a.WarnCount != 3 {
		t.Fatalf("bad merge: %+v", a)
	}
}
