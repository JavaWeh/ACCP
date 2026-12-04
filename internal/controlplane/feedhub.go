package controlplane

import (
	"context"
	"sync"

	"github.com/JavaWeh/ACCP/internal/pgnotify"
)

// feedHub fans event_feed wake-up hints out to the SSE streams of one project.
// It holds no event data: a woken stream re-reads its page through the normal,
// re-authenticated listEvents path, so a spurious or missed hint can only
// change latency, never what a caller is allowed to see (ADR 0010).
type feedHub struct {
	mu   sync.Mutex
	subs map[string]map[pgnotify.Signal]struct{}
}

func newFeedHub() *feedHub {
	return &feedHub{subs: map[string]map[pgnotify.Signal]struct{}{}}
}

// subscribe registers a coalescing wake-up for project; the returned func
// removes it and must be called when the stream ends.
func (h *feedHub) subscribe(project string) (pgnotify.Signal, func()) {
	if h == nil {
		// A nil Signal blocks forever in select: the stream keeps its timer.
		return nil, func() {}
	}
	signal := pgnotify.NewSignal()
	h.mu.Lock()
	set := h.subs[project]
	if set == nil {
		set = map[pgnotify.Signal]struct{}{}
		h.subs[project] = set
	}
	set[signal] = struct{}{}
	h.mu.Unlock()
	return signal, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.subs[project], signal)
		if len(h.subs[project]) == 0 {
			delete(h.subs, project)
		}
	}
}

// publish wakes the streams of project without blocking. An empty project is
// the listener's reconnect catch-up and wakes every stream.
func (h *feedHub) publish(project string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if project == "" {
		for _, set := range h.subs {
			for signal := range set {
				signal.Notify()
			}
		}
		return
	}
	for signal := range h.subs[project] {
		signal.Notify()
	}
}

// RunFeedWakeup listens for committed event_feed rows and wakes matching SSE
// streams until ctx ends. Without it, streams fall back to their poll timer.
func (s *Server) RunFeedWakeup(ctx context.Context) {
	pgnotify.Listen(ctx, s.pool.Config().ConnConfig, pgnotify.EventFeed, s.feed.publish)
}
