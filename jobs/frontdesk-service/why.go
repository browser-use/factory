package frontdesk

import (
	"time"
)

const buildingAfter = 10 * time.Minute

func whyOf(person string, ci bool, until, activity, now time.Time) string {
	switch {
	case person != "":
		return "person:" + person
	case ci:
		return "ci"
	case until.After(now):
		return "timer:" + until.Format(time.RFC3339)
	case !activity.IsZero() && activity.After(now.Add(-buildingAfter)):
		return "building"
	default:
		return ""
	}
}
