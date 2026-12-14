package slack

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ReadHandler serves the read allow-list. The caller sets its access policy.
func ReadHandler(s *Reader) http.HandlerFunc {
	return ReadRoute(s.Call)
}

func ReadRoute(call ReadCall) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := call(r.Context(), r.PathValue("method"), r.URL.Query())
		if err != nil {
			status := http.StatusBadGateway
			if errors.Is(err, errSlackWrite) {
				status = http.StatusForbidden
			}
			respond(w, status, map[string]string{"error": err.Error()})
			return
		}
		respond(w, http.StatusOK, data)
	}
}

func respond(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(body) //nolint:errchkjson // The response is already committed.
}

// RunRead parses a CLI read and forwards it to the service with a rate-limit-aware timeout.
func RunRead(args []string, out io.Writer, get func(string, time.Duration, io.Writer) error) error {
	path, err := ReadPath(args)
	if err != nil {
		return err
	}
	return get(path, 10*time.Minute, out)
}

func ReadPath(args []string) (string, error) {
	if len(args) == 0 {
		return "", errors.New("usage: frontdesk-service slack <method> [key=value ...]")
	}
	params := url.Values{}
	for _, arg := range args[1:] {
		key, value, ok := strings.Cut(arg, "=")
		if !ok || key == "" {
			return "", fmt.Errorf("expected key=value, got %q", arg)
		}
		params.Add(key, value)
	}
	// the service waits out Slack rate limits, up to 8 tries of a minute each
	return "slack/" + url.PathEscape(args[0]) + "?" + params.Encode(), nil
}
