//go:build integration

package eventbus

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/JavaWeh/ACCP/internal/pgnotify"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestWakeupDeliversBeforeLongFallbackTicker proves a committed outbox_events
// insert wakes Worker.Run via PostgreSQL NOTIFY rather than waiting for the
// fallback ticker (ADR 0010).
func TestWakeupDeliversBeforeLongFallbackTicker(t *testing.T) {
	dbURL := os.Getenv("ACCP_TEST_DATABASE_URL")
	natsURL := os.Getenv("ACCP_TEST_NATS_URL")
	if dbURL == "" || natsURL == "" {
		t.Skip("integration test requires ACCP_TEST_DATABASE_URL and ACCP_TEST_NATS_URL")
	}
	ctx := context.Background()
	pool := newSchemaPool(t, ctx, dbURL)

	const org, project = "org_wake", "proj_wake"
	mustExec(t, ctx, pool, `INSERT INTO organizations(id,name) VALUES($1,'Wake')`, org)
	mustExec(t, ctx, pool, `INSERT INTO projects(id,organization_id,name) VALUES($1,$2,'Wake')`, project, org)

	namespace := fmt.Sprintf("wake%d", time.Now().UnixNano())
	w, err := New(ctx, pool, natsURL, "", namespace, func(any) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	defer func() {
		del, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = w.js.DeleteStream(del, namespace)
	}()

	// Set the fallback ticker far beyond our latency bound so the event can
	// only arrive in time through the NOTIFY wake-up.
	w.interval = 30 * time.Second

	runCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- w.Run(runCtx) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("Worker.Run returned %v", err)
		}
	}()

	// Wait until the dedicated LISTEN connection is active on Postgres.
	waitForListener(t, ctx, pool, pgnotify.OutboxReady, 5*time.Second)

	id := "evt_wake_001"
	event, _ := json.Marshal(map[string]any{"id": id, "type": "io.accp.TEST.v1", "data": map[string]any{"n": 1}})
	started := time.Now()
	mustExec(t, ctx, pool, `INSERT INTO outbox_events(id,project_id,organization_id,event) VALUES($1,$2,$3,$4)`, id, project, org, event)

	deadline := time.Now().Add(2 * time.Second)
	for countRow(t, ctx, pool, `SELECT count(*) FROM event_feed WHERE event_id='evt_wake_001'`) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("event did not materialize via NOTIFY wake-up within %v (fallback ticker is %v)", time.Since(started), w.interval)
		}
		time.Sleep(15 * time.Millisecond)
	}
	if elapsed := time.Since(started); elapsed > 1500*time.Millisecond {
		t.Fatalf("NOTIFY wake-up took %v, expected well under 1.5s", elapsed)
	}
}

// TestWakeupFallbackTickerDeliversWhenListenerKilled proves that killing the
// dedicated LISTEN backend never stalls delivery: the fallback ticker still
// relays and consumes committed outbox rows.
func TestWakeupFallbackTickerDeliversWhenListenerKilled(t *testing.T) {
	dbURL := os.Getenv("ACCP_TEST_DATABASE_URL")
	natsURL := os.Getenv("ACCP_TEST_NATS_URL")
	if dbURL == "" || natsURL == "" {
		t.Skip("integration test requires ACCP_TEST_DATABASE_URL and ACCP_TEST_NATS_URL")
	}
	ctx := context.Background()
	pool := newSchemaPool(t, ctx, dbURL)

	const org, project = "org_fall", "proj_fall"
	mustExec(t, ctx, pool, `INSERT INTO organizations(id,name) VALUES($1,'Fallback')`, org)
	mustExec(t, ctx, pool, `INSERT INTO projects(id,organization_id,name) VALUES($1,$2,'Fallback')`, project, org)

	namespace := fmt.Sprintf("fall%d", time.Now().UnixNano())
	w, err := New(ctx, pool, natsURL, "", namespace, func(any) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	defer func() {
		del, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = w.js.DeleteStream(del, namespace)
	}()

	w.interval = 150 * time.Millisecond
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- w.Run(runCtx) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("Worker.Run returned %v", err)
		}
	}()

	pid := waitForListener(t, ctx, pool, pgnotify.OutboxReady, 5*time.Second)
	// Terminate the listener backend; during reconnect backoff, the ticker
	// must still pick up newly committed outbox rows.
	var terminated bool
	if err := pool.QueryRow(ctx, `SELECT pg_terminate_backend($1)`, pid).Scan(&terminated); err != nil {
		t.Fatal("pg_terminate_backend:", err)
	}

	id := "evt_fallback_001"
	event, _ := json.Marshal(map[string]any{"id": id, "type": "io.accp.TEST.v1", "data": map[string]any{"n": 2}})
	mustExec(t, ctx, pool, `INSERT INTO outbox_events(id,project_id,organization_id,event) VALUES($1,$2,$3,$4)`, id, project, org, event)

	deadline := time.Now().Add(5 * time.Second)
	for countRow(t, ctx, pool, `SELECT count(*) FROM event_feed WHERE event_id='evt_fallback_001'`) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("fallback ticker did not deliver event after listener termination")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func waitForListener(t *testing.T, ctx context.Context, pool *pgxpool.Pool, channel string, timeout time.Duration) int32 {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		var pid int32
		err := pool.QueryRow(ctx,
			`SELECT pid FROM pg_stat_activity WHERE datname=current_database() AND query LIKE $1 AND pid<>pg_backend_pid() LIMIT 1`,
			"%"+channel+"%",
		).Scan(&pid)
		if err == nil && pid > 0 {
			return pid
		}
		if time.Now().After(deadline) {
			t.Fatalf("listener for %s did not register within %v", channel, timeout)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
