package release

import (
	"slices"
	"time"
)

// Built-in thresholds. They are deliberately not configurable until an install needs it.
const (
	errorRateRise = 0.02                   // at least two more failed requests in a hundred
	latencyRise   = 200 * time.Millisecond // and at least this much slower at p95
	confirmAfter  = 3                      // windows in a row before a regression counts
	pastDeploys   = 5                      // earlier releases compared window by window
)

// worse reports whether now is clearly worse than before: a real rise in errors or in p95 latency,
// or traffic that halved where there was enough to judge.
func worse(before, now Sample) bool {
	if now.ErrorRate >= before.ErrorRate+errorRateRise && now.ErrorRate >= 2*before.ErrorRate {
		return true
	}
	if now.LatencyP95 >= before.LatencyP95+latencyRise && now.LatencyP95 >= 2*before.LatencyP95 {
		return true
	}
	return before.Volume >= 100 && now.Volume*2 <= before.Volume
}

// typical is the median of each metric over the same window after earlier releases.
func typical(past []Record, window int) (Sample, bool) {
	var errs []float64
	var lat []time.Duration
	var vol []int
	for _, r := range past {
		if window < len(r.Windows) {
			w := r.Windows[window]
			errs, lat, vol = append(errs, w.ErrorRate), append(lat, w.LatencyP95), append(vol, w.Volume)
		}
	}
	if len(errs) == 0 {
		return Sample{}, false
	}
	return Sample{ErrorRate: median(errs), LatencyP95: median(lat), Volume: median(vol)}, true
}

func median[T float64 | time.Duration | int](values []T) T {
	slices.Sort(values)
	mid := len(values) / 2
	if len(values)%2 == 0 {
		return (values[mid-1] + values[mid]) / 2
	}
	return values[mid]
}

// judge is the watcher's verdict on one window: a window counts against the release when it is
// worse than the baseline and, where recent releases have that window, worse than their median
// there too, so a dip every deploy shows (a cold cache, a restart) is not called a regression.
// With no such history (an install's first releases) the baseline alone decides.
func judge(baseline, now Sample, past []Record, window int) bool {
	if !worse(baseline, now) {
		return false
	}
	usual, ok := typical(past, window)
	return !ok || worse(usual, now)
}

// Regressed reports whether the windows so far hold confirmAfter bad windows in a row.
func Regressed(baseline Sample, windows []Sample, past []Record) bool {
	run := 0
	for i, w := range windows {
		if judge(baseline, w, past, i) {
			run++
			if run >= confirmAfter {
				return true
			}
		} else {
			run = 0
		}
	}
	return false
}
