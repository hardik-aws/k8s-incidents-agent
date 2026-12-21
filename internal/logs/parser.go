package logs

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/hardikshah/k8s-incidents-agent/internal/model"
)

var (
	klogPattern             = regexp.MustCompile(`^([IWEF])(\d{4}\s+\d{2}:\d{2}:\d{2}(?:\.\d+)?)\s+\d+\s+([^\]]+)\]\s*(.*)$`)
	rfcPrefix               = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?)\s+(.*)$`)
	slashDatePrefix         = regexp.MustCompile(`^(\d{4}/\d{2}/\d{2}\s+\d{2}:\d{2}:\d{2}(?:\.\d+)?)\s+(.*)$`)
	k8sGetEventsPattern     = regexp.MustCompile(`^(\S+)\s+(Warning|Normal)\s+(\S+)\s+(\S+)\s+(.*)$`)
	k8sDescribeEventPattern = regexp.MustCompile(`^(Warning|Normal)\s+(\S+)\s+\S+(?:\s+\([^)]+\))?\s+(\S+)\s+(.*)$`)
	// "0 failed", "no errors", "zero failures" are healthy summaries, not failures.
	zeroFailure     = regexp.MustCompile(`\b(0|no|zero) (failed|failures?|errors?|exceptions?)\b`)
	levelTagPattern = regexp.MustCompile(`(?i)\b(FATAL|PANIC|CRITICAL|ERROR|ERR|WARN|WARNING|INFO|DEBUG)\b`)
)

// Parse reads raw logs from r and returns normalized entries and summary statistics.
func Parse(r io.Reader, source string) ([]model.LogEntry, model.LogSummary, error) {
	scanner := bufio.NewScanner(r)
	// Allow long log lines (up to 2 MiB) such as minified JSON or deep stack traces.
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)

	var entries []model.LogEntry
	summary := model.LogSummary{EventSource: source}
	lineNum := 0

	for scanner.Scan() {
		lineNum++
		raw := scanner.Text()
		if strings.TrimSpace(raw) == "" {
			continue
		}

		entry := parseLine(lineNum, raw, source)
		entries = append(entries, entry)
		updateSummary(&summary, entry)
	}

	if err := scanner.Err(); err != nil {
		return nil, summary, fmt.Errorf("read logs: %w", err)
	}
	summary.TotalLines = len(entries)
	return entries, summary, nil
}

func parseLine(lineNum int, raw, source string) model.LogEntry {
	trimmed := strings.TrimSpace(raw)
	entry := model.LogEntry{
		LineNumber: lineNum,
		Level:      model.LevelUnknown,
		Source:     source,
		Message:    trimmed,
		Raw:        raw,
	}

	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		if parseJSONLog(trimmed, &entry) {
			return entry
		}
	}

	if m := klogPattern.FindStringSubmatch(trimmed); m != nil {
		entry.Level = klogLevel(m[1])
		entry.RawTime = m[2]
		if ts, ok := parseTimestamp(m[2]); ok {
			entry.Timestamp = &ts
		}
		entry.Source = m[3]
		entry.Message = m[4]
		return entry
	}

	if m := rfcPrefix.FindStringSubmatch(trimmed); m != nil {
		entry.RawTime = m[1]
		if ts, ok := parseTimestamp(m[1]); ok {
			entry.Timestamp = &ts
		}
		entry.Message = strings.TrimSpace(m[2])
	} else if m := slashDatePrefix.FindStringSubmatch(trimmed); m != nil {
		entry.RawTime = m[1]
		if ts, ok := parseTimestamp(m[1]); ok {
			entry.Timestamp = &ts
		}
		entry.Message = strings.TrimSpace(m[2])
	}

	// kubectl --timestamps prefixes JSON lines, so re-check for JSON after the prefix is stripped.
	if entry.Message != trimmed && strings.HasPrefix(entry.Message, "{") && strings.HasSuffix(entry.Message, "}") {
		if parseJSONLog(entry.Message, &entry) {
			return entry
		}
	}

	if m := k8sGetEventsPattern.FindStringSubmatch(entry.Message); m != nil {
		applyEventFields(&entry, m[2], m[3], m[4], m[5])
		if entry.RawTime == "" {
			entry.RawTime = m[1]
		}
		return entry
	}

	if m := k8sDescribeEventPattern.FindStringSubmatch(entry.Message); m != nil {
		applyEventFields(&entry, m[1], m[2], m[3], m[4])
		return entry
	}

	entry.Level = inferLevel(entry.Message)
	return entry
}

func applyEventFields(entry *model.LogEntry, eventType, reason, objectOrSource, msg string) {
	if strings.EqualFold(eventType, "Warning") {
		entry.Level = model.LevelWarn
	} else {
		entry.Level = model.LevelInfo
	}
	entry.Source = objectOrSource
	entry.Fields = map[string]string{
		"event_type":   eventType,
		"event_reason": reason,
		"object":       objectOrSource,
	}
	entry.Message = fmt.Sprintf("[%s] %s", reason, msg)
}

func parseJSONLog(raw string, entry *model.LogEntry) bool {
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return false
	}

	fields := make(map[string]string, len(payload))
	for k, v := range payload {
		fields[k] = fmt.Sprint(v)
	}
	entry.Fields = fields

	for _, key := range []string{"level", "severity", "lvl"} {
		if val, ok := fields[key]; ok {
			entry.Level = normalizeLevel(val)
			break
		}
	}
	for _, key := range []string{"ts", "timestamp", "time", "@timestamp"} {
		if val, ok := fields[key]; ok {
			entry.RawTime = val
			if ts, ok := parseTimestamp(val); ok {
				entry.Timestamp = &ts
			}
			break
		}
	}
	for _, key := range []string{"msg", "message", "error"} {
		if val, ok := fields[key]; ok && val != "" {
			entry.Message = val
			break
		}
	}
	if errVal, ok := fields["err"]; ok && errVal != "" && !strings.Contains(entry.Message, errVal) {
		entry.Message = entry.Message + " | err=" + errVal
	}
	if entry.Level == model.LevelUnknown {
		entry.Level = inferLevel(entry.Message)
	}
	return true
}

func klogLevel(prefix string) model.Level {
	switch prefix {
	case "F":
		return model.LevelFatal
	case "E":
		return model.LevelError
	case "W":
		return model.LevelWarn
	case "I":
		return model.LevelInfo
	default:
		return model.LevelUnknown
	}
}

func inferLevel(msg string) model.Level {
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "panic:") || strings.Contains(lower, "fatal error:") || strings.Contains(lower, "oomkilled") {
		return model.LevelFatal
	}
	if m := levelTagPattern.FindStringSubmatch(msg); m != nil {
		return normalizeLevel(m[1])
	}
	if !zeroFailure.MatchString(lower) && (strings.Contains(lower, "failed") || strings.Contains(lower, "backoff") || strings.Contains(lower, "unhealthy") || strings.Contains(lower, "exception")) {
		return model.LevelError
	}
	return model.LevelUnknown
}

func normalizeLevel(raw string) model.Level {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "FATAL", "PANIC", "CRITICAL":
		return model.LevelFatal
	case "ERROR", "ERR":
		return model.LevelError
	case "WARN", "WARNING":
		return model.LevelWarn
	case "INFO":
		return model.LevelInfo
	case "DEBUG", "TRACE":
		return model.LevelDebug
	default:
		return model.LevelUnknown
	}
}

func parseTimestamp(raw string) (time.Time, bool) {
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006/01/02 15:04:05.999999",
		"2006/01/02 15:04:05",
	}
	for _, layout := range layouts {
		if ts, err := time.Parse(layout, raw); err == nil {
			return ts, true
		}
	}
	// Handle klog timestamps (MMDD HH:MM:SS.ffffff) by anchoring to current year UTC.
	if len(raw) >= 13 && raw[4] == ' ' {
		withYear := fmt.Sprintf("%d%s", time.Now().UTC().Year(), raw)
		for _, layout := range []string{"20060102 15:04:05.999999", "20060102 15:04:05"} {
			if ts, err := time.Parse(layout, withYear); err == nil {
				return ts, true
			}
		}
	}
	return time.Time{}, false
}

func updateSummary(summary *model.LogSummary, entry model.LogEntry) {
	switch entry.Level {
	case model.LevelFatal:
		summary.FatalCount++
	case model.LevelError:
		summary.ErrorCount++
	case model.LevelWarn:
		summary.WarnCount++
	}
	if entry.Timestamp != nil {
		ts := *entry.Timestamp
		if summary.FirstSeen == nil || ts.Before(*summary.FirstSeen) {
			t := ts
			summary.FirstSeen = &t
		}
		if summary.LastSeen == nil || ts.After(*summary.LastSeen) {
			t := ts
			summary.LastSeen = &t
		}
	}
}
