package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JavaWeh/ACCP/pkg/client"
)

// TestHelperProcess is the child started by exec tests, not a real test.
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("ACCP_EXEC_HELPER")
	if mode == "" {
		return
	}
	_, token := os.LookupEnv("ACCP_SESSION_TOKEN")
	snapshot, _ := os.ReadFile(os.Getenv("ACCP_SNAPSHOT_FILE"))
	fmt.Printf("token-present=%t run=%s task=%s\n", token, os.Getenv("ACCP_RUN_ID"), os.Getenv("ACCP_TASK_ID"))
	fmt.Fprintf(os.Stderr, "snapshot-ok=%t\n", strings.Contains(string(snapshot), "snapshot_1"))
	switch mode {
	case "fail":
		os.Exit(3)
	case "sleep":
		time.Sleep(30 * time.Second)
	case "big":
		fmt.Print(strings.Repeat("x", 300*1024))
		fmt.Println("END")
	case "gate": // exit only after the fake API has seen a heartbeat
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(os.Getenv("ACCP_EXEC_GATE")); err == nil {
				break
			}
		}
	}
	os.Exit(0)
}

type fakeAPI struct {
	mu        sync.Mutex
	version   int64
	paths     []string
	content   string
	artifacts []map[string]any
	report    map[string]any
	gate      string                           // file created on the first heartbeat
	heartbeat func(w http.ResponseWriter) bool // returns true when it handled the response
}

func (f *fakeAPI) run(status string) map[string]any {
	return map[string]any{"id": "run_1", "task_id": "task_1", "context_snapshot_id": "snapshot_1", "status": status,
		"version": f.version, "fencing_token": 7, "lease_expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)}
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/api/v1")
	f.paths = append(f.paths, r.Method+" "+path)
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	if r.Method == "POST" && r.Header.Get("Idempotency-Key") == "" {
		reply(400, map[string]any{"code": "IDEMPOTENCY_KEY_REQUIRED"})
		return
	}
	if strings.HasPrefix(path, "/task-runs/run_1/") && (r.Header.Get("X-Run-Fencing-Token") != "7" || r.Header.Get("If-Match") != fmt.Sprintf(`"%d"`, f.version)) {
		reply(412, map[string]any{"code": "STALE_FENCE"})
		return
	}
	switch path {
	case "/task-runs/claim":
		f.version = 1
		reply(201, map[string]any{"run": f.run("RUNNING"), "snapshot": map[string]any{"id": "snapshot_1"}, "heartbeat_interval_seconds": 1})
	case "/context-snapshots/snapshot_1":
		reply(200, map[string]any{"id": "snapshot_1", "entries": []any{}})
	case "/task-runs/run_1/heartbeat":
		if f.heartbeat != nil && f.heartbeat(w) {
			return
		}
		if f.gate != "" {
			_ = os.WriteFile(f.gate, nil, 0o600)
		}
		f.version++
		reply(200, map[string]any{"run": f.run("RUNNING"), "cancel_requested": false, "context_update_available": false})
	case "/task-runs/run_1/artifact-contents":
		if f.content == "" {
			f.content, _ = body["content"].(string)
		}
		n := len(f.artifacts) + 1
		reply(201, map[string]any{"uri": fmt.Sprintf("urn:accp:artifact-content:c%d", n), "content_digest": "sha256:abc", "media_type": body["media_type"]})
	case "/task-runs/run_1/artifacts":
		f.artifacts = append(f.artifacts, body)
		reply(201, map[string]any{"id": fmt.Sprintf("artifact_%d", len(f.artifacts))})
	case "/task-runs/run_1/reports":
		f.report = body
		f.version++
		status := "FAILED"
		if body["kind"] == "COMPLETION_CANDIDATE" {
			status = "SUCCEEDED"
		}
		reply(200, f.run(status))
	default:
		reply(404, map[string]any{"code": "NOT_FOUND"})
	}
}

func (f *fakeAPI) has(prefix string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.paths {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

func runHelper(t *testing.T, f *fakeAPI, ctx context.Context, mode string, extra ...string) (int, string) {
	t.Helper()
	t.Setenv("ACCP_EXEC_HELPER", mode)
	t.Setenv("ACCP_SESSION_TOKEN", "accp_s_secret_must_not_leak")
	srv := httptest.NewServer(f)
	defer srv.Close()
	c, err := client.New(srv.URL, "accp_s_test")
	if err != nil {
		t.Fatal(err)
	}
	args := append([]string{"--project", "project_1", "--base-revision", "abc123", "--grace", "2s"}, extra...)
	args = append(args, "--", os.Args[0], "-test.run=^TestHelperProcess$")
	o, err := ParseExecArgs(args)
	if err != nil {
		t.Fatal(err)
	}
	var stdout strings.Builder
	o.Stdout, o.Stderr, o.poll = &stdout, io.Discard, 20*time.Millisecond
	code := runExec(ctx, c, o)
	return code, stdout.String()
}

func TestExecSuccessReportsCandidate(t *testing.T) {
	f := &fakeAPI{}
	report := t.TempDir() + "/report.md"
	if err := os.WriteFile(report, []byte("All checks passed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The child outlives one heartbeat (~667ms), so later writes must use the renewed version.
	f.gate = t.TempDir() + "/gate"
	t.Setenv("ACCP_EXEC_GATE", f.gate)
	code, stdout := runHelper(t, f, context.Background(), "gate", "--report-file", report)
	if code != 0 {
		t.Fatalf("exit %d, paths %v", code, f.paths)
	}
	if !strings.Contains(stdout, "token-present=false run=run_1 task=task_1") || strings.Contains(f.content, "accp_s_") {
		t.Fatalf("child env leaked or missing: %q", stdout)
	}
	if !strings.Contains(f.content, "snapshot-ok=true") || !strings.Contains(f.content, `exit code 0`) {
		t.Fatalf("unexpected evidence: %q", f.content)
	}
	if f.report["kind"] != "COMPLETION_CANDIDATE" || f.report["acceptance_report"] != "All checks passed" ||
		fmt.Sprint(f.report["artifact_ids"]) != "[artifact_1]" {
		t.Fatalf("unexpected report %v", f.report)
	}
	if !f.has("POST /task-runs/run_1/heartbeat") {
		t.Fatalf("no heartbeat in %v", f.paths)
	}
}

func TestExecNonZeroExitReportsFailure(t *testing.T) {
	f := &fakeAPI{}
	code, _ := runHelper(t, f, context.Background(), "fail")
	if code != 3 {
		t.Fatalf("exit %d", code)
	}
	if f.report["kind"] != "FAILURE" || f.report["error_code"] != "EXEC_EXIT_NONZERO" || !strings.Contains(fmt.Sprint(f.report["message"]), "exited with code 3") {
		t.Fatalf("unexpected report %v", f.report)
	}
	if f.has("POST /task-runs/run_1/artifact") {
		t.Fatal("failure must not register completion evidence")
	}
}

func TestExecLeaseLossKillsChild(t *testing.T) {
	for name, heartbeat := range map[string]func(http.ResponseWriter) bool{
		"refused": func(w http.ResponseWriter) bool {
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"code":"RUN_INACTIVE"}`))
			return true
		},
		"canceled": nil, // set below: needs the fake's run document
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeAPI{heartbeat: heartbeat}
			if heartbeat == nil {
				f.heartbeat = func(w http.ResponseWriter) bool {
					f.version++
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{"run": f.run("RUNNING"), "cancel_requested": true, "context_update_available": false})
					return true
				}
			}
			started := time.Now()
			code, _ := runHelper(t, f, context.Background(), "sleep")
			if code != ExitLeaseLost || time.Since(started) > 15*time.Second {
				t.Fatalf("exit %d after %v", code, time.Since(started))
			}
			if f.has("POST /task-runs/run_1/reports") {
				t.Fatal("lease loss must not report")
			}
		})
	}
}

func TestExecInterruptReportsFailure(t *testing.T) {
	f := &fakeAPI{}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(500*time.Millisecond, cancel)
	code, _ := runHelper(t, f, ctx, "sleep")
	if code != ExitInterrupted || f.report["error_code"] != "EXEC_INTERRUPTED" {
		t.Fatalf("exit %d report %v", code, f.report)
	}
}

func TestExecTruncatesOutput(t *testing.T) {
	f := &fakeAPI{}
	code, _ := runHelper(t, f, context.Background(), "big")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if len(f.content) > maxEvidence || !strings.Contains(f.content, "output truncated") || !strings.HasSuffix(strings.TrimRight(f.content, "\r\n"), "END") {
		t.Fatalf("bad evidence: len %d head %q", len(f.content), f.content[:min(200, len(f.content))])
	}
	if !strings.Contains(fmt.Sprint(f.report["acceptance_report"]), "truncated: true") {
		t.Fatalf("summary should mention truncation: %v", f.report)
	}
}

func TestEvidenceSanitizesAndBounds(t *testing.T) {
	tail := &tailBuffer{max: 8}
	_, _ = tail.Write([]byte("0123456789"))
	_, _ = tail.Write([]byte("ab\x00c"))
	data, total := tail.snapshot()
	if string(data) != "6789ab\x00c" || total != 14 {
		t.Fatalf("tail %q total %d", data, total)
	}
	text, truncated := evidence("h\n", data, total)
	if !truncated || strings.ContainsRune(text, 0) || !strings.HasSuffix(text, "6789abc") {
		t.Fatalf("evidence %q", text)
	}
	// "\xff" becomes a 3-byte replacement rune; the cut must land on a rune start.
	if s, cut := sanitize("éaa\xff", 4); !cut || s != "a\uFFFD" {
		t.Fatalf("sanitize %q %t", s, cut)
	}
}

func TestChildEnvDropsSessionToken(t *testing.T) {
	env := childEnv([]string{"PATH=/bin", "accp_session_token=x", "ACCP_RUN_ID=old"}, map[string]string{"ACCP_RUN_ID": "run_1"})
	if strings.Join(env, ";") != "PATH=/bin;ACCP_RUN_ID=run_1" {
		t.Fatalf("env %v", env)
	}
}

func TestParseExecArgs(t *testing.T) {
	if _, err := ParseExecArgs([]string{"--project", "project_1", "--", "go"}); err == nil {
		t.Fatal("missing base revision accepted")
	}
	if _, err := ParseExecArgs([]string{"--project", "project_1", "--base-revision", "abc"}); err == nil {
		t.Fatal("missing command accepted")
	}
	o, err := ParseExecArgs([]string{"--project", "project_1", "--base-revision", "abc", "--task", "task_1", "--test-report", "tr.txt", "--artifacts-file", "arts.json", "--", "go", "test", "--", "-v"})
	if err != nil || o.TaskID != "task_1" || o.TestReport != "tr.txt" || o.ArtifactsFile != "arts.json" || o.Grace != 10*time.Second || strings.Join(o.Command, " ") != "go test -- -v" {
		t.Fatalf("parsed %+v, %v", o, err)
	}
}

func TestExecExtraArtifactsAndContextDriftNotice(t *testing.T) {
	dir := t.TempDir()
	testReport := dir + "/tests.log"
	docFile := dir + "/notes.md"
	artifactsJSON := dir + "/artifacts.json"
	_ = os.WriteFile(testReport, []byte("PASS ok github.com/JavaWeh/ACCP\n"), 0o600)
	_ = os.WriteFile(docFile, []byte("# Design notes\n"), 0o600)
	spec, _ := json.Marshal([]map[string]any{
		{"kind": "DOCUMENT", "path": docFile, "media_type": "text/markdown"},
		{
			"kind":               "COMMIT",
			"uri":                "https://github.com/org/repo/commit/" + strings.Repeat("a", 40),
			"content_digest":     "sha256:" + strings.Repeat("b", 64),
			"immutable_revision": strings.Repeat("a", 40),
		},
	})
	_ = os.WriteFile(artifactsJSON, spec, 0o600)

	f := &fakeAPI{}
	f.gate = dir + "/gate"
	t.Setenv("ACCP_EXEC_GATE", f.gate)
	f.heartbeat = func(w http.ResponseWriter) bool {
		_ = os.WriteFile(f.gate, nil, 0o600)
		f.version++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"run": f.run("RUNNING"), "cancel_requested": false, "context_update_available": true})
		return true
	}

	t.Setenv("ACCP_EXEC_HELPER", "gate")
	t.Setenv("ACCP_SESSION_TOKEN", "accp_s_secret_must_not_leak")
	srv := httptest.NewServer(f)
	defer srv.Close()
	c, err := client.New(srv.URL, "accp_s_test")
	if err != nil {
		t.Fatal(err)
	}
	o, err := ParseExecArgs([]string{
		"--project", "project_1", "--base-revision", "abc123", "--grace", "2s",
		"--test-report", testReport, "--artifacts-file", artifactsJSON,
		"--", os.Args[0], "-test.run=^TestHelperProcess$",
	})
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr strings.Builder
	o.Stdout, o.Stderr, o.poll = &stdout, &stderr, 20*time.Millisecond
	code := runExec(context.Background(), c, o)
	if code != 0 {
		t.Fatalf("exit %d, stderr=%s", code, stderr.String())
	}
	if len(f.artifacts) != 4 {
		t.Fatalf("expected 4 registered artifacts (tail + test-report + doc + commit), got %d: %+v", len(f.artifacts), f.artifacts)
	}
	if f.artifacts[1]["kind"] != "TEST_REPORT" || f.artifacts[2]["kind"] != "DOCUMENT" || f.artifacts[3]["kind"] != "COMMIT" {
		t.Fatalf("unexpected artifact kinds: %+v", f.artifacts)
	}
	if fmt.Sprint(f.report["artifact_ids"]) != "[artifact_1 artifact_2 artifact_3 artifact_4]" {
		t.Fatalf("unexpected report artifact_ids: %v", f.report["artifact_ids"])
	}
	if strings.Count(stderr.String(), "newer Context version was published") != 1 {
		t.Fatalf("expected one-time context drift notice on stderr, got: %s", stderr.String())
	}
}

func TestExecInvalidArtifactsFileFailsClosed(t *testing.T) {
	badFile := t.TempDir() + "/bad.json"
	_ = os.WriteFile(badFile, []byte(`[{"kind":"UNKNOWN","path":"x"}]`), 0o600)
	f := &fakeAPI{}
	code, _ := runHelper(t, f, context.Background(), "ok", "--artifacts-file", badFile)
	if code != ExitBridgeError {
		t.Fatalf("expected ExitBridgeError, got %d", code)
	}
	if f.report["kind"] != "FAILURE" || f.report["error_code"] != "EXEC_SETUP_FAILED" {
		t.Fatalf("expected setup failure report, got %+v", f.report)
	}
	if len(f.artifacts) != 0 {
		t.Fatalf("invalid spec must fail before registering artifacts, got %+v", f.artifacts)
	}
}
