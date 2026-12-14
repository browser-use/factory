package alertchoice

import (
	"slices"
	"time"
)

type View struct {
	Key       string
	ClearedAt *time.Time
}

func QuietOnceClosed(key string) func([]View) string {
	return func(all []View) string {
		if slices.ContainsFunc(all, func(alert View) bool { return alert.Key == key && alert.ClearedAt != nil }) {
			return ""
		}
		return key
	}
}
