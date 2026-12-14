package frontdesk

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

var errEffectsUnavailable = errors.New("plugin effects host unavailable")

// effectsRuntime holds service-owned resources until all service work has stopped.
type effectsRuntime struct {
	mu     sync.RWMutex
	host   *pluginHost
	closed atomic.Bool // set first at shutdown, so no new call starts
}

// effectsDrain bounds how long shutdown waits for in-flight effects, so a stuck call cannot hold the handover lock.
var effectsDrain = 5 * time.Second

// live reports the configured host; callers hold mu for reading.
func (r *effectsRuntime) live() *pluginHost {
	if r.closed.Load() {
		return nil
	}
	return r.host
}

func (r *effectsRuntime) newHost() factory.Effects { return &effectsHost{runtime: r} }
func (r *effectsRuntime) configure(host pluginHost) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.host = &host
}
func (r *effectsRuntime) close() {
	r.closed.Store(true)
	deadline := time.Now().Add(effectsDrain)
	for !r.mu.TryLock() {
		if time.Now().After(deadline) {
			slog.Warn("plugin effects: in-flight calls still running at shutdown")
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.host = nil
	r.mu.Unlock()
}

type effectsHost struct {
	runtime *effectsRuntime
}

func (h *effectsHost) RecipientExists(id string) bool {
	h.runtime.mu.RLock()
	defer h.runtime.mu.RUnlock()
	host := h.runtime.live()
	return host != nil && host.RecipientExists(id)
}
func (h *effectsHost) MessageExists(ctx context.Context, id string) (bool, error) {
	h.runtime.mu.RLock()
	defer h.runtime.mu.RUnlock()
	host := h.runtime.live()
	if host == nil {
		return false, errEffectsUnavailable
	}
	return host.MessageExists(ctx, id)
}
func (h *effectsHost) AppendMessage(ctx context.Context, m factory.InboxMessage) error {
	h.runtime.mu.RLock()
	defer h.runtime.mu.RUnlock()
	host := h.runtime.live()
	if host == nil {
		return errEffectsUnavailable
	}
	return host.AppendMessage(ctx, m)
}
func (h *effectsHost) ReadApprovalStatement(ctx context.Context, id string) (json.RawMessage, error) {
	h.runtime.mu.RLock()
	defer h.runtime.mu.RUnlock()
	host := h.runtime.live()
	if host == nil {
		return nil, errEffectsUnavailable
	}
	return host.ReadApprovalStatement(ctx, id)
}
func (h *effectsHost) TaskDone(ctx context.Context, id string, since time.Time) (bool, bool, error) {
	h.runtime.mu.RLock()
	defer h.runtime.mu.RUnlock()
	host := h.runtime.live()
	if host == nil {
		return false, false, errEffectsUnavailable
	}
	return host.TaskDone(ctx, id, since)
}
func (h *effectsHost) SpendApproval(ctx context.Context, id, requestID string) (bool, error) {
	h.runtime.mu.RLock()
	defer h.runtime.mu.RUnlock()
	host := h.runtime.live()
	if host == nil {
		return false, errEffectsUnavailable
	}
	return host.SpendApproval(ctx, id, requestID)
}
func (h *effectsHost) ReleaseApproval(ctx context.Context, id, requestID string) error {
	h.runtime.mu.RLock()
	defer h.runtime.mu.RUnlock()
	host := h.runtime.live()
	if host == nil {
		return errEffectsUnavailable
	}
	return host.ReleaseApproval(ctx, id, requestID)
}
