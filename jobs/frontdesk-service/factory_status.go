package frontdesk

import (
	"net/http"
	"strings"
)

func factoryServiceStatus(w http.ResponseWriter, route string, status int, read bool) bool {
	path, _, _ := strings.Cut(route, "?")
	if status == 200 || status == 202 {
		return true
	}
	if strings.HasSuffix(path, "/ai-usage/order") || strings.HasSuffix(path, "/ai-usage/remove") ||
		strings.HasSuffix(path, "/desk-accounts") || strings.HasSuffix(path, "/desk-accounts/restart") {
		switch status {
		case 400:
			factoryError(w, 422, "Front desk rejected the request")
		case 409:
			factoryError(w, 409, "The accounts changed; reload and try again")
		default:
			factoryError(w, 503, factoryUnavailable)
		}
		return false
	}
	if status == http.StatusForbidden {
		factoryError(w, http.StatusForbidden, "You don't have access to that desk")
		return false
	}
	switch status {
	case 400:
		factoryError(w, 422, "Front desk rejected the request")
	case 404:
		if read {
			factoryError(w, 404, "Not found")
			break
		}
		if strings.Contains(path, "/alerts/") {
			factoryError(w, 404, "Alert not found")
			break
		}
		if strings.HasSuffix(path, "/notes/file") {
			factoryError(w, 404, "No such note")
			break
		}
		if strings.Contains(path, "/account-logins/") {
			factoryError(w, 404, "No such sign-in")
			break
		}
		factoryError(w, 503, factoryUnavailable)
	case 409, 410, 429:
		if strings.Contains(path, "/account-logins") {
			factoryError(w, status, map[int]string{409: "This sign-in is already being finished", 410: "This sign-in expired", 429: "Too many sign-ins at once; finish or wait for one"}[status])
			break
		}
		if status == 429 {
			factoryError(w, 429, "Too many messages; try again shortly")
			break
		}
		if status == 410 {
			factoryError(w, 503, factoryUnavailable)
			break
		}
		if strings.Contains(path, "/messages/") {
			factoryError(w, 409, "Already sent to Front desk")
			break
		}
		if strings.HasSuffix(path, "/share") && strings.Contains(path, "/approvals/") {
			factoryError(w, 409, "This card cannot be handed over")
			break
		}
		factoryError(w, 409, "Already answered")
	case 413:
		if strings.HasSuffix(path, "/notes/file") {
			factoryError(w, 413, "A note is at most 1 MiB")
			break
		}
		factoryError(w, 413, "The message or its files are too large")
	case 422:
		if strings.HasSuffix(path, "/notes/file") {
			factoryError(w, 422, "This text looks like it holds a secret; notes never keep one")
			break
		}
		factoryError(w, 503, factoryUnavailable)
	case 503:
		factoryError(w, 503, "Front desk is unavailable")
	default:
		factoryError(w, 503, factoryUnavailable)
	}
	return false
}
