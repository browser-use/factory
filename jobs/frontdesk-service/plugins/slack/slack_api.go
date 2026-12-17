package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/slackdata"
)

// Reader calls the Slack read allow-list through an integration that supplies auth.
type Reader struct {
	api   string
	sleep func(time.Duration)
	call  ReadCall
}

var (
	errSlackWrite  = errors.New("Slack method is not allowed for reads")
	errThreadGone  = errors.New("thread_not_found")  // the thread or its parent was deleted
	errChannelGone = errors.New("channel_not_found") // the conversation was deleted, closed or is no longer visible
)

func ReadErrorKind(err error) string {
	for _, sentinel := range []error{errSlackWrite, errThreadGone, errChannelGone} {
		if errors.Is(err, sentinel) {
			return sentinel.Error()
		}
	}
	return ""
}

func RestoreReadError(method, message, kind string) error {
	for _, sentinel := range []error{errSlackWrite, errThreadGone, errChannelGone} {
		if kind == sentinel.Error() {
			return fmt.Errorf("%s: %w", method, sentinel)
		}
	}
	return errors.New(message)
}

// Call is one Slack Web API read; it waits out rate limits.
func (s *Reader) Call(ctx context.Context, method string, params url.Values) (map[string]any, error) {
	if s.call != nil {
		return s.call(ctx, method, params)
	}
	// Only read methods, checked before any request is made, whatever the integration's token allows.
	switch method {
	case "conversations.history", "conversations.replies", "conversations.list", "conversations.info", "conversations.members",
		"users.info", "users.list", "users.conversations", "search.messages", "files.list", "files.info", "auth.test", "team.info", "bots.info", "reactions.get":
	default:
		return nil, fmt.Errorf("%s: %w", method, errSlackWrite)
	}
	client := &http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for range 8 {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.api+method+"?"+params.Encode(), nil)
		if err != nil {
			return nil, err
		}
		authorize(req)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			wait, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
			if resp.Header.Get("Retry-After") == "" {
				wait = 5
			}
			if err := s.wait(ctx, time.Duration(wait+1)*time.Second); err != nil {
				return nil, err
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("HTTP Error %d", resp.StatusCode)
		}
		var data map[string]any
		if err := json.Unmarshal(raw, &data); err != nil {
			return nil, err
		}
		if ok, _ := data["ok"].(bool); !ok {
			switch data["error"] {
			case "ratelimited":
				if err := s.wait(ctx, 5*time.Second); err != nil {
					return nil, err
				}
				continue
			case "thread_not_found":
				return nil, fmt.Errorf("%s: %w", method, errThreadGone)
			case "channel_not_found":
				return nil, fmt.Errorf("%s: %w", method, errChannelGone)
			}
			return nil, fmt.Errorf("%s: %v", method, data["error"])
		}
		return data, nil
	}
	return nil, fmt.Errorf("%s: rate limited", method)
}

func (s *Reader) wait(ctx context.Context, delay time.Duration) error {
	if s.sleep != nil {
		s.sleep(delay)
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s *Reader) WithCancelableWait() *Reader { return &Reader{api: s.api} }

func jstr(m map[string]any, k string) string { return slackdata.String(m, k) }

func jnum(m map[string]any, k string) float64 { v, _ := m[k].(float64); return v }

func tsFloat(ts string) float64 { return slackdata.Timestamp(ts) }

// permalinkThread is the parent's ts in a search result's permalink, or "" for a message outside a thread.
func permalinkThread(permalink string) string {
	if u, err := url.Parse(permalink); err == nil {
		return u.Query().Get("thread_ts")
	}
	return ""
}
