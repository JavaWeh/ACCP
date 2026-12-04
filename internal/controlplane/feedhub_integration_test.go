//go:build integration

package controlplane

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestSSEWakeupDeliversBeforeFallbackTicker proves a committed event_feed row
// wakes an open SSE stream via PostgreSQL NOTIFY without waiting for the 2s
// fallback ticker (ADR 0010).
func TestSSEWakeupDeliversBeforeFallbackTicker(t *testing.T) {
	f := setupExecution(t)
	wakeCtx, stopWake := context.WithCancel(context.Background())
	defer stopWake()
	go f.server.RunFeedWakeup(wakeCtx)

	// Wait until the dedicated LISTEN connection is active.
	waitDeadline := time.Now().Add(5 * time.Second)
	for {
		var pid int32
		err := f.pool.QueryRow(context.Background(),
			`SELECT pid FROM pg_stat_activity WHERE datname=current_database() AND query LIKE '%accp_event_feed%' AND pid<>pg_backend_pid() LIMIT 1`,
		).Scan(&pid)
		if err == nil && pid > 0 {
			break
		}
		if time.Now().After(waitDeadline) {
			t.Fatal("feed wake-up listener did not register on Postgres")
		}
		time.Sleep(20 * time.Millisecond)
	}

	server := httptest.NewServer(f.server)
	defer server.Close()

	reqCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(reqCtx, "GET", server.URL+"/api/v1/events?project_id=project_demo", nil)
	req.Header.Set("Authorization", "Bearer "+f.token)
	req.Header.Set("Accept", "text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("SSE not negotiated: status=%d content-type=%q", res.StatusCode, res.Header.Get("Content-Type"))
	}

	scanner := bufio.NewScanner(res.Body)
	// Consume the initial page (id / event / data / blank line).
	for i := 0; i < 4; i++ {
		if !scanner.Scan() {
			t.Fatalf("initial SSE frame truncated at line %d: %v", i, scanner.Err())
		}
	}

	// Ensure we are past streamMinGap (100ms) so the measured time reflects
	// wake-up latency cleanly, while still well under the 2s fallback ticker.
	time.Sleep(150 * time.Millisecond)

	targetID := newID("event")
	event := Object{
		"specversion":     "1.0",
		"id":              targetID,
		"source":          "urn:accp:control-plane",
		"type":            "io.accp.TASK_STARTED.v1",
		"subject":         "task_wake",
		"time":            now(),
		"datacontenttype": "application/json",
		"data":            Object{"organization_id": "org_demo", "project_id": "project_demo", "task_id": "task_wake"},
	}
	raw, _ := json.Marshal(event)
	started := time.Now()
	if _, err = f.pool.Exec(context.Background(), `INSERT INTO outbox_events(id,project_id,organization_id,event,delivered_at) VALUES($1,'project_demo','org_demo',$2,now())`, targetID, raw); err != nil {
		t.Fatal(err)
	}
	if _, err = f.pool.Exec(context.Background(), `INSERT INTO event_feed(event_id,project_id,organization_id,event) VALUES($1,'project_demo','org_demo',$2)`, targetID, raw); err != nil {
		t.Fatal(err)
	}

	found := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, targetID) {
			found = true
			break
		}
	}
	elapsed := time.Since(started)
	if !found {
		t.Fatalf("SSE stream did not push event %s (err=%v)", targetID, scanner.Err())
	}
	if elapsed >= time.Second {
		t.Fatalf("SSE wake-up took %v; expected well under 1s (fallback ticker is 2s)", elapsed)
	}
}
