package duration

import (
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"14d", 14 * 24 * time.Hour},
		{"1d12h", 36 * time.Hour},
		{"36h", 36 * time.Hour},
		{"PT36H", 36 * time.Hour},
		{"PT1H30M", 90 * time.Minute},
	}
	for _, tc := range cases {
		got, err := Parse(tc.in)
		if err != nil {
			t.Fatalf("Parse(%q): %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("Parse(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{"", "0", "-1d", "14x", "PT", "14dd"} {
		if got, err := ParsePositive(bad); err == nil {
			t.Errorf("ParsePositive(%q) = %v, want error", bad, got)
		}
	}
}
