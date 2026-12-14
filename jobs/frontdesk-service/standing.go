package frontdesk

import (
	"slices"
)

// narrower reports a line scope with a key that is neither in the asked scope nor a described one.
func narrower(have, scope map[string]any, described []string) bool {
	for k := range have {
		if _, asked := scope[k]; !asked && !slices.Contains(described, k) {
			return true
		}
	}
	return false
}
