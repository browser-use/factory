package frontdesk

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// readyFresh is how long a result is served without asking whether the store was written since.
const readyFresh = 15 * time.Second

// ready keeps results worked out earlier, so a page gets one at once. A key's first read builds it. After that a read
// always gets the last result; when that is older than fresh, one background check starts for the next read: it keeps
// the result if the store was not written since (with a stamp), and rebuilds it otherwise. A failed rebuild keeps the
// last good result.
type ready[K comparable, V any] struct {
	build  func(context.Context, K) (V, error)
	fresh  time.Duration
	writes func(context.Context) ([2]int64, error) // the store's write stamp (store.writes); nil rebuilds on age alone

	mu    sync.Mutex
	built map[K]*readyResult[V]
}

type readyResult[V any] struct {
	value    V
	stamp    [2]int64
	at       time.Time
	checking bool // a background check is running
}

func (r *ready[K, V]) get(ctx context.Context, k K) (V, error) {
	r.mu.Lock()
	b := r.built[k]
	if b == nil {
		r.mu.Unlock()
		return r.rebuild(ctx, k)
	}
	v := b.value
	if !b.checking && time.Since(b.at) >= r.fresh {
		b.checking = true
		go r.check(context.WithoutCancel(ctx), k, b)
	}
	r.mu.Unlock()
	return v, nil
}

// check renews b when nothing was written since it was built, and rebuilds it otherwise.
func (r *ready[K, V]) check(ctx context.Context, k K, b *readyResult[V]) {
	defer func() {
		r.mu.Lock()
		b.checking = false
		r.mu.Unlock()
	}()
	if r.writes != nil {
		if stamp, err := r.writes(ctx); err == nil {
			r.mu.Lock()
			same := stamp == b.stamp
			if same {
				b.at = time.Now()
			}
			r.mu.Unlock()
			if same {
				return
			}
		}
	}
	if _, err := r.rebuild(ctx, k); err != nil {
		slog.Warn("ready result rebuild failed", "err", err)
	}
}

func (r *ready[K, V]) rebuild(ctx context.Context, k K) (V, error) {
	// stamped before the build, so a write while it runs makes the next check build again
	var stamp [2]int64
	var err error
	if r.writes != nil {
		stamp, err = r.writes(ctx)
	}
	at := time.Now()
	var v V
	if err == nil {
		v, err = r.build(ctx, k)
	}
	if err != nil {
		return v, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.built == nil {
		r.built = map[K]*readyResult[V]{}
	}
	// a build that started earlier and finished later never replaces a newer one, and its caller gets the newer one
	if b := r.built[k]; b != nil && b.at.After(at) {
		return b.value, nil
	}
	r.built[k] = &readyResult[V]{value: v, stamp: stamp, at: at}
	return v, nil
}
