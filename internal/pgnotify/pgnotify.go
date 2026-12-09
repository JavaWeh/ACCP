// Package pgnotify turns PostgreSQL LISTEN/NOTIFY into in-process wake-up
// hints (ADR 0010). A notification only says "committed work may be waiting";
// callers must still read the authoritative tables and keep a timer fallback,
// because notifications are lost while the listening connection is down.
package pgnotify

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
)

// ListenerStats summarizes live LISTEN/NOTIFY listener health for Prometheus
// metrics without exposing connection details.
type ListenerStats struct {
	Connected  int64
	Reconnects int64
}

var (
	activeListeners    atomic.Int64
	listenerReconnects atomic.Int64
)

// Stats returns the current count of connected LISTEN loops and cumulative
// reconnect attempts since process start.
func Stats() ListenerStats {
	return ListenerStats{
		Connected:  activeListeners.Load(),
		Reconnects: listenerReconnects.Load(),
	}
}

// Channel names are fixed identifiers declared by migration 012.
const (
	OutboxReady = "accp_outbox_ready"
	EventFeed   = "accp_event_feed"
)

const (
	minBackoff = 500 * time.Millisecond
	maxBackoff = 30 * time.Second
)

// Listen holds one dedicated connection (outside any pool, so it never takes a
// request slot) that LISTENs on channel and calls notify with each payload. It
// reconnects with capped exponential backoff and returns only when ctx ends.
// notify runs on the listener goroutine and must not block.
func Listen(ctx context.Context, config *pgx.ConnConfig, channel string, notify func(payload string)) {
	backoff := minBackoff
	for ctx.Err() == nil {
		started := time.Now()
		err := listenOnce(ctx, config, channel, notify)
		if ctx.Err() != nil {
			return
		}
		// Error text can carry connection details; log only its type.
		listenerReconnects.Add(1)
		slog.Warn("event wake-up listener disconnected; timers remain the fallback", "channel", channel, "error_type", errorType(err))
		if time.Since(started) > maxBackoff {
			backoff = minBackoff
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func listenOnce(ctx context.Context, config *pgx.ConnConfig, channel string, notify func(string)) error {
	if config == nil {
		return errors.New("missing connection config")
	}
	conn, err := pgx.ConnectConfig(ctx, config.Copy())
	if err != nil {
		return err
	}
	defer func() {
		closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = conn.Close(closing)
	}()
	if _, err = conn.Exec(ctx, "LISTEN "+pgx.Identifier{channel}.Sanitize()); err != nil {
		return err
	}
	activeListeners.Add(1)
	defer activeListeners.Add(-1)
	// Anything committed while we were disconnected produced no notification;
	// one synthetic wake lets the caller catch up immediately.
	notify("")
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		notify(n.Payload)
	}
}

func errorType(err error) string {
	if err == nil {
		return "none"
	}
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) {
		return "postgres:" + pgErr.SQLState()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "connection"
}

// Signal is a coalescing, non-blocking wake-up: any number of Notify calls
// before the receiver runs collapse into one pending wake.
type Signal chan struct{}

func NewSignal() Signal { return make(Signal, 1) }

func (s Signal) Notify() {
	select {
	case s <- struct{}{}:
	default:
	}
}
