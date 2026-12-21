package model

import "unicode/utf8"

// CutUTF8 returns at most n bytes of s without splitting a multi-byte character.
func CutUTF8(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Merge adds src's counts and widens the time window of dst.
func (dst *LogSummary) Merge(src LogSummary) {
	dst.TotalLines += src.TotalLines
	dst.FatalCount += src.FatalCount
	dst.ErrorCount += src.ErrorCount
	dst.WarnCount += src.WarnCount
	if src.FirstSeen != nil && (dst.FirstSeen == nil || src.FirstSeen.Before(*dst.FirstSeen)) {
		t := *src.FirstSeen
		dst.FirstSeen = &t
	}
	if src.LastSeen != nil && (dst.LastSeen == nil || src.LastSeen.After(*dst.LastSeen)) {
		t := *src.LastSeen
		dst.LastSeen = &t
	}
}
