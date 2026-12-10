package links

import (
	"strconv"
	"strings"
)

// maxNumberDigits bounds every numeric component of a timestamp so that the
// arithmetic below cannot overflow.
const maxNumberDigits = 9

// parseTimestamp converts a YouTube start time ("90", "90s", "1h2m3s",
// "1:02:03") into seconds. Anything it does not understand yields 0, so a
// malformed timestamp never makes an otherwise valid link unusable.
func parseTimestamp(s string) int {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return 0
	}
	if strings.Contains(s, ":") {
		return parseClock(s)
	}
	if n, ok := atoi(s); ok {
		return n
	}
	return parseUnits(s)
}

// parseClock parses "m:ss" and "h:mm:ss".
func parseClock(s string) int {
	parts := strings.Split(s, ":")
	if len(parts) > 3 {
		return 0
	}
	total := 0
	for _, p := range parts {
		n, ok := atoi(p)
		if !ok {
			return 0
		}
		total = total*60 + n
	}
	return total
}

// parseUnits parses "1h2m3s" style durations. Units must appear at most once
// and in h, m, s order.
func parseUnits(s string) int {
	const units = "hms"
	multipliers := [...]int{3600, 60, 1}
	total, last, start := 0, -1, 0
	for i, r := range s {
		if r >= '0' && r <= '9' {
			continue
		}
		idx := strings.IndexRune(units, r)
		n, ok := atoi(s[start:i])
		if idx <= last || !ok {
			return 0
		}
		total += n * multipliers[idx]
		last, start = idx, i+1
	}
	if start != len(s) {
		return 0
	}
	return total
}

// atoi parses a short, non-empty string of ASCII digits.
func atoi(s string) (int, bool) {
	if s == "" || len(s) > maxNumberDigits {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}
