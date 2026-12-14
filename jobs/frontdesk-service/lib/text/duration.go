package text

import "fmt"

// ShortDuration reads "45s", "9m", "1h 5m" or "2d 3h"; minutes and more are rounded to the nearest minute.
func ShortDuration(sec int64) string {
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	m := (sec + 30) / 60
	switch {
	case m < 60:
		return fmt.Sprintf("%dm", m)
	case m < 24*60:
		if m%60 > 0 {
			return fmt.Sprintf("%dh %dm", m/60, m%60)
		}
		return fmt.Sprintf("%dh", m/60)
	}
	if h := m % (24 * 60) / 60; h > 0 {
		return fmt.Sprintf("%dd %dh", m/(24*60), h)
	}
	return fmt.Sprintf("%dd", m/(24*60))
}
