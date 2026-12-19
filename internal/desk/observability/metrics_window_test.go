package observability

import (
	"testing"
	"time"
)

func TestMetricsWindowLimits(t *testing.T) {
	now := time.Now()
	for _, raw := range []string{"0h", "366d", "8761h", "1w"} {
		if _, _, err := parseMetricsWindow(raw, now); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	for raw, want := range map[string]time.Duration{"": 7 * 24 * time.Hour, " 24H ": 24 * time.Hour, "365d": 365 * 24 * time.Hour} {
		if _, since, err := parseMetricsWindow(raw, now); err != nil || now.Sub(since) != want {
			t.Errorf("%q: since %v, error %v", raw, since, err)
		}
	}
}
