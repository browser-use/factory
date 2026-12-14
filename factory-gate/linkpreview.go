package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/singleflight"
)

const (
	previewPrefix   = basePath + "/link-preview/"
	previewTimeout  = 2 * time.Second
	previewTTL      = time.Minute
	previewCacheCap = 10000
	previewPerIP    = 300
	previewGlobal   = 600
)

var previewID = regexp.MustCompile(`^[0-9a-f]{24}$`)

type linkPreview struct {
	Title string `json:"title"`
	Kind  string `json:"kind"`
	Date  string `json:"date"`
}

func (preview linkPreview) valid() bool {
	short := func(text string, maxRunes int) bool {
		return text != "" && utf8.RuneCountInString(text) <= maxRunes
	}
	return short(preview.Title, 120) && short(preview.Kind, 20) && short(preview.Date, 20)
}

type previewEntry struct {
	value   linkPreview
	expires time.Time
}

type previewState struct {
	flight singleflight.Group
	mu     sync.Mutex
	cache  map[string]previewEntry
	window time.Time
	perIP  map[string]int
	total  int
}

func (state *previewState) allow(address string, now time.Time) bool {
	state.mu.Lock()
	defer state.mu.Unlock()
	if window := now.Truncate(time.Minute); !window.Equal(state.window) {
		state.window, state.total, state.perIP = window, 0, make(map[string]int)
	}
	if state.total >= previewGlobal || state.perIP[address] >= previewPerIP {
		return false
	}
	state.total++
	state.perIP[address]++
	return true
}

func (req *request) servePreview(ctx context.Context, id string) {
	header := req.ResponseWriter.Header()
	header.Set("Referrer-Policy", "no-referrer")
	if req.Method != http.MethodGet {
		header.Set("Allow", http.MethodGet)
		http.Error(req.ResponseWriter, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !req.previews.allow(req.address, req.at) {
		http.Error(req.ResponseWriter, "Too many requests", http.StatusTooManyRequests)
		return
	}
	if previewID.MatchString(id) {
		if preview := req.lookupPreview(ctx, id); preview.valid() {
			_ = req.respond(preview)
			return
		}
	}
	http.Error(req.ResponseWriter, "Not found", http.StatusNotFound)
}

func (state *previewState) cached(id string, now time.Time) (linkPreview, bool) {
	state.mu.Lock()
	defer state.mu.Unlock()
	entry := state.cache[id]
	return entry.value, now.Before(entry.expires)
}

func (req *request) lookupPreview(ctx context.Context, id string) linkPreview {
	state := &req.previews
	if preview, ok := state.cached(id, req.now()); ok {
		return preview
	}
	value, _, _ := state.flight.Do(id, func() (any, error) {
		if preview, ok := state.cached(id, req.now()); ok {
			return preview, nil
		}
		started := req.now() // the minute counts from before the read, so an opt-out shows within a minute of it
		preview := req.fetchPreview(ctx, id)
		state.mu.Lock()
		defer state.mu.Unlock()
		if state.cache == nil || len(state.cache) >= previewCacheCap {
			state.cache = make(map[string]previewEntry)
		}
		state.cache[id] = previewEntry{preview, started.Add(previewTTL)}
		return preview, nil
	})
	return value.(linkPreview)
}

func (req *request) fetchPreview(ctx context.Context, id string) linkPreview {
	if req.cfg.frontdeskURL == nil || req.signer == nil {
		return linkPreview{}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), previewTimeout)
	defer cancel()
	path := "/factory/link-preview/" + id
	target := req.cfg.frontdeskURL.JoinPath(path)
	upstream, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil || req.signEnvelope(upstream, forwardClaims{Path: path, Preview: true}, nil) != nil {
		return linkPreview{}
	}
	response, err := frontdeskClient.Do(upstream)
	if err != nil {
		return linkPreview{}
	}
	defer func() { _ = response.Body.Close() }()
	var preview linkPreview
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&preview) != nil {
		return linkPreview{}
	}
	return preview
}
