// Package slackdata shares pure helpers for interpreting Slack API values.
package slackdata

import "strconv"

// String returns a Slack field as a string, or empty when it is missing or not a string.
func String(fields map[string]any, key string) string {
	value, _ := fields[key].(string)
	return value
}

// Timestamp parses Slack's timestamp, discarding the parse error.
func Timestamp(ts string) float64 {
	value, _ := strconv.ParseFloat(ts, 64)
	return value
}
