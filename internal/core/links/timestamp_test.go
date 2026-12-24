package links

import "testing"

func TestParseTimestamp(t *testing.T) {
	tests := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"90", 90},
		{"90s", 90},
		{"2m", 120},
		{"1h2m3s", 3723},
		{"1H2M3S", 3723},
		{"1h", 3600},
		{"1h3s", 3603},
		{"1:02:03", 3723},
		{"2:03", 123},
		{"0", 0},
		{"abc", 0},
		{"-5", 0},
		{"1x", 0},
		{"1h2h", 0},
		{"s", 0},
		{"1:2:3:4", 0},
		{"1::3", 0},
		{"1:a", 0},
		{"99999999999999999999", 0},
		{"1m99999999999999999999s", 0},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			if got := parseTimestamp(tt.in); got != tt.want {
				t.Fatalf("parseTimestamp(%q) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}
