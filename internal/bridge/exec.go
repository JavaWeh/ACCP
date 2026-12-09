package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/JavaWeh/ACCP/pkg/client"
)

// Exit codes of accp-bridge exec besides the child's own exit code.
const (
	ExitBridgeError = 1   // setup, API or bridge failure
	ExitLeaseLost   = 75  // lease lost, heartbeat refused or Run canceled; nothing reported
	ExitInterrupted = 130 // accp-bridge itself was interrupted
)

const (
	maxEvidence       = 262144 // artifact-contents limit (256 KiB)
	maxReportFile     = 65536
	maxExtraArtifacts = 10
	evidenceReserve   = 1024 // header and truncation note
	execUsage         = "usage: accp-bridge exec --project ID --base-revision SHA [--task ID] [--report-file PATH] [--test-report PATH] [--artifacts-file PATH] [--grace 10s] -- CMD [ARGS...]"
)

// ExecOptions configures a managed execution: the Bridge holds the Run lease
// while a non-MCP child process works, then reports the outcome.
type ExecOptions struct {
	ProjectID, BaseRevision, TaskID, ReportFile string
	TestReport, ArtifactsFile                   string
	Grace                                       time.Duration
	Command                                     []string
	Stdin                                       io.Reader
	Stdout, Stderr                              io.Writer
	poll                                        time.Duration
}

// ParseExecArgs parses the arguments following "accp-bridge exec".
func ParseExecArgs(args []string) (ExecOptions, error) {
	var o ExecOptions
	fs := flag.NewFlagSet("exec", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.ProjectID, "project", "", "")
	fs.StringVar(&o.BaseRevision, "base-revision", "", "")
	fs.StringVar(&o.TaskID, "task", "", "")
	fs.StringVar(&o.ReportFile, "report-file", "", "")
	fs.StringVar(&o.TestReport, "test-report", "", "")
	fs.StringVar(&o.ArtifactsFile, "artifacts-file", "", "")
	fs.DurationVar(&o.Grace, "grace", 10*time.Second, "")
	if err := fs.Parse(args); err != nil {
		return o, fmt.Errorf("%v\n%s", err, execUsage)
	}
	o.Command = fs.Args()
	switch {
	case !identifier.MatchString(o.ProjectID), strings.TrimSpace(o.BaseRevision) == "":
		return o, errors.New("--project and --base-revision are required\n" + execUsage)
	case o.TaskID != "" && !identifier.MatchString(o.TaskID):
		return o, errors.New("invalid --task\n" + execUsage)
	case o.Grace <= 0 || o.Grace > 10*time.Minute:
		return o, errors.New("--grace must be between 0 and 10m\n" + execUsage)
	case len(o.Command) == 0 || o.Command[0] == "":
		return o, errors.New("missing command after --\n" + execUsage)
	}
	return o, nil
}

// Exec claims a Run, runs the child while renewing the lease and reports the
// outcome. It returns the process exit code. Success is only ever a
// COMPLETION_CANDIDATE for human review; child output is stored as Artifact
// evidence and never placed in reports or events.
func Exec(ctx context.Context, c *client.Client, o ExecOptions) int {
	return runExec(ctx, c, o)
}

func runExec(ctx context.Context, c apiCaller, o ExecOptions) int {
	if o.Stdout == nil {
		o.Stdout = io.Discard
	}
	if o.Stderr == nil {
		o.Stderr = io.Discard
	} else if o.Stderr != io.Discard {
		o.Stderr = &syncWriter{w: o.Stderr}
	}
	if o.poll <= 0 {
		o.poll = 500 * time.Millisecond
	}
	logf := func(format string, args ...any) {
		fmt.Fprintf(o.Stderr, "accp-bridge exec: "+format+"\n", args...)
	}
	leases := newLeaseSet(c)
	defer leases.cancel()

	claim := client.Object{"project_id": o.ProjectID, "base_revision": o.BaseRevision}
	if o.TaskID != "" {
		claim["task_id"] = o.TaskID
	}
	res, err := execWrite(ctx, leases, "/task-runs/claim", Input{Body: claim, IdempotencyKey: client.NewKey()})
	if err != nil {
		logf("claim failed: %v", err)
		return ExitBridgeError
	}
	run, _ := res.Body["run"].(map[string]any)
	runID, taskID := stringField(run, "id"), stringField(run, "task_id")
	leases.mu.Lock()
	r := leases.runs[runID]
	leases.mu.Unlock()
	if r == nil {
		logf("claim returned no managed Run")
		return ExitBridgeError
	}
	e := &execution{leases: leases, r: r, logf: logf, name: filepath.Base(o.Command[0])}
	logf("claimed Run %s for Task %s", runID, taskID)

	dir, err := os.MkdirTemp("", "accp-exec-*")
	if err != nil {
		return e.setupFailed("cannot create snapshot directory")
	}
	defer os.RemoveAll(dir)
	snapshotFile := filepath.Join(dir, "snapshot.json")
	if err = writeSnapshot(ctx, leases, stringField(run, "context_snapshot_id"), snapshotFile); err != nil {
		logf("snapshot: %v", err)
		return e.setupFailed("cannot read the Run's Context snapshot")
	}

	tail := &tailBuffer{max: maxEvidence - evidenceReserve}
	cmd := exec.Command(o.Command[0], o.Command[1:]...)
	cmd.Env = childEnv(os.Environ(), map[string]string{"ACCP_RUN_ID": runID, "ACCP_TASK_ID": taskID, "ACCP_SNAPSHOT_FILE": snapshotFile})
	cmd.Stdin = o.Stdin
	cmd.Stdout = io.MultiWriter(o.Stdout, tail)
	cmd.Stderr = io.MultiWriter(o.Stderr, tail)
	cmd.WaitDelay = o.Grace // do not hang on grandchildren holding output pipes
	if err = cmd.Start(); err != nil {
		logf("start: %v", err)
		return e.setupFailed(fmt.Sprintf("command %q could not be started", e.name))
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(o.poll)
	defer ticker.Stop()
	var waitErr error
	notifiedDrift := false
wait:
	for {
		select {
		case waitErr = <-done:
			break wait
		case <-ctx.Done():
			logf("interrupted; stopping child")
			stopChild(cmd.Process, done, o.Grace)
			if st := e.supervise(); st.State == "stopped" {
				logf("lease lost: %s", st.Reason)
				return ExitLeaseLost
			}
			return e.report(client.Object{"kind": "FAILURE", "error_code": "EXEC_INTERRUPTED",
				"message": fmt.Sprintf("accp-bridge exec was interrupted; command %q was stopped", e.name)}, ExitInterrupted)
		case <-ticker.C:
			st := e.supervise()
			if st.ContextUpdateAvailable && !notifiedDrift {
				notifiedDrift = true
				logf("notice: a newer Context version was published; this Run's frozen snapshot remains unchanged")
			}
			if st.State == "stopped" {
				logf("lease lost: %s; stopping child", st.Reason)
				stopChild(cmd.Process, done, o.Grace)
				return ExitLeaseLost
			}
		}
	}
	if st := e.supervise(); st.State == "stopped" {
		logf("lease lost: %s", st.Reason)
		return ExitLeaseLost
	} else if st.ContextUpdateAvailable && !notifiedDrift {
		notifiedDrift = true
		logf("notice: a newer Context version was published; this Run's frozen snapshot remains unchanged")
	}
	code := exitCode(waitErr)
	if code != 0 {
		return e.report(client.Object{"kind": "FAILURE", "error_code": "EXEC_EXIT_NONZERO",
			"message": fmt.Sprintf("command %q exited with code %d", e.name, code)}, code)
	}
	return e.complete(tail, o.ReportFile, o.TestReport, o.ArtifactsFile)
}

type execution struct {
	leases *leaseSet
	r      *runLease
	logf   func(string, ...any)
	name   string
}

// supervise reports local lease state. A supervised live child counts as Run
// use, so the MCP idle limit does not apply while the child runs.
func (e *execution) supervise() *HeartbeatStatus {
	e.r.mu.Lock()
	defer e.r.mu.Unlock()
	now := time.Now()
	if e.r.stopped == "" {
		e.r.lastUse = now
	}
	e.r.live(now)
	return e.r.status()
}

// runWrite sends one fenced Run write with the current version. Final writes
// use their own deadline so that an interrupt can still be reported.
func (e *execution) runWrite(suffix string, body client.Object) (client.Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e.r.mu.Lock()
	in := Input{ID: e.r.id, Body: body, IdempotencyKey: client.NewKey(), Version: e.r.version, FencingToken: e.r.fence}
	e.r.mu.Unlock()
	return execWrite(ctx, e.leases, "/task-runs/"+e.r.id+suffix, in)
}

// report sends a terminal report and returns code on success.
func (e *execution) report(body client.Object, code int) int {
	if _, err := e.runWrite("/reports", body); err != nil {
		return e.writeFailed("report", err)
	}
	e.logf("reported %s", body["kind"])
	return code
}

func (e *execution) setupFailed(message string) int {
	e.report(client.Object{"kind": "FAILURE", "error_code": "EXEC_SETUP_FAILED", "message": message}, 0)
	return ExitBridgeError
}

func (e *execution) writeFailed(step string, err error) int {
	e.logf("%s failed: %v", step, err)
	if e.supervise().State == "stopped" {
		return ExitLeaseLost
	}
	return ExitBridgeError
}

type extraArtifactSpec struct {
	Kind              string   `json:"kind"`
	Path              string   `json:"path,omitempty"`
	MediaType         string   `json:"media_type,omitempty"`
	URI               string   `json:"uri,omitempty"`
	ContentDigest     string   `json:"content_digest,omitempty"`
	ImmutableRevision string   `json:"immutable_revision,omitempty"`
	ContextVersionID  string   `json:"context_version_id,omitempty"`
	ParentArtifactIDs []string `json:"parent_artifact_ids,omitempty"`
}

func (e *execution) complete(tail *tailBuffer, reportFile, testReport, artifactsFile string) int {
	extraSpecs, err := loadExtraArtifacts(testReport, artifactsFile)
	if err != nil {
		e.logf("extra artifacts: %v", err)
		return e.setupFailed("extra artifact specification is invalid or unreadable")
	}
	summary, err := acceptanceReport(reportFile)
	if err != nil {
		e.logf("report file: %v", err)
		return e.setupFailed("acceptance report file is unreadable")
	}
	data, total := tail.snapshot()
	content, truncated := evidence(fmt.Sprintf("# accp-bridge exec output (command %q, exit code 0)\n", e.name), data, total)
	up, err := e.runWrite("/artifact-contents", client.Object{"content": content, "media_type": "text/plain"})
	if err != nil {
		return e.writeFailed("evidence upload", err)
	}
	reg, err := e.runWrite("/artifacts", client.Object{"kind": "DOCUMENT", "uri": up.Body["uri"],
		"content_digest": up.Body["content_digest"], "media_type": up.Body["media_type"]})
	if err != nil {
		return e.writeFailed("artifact registration", err)
	}
	artifactID := stringField(reg.Body, "id")
	artifactIDs := []any{artifactID}
	for _, spec := range extraSpecs {
		id, step, regErr := e.registerExtraArtifact(spec)
		if regErr != nil {
			return e.writeFailed(step, regErr)
		}
		artifactIDs = append(artifactIDs, id)
	}
	if summary == "" {
		summary = fmt.Sprintf("accp-bridge exec: command %q exited with code 0. Combined stdout/stderr tail is attached as artifact %s (truncated: %t; total artifacts: %d). This is a completion candidate for human review.", e.name, artifactID, truncated, len(artifactIDs))
	}
	return e.report(client.Object{"kind": "COMPLETION_CANDIDATE", "artifact_ids": artifactIDs, "acceptance_report": summary}, 0)
}

func (e *execution) registerExtraArtifact(spec extraArtifactSpec) (string, string, error) {
	body := client.Object{"kind": spec.Kind}
	if spec.Path != "" {
		raw, err := readBoundedUTF8(spec.Path, maxEvidence)
		if err != nil {
			return "", "extra artifact read", err
		}
		mediaType := strings.TrimSpace(spec.MediaType)
		if mediaType == "" {
			mediaType = "text/plain"
		}
		up, err := e.runWrite("/artifact-contents", client.Object{"content": raw, "media_type": mediaType})
		if err != nil {
			return "", "extra artifact upload", err
		}
		body["uri"] = up.Body["uri"]
		body["content_digest"] = up.Body["content_digest"]
		body["media_type"] = up.Body["media_type"]
	} else {
		mediaType := strings.TrimSpace(spec.MediaType)
		if mediaType == "" {
			mediaType = "text/plain"
		}
		body["uri"] = spec.URI
		body["content_digest"] = spec.ContentDigest
		body["immutable_revision"] = spec.ImmutableRevision
		body["media_type"] = mediaType
	}
	if spec.ContextVersionID != "" {
		body["context_version_id"] = spec.ContextVersionID
	}
	if len(spec.ParentArtifactIDs) > 0 {
		parents := make([]any, 0, len(spec.ParentArtifactIDs))
		for _, p := range spec.ParentArtifactIDs {
			parents = append(parents, p)
		}
		body["parent_artifact_ids"] = parents
	}
	reg, err := e.runWrite("/artifacts", body)
	if err != nil {
		return "", "extra artifact registration", err
	}
	return stringField(reg.Body, "id"), "", nil
}

func loadExtraArtifacts(testReport, artifactsFile string) ([]extraArtifactSpec, error) {
	specs := []extraArtifactSpec{}
	if testReport != "" {
		if _, err := readBoundedUTF8(testReport, maxEvidence); err != nil {
			return nil, fmt.Errorf("--test-report: %w", err)
		}
		specs = append(specs, extraArtifactSpec{Kind: "TEST_REPORT", Path: testReport, MediaType: "text/plain"})
	}
	if artifactsFile == "" {
		return specs, nil
	}
	f, err := os.Open(artifactsFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxReportFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxReportFile {
		return nil, errors.New("artifacts file exceeds 64 KiB")
	}
	var parsed []extraArtifactSpec
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&parsed); err != nil {
		return nil, err
	}
	if len(parsed) > maxExtraArtifacts {
		return nil, fmt.Errorf("at most %d extra artifacts allowed", maxExtraArtifacts)
	}
	for i, s := range parsed {
		if err := validateExtraArtifactSpec(s); err != nil {
			return nil, fmt.Errorf("artifact[%d]: %w", i, err)
		}
		if s.Path != "" {
			if _, err := readBoundedUTF8(s.Path, maxEvidence); err != nil {
				return nil, fmt.Errorf("artifact[%d]: %w", i, err)
			}
		}
		specs = append(specs, s)
	}
	return specs, nil
}

func validateExtraArtifactSpec(s extraArtifactSpec) error {
	hasPath := strings.TrimSpace(s.Path) != ""
	hasURI := strings.TrimSpace(s.URI) != ""
	if hasPath == hasURI {
		return errors.New("provide exactly one of path or uri")
	}
	if hasPath {
		switch s.Kind {
		case "DOCUMENT", "TEST_REPORT", "API_DOCUMENT":
		default:
			return fmt.Errorf("uploaded artifact kind %q is not allowed", s.Kind)
		}
		if s.Kind == "API_DOCUMENT" && !identifier.MatchString(s.ContextVersionID) {
			return errors.New("API_DOCUMENT requires a valid context_version_id")
		}
		return nil
	}
	switch s.Kind {
	case "COMMIT", "PULL_REQUEST", "CODE_DIFF":
	default:
		return fmt.Errorf("external artifact kind %q is not allowed", s.Kind)
	}
	if strings.TrimSpace(s.ContentDigest) == "" || strings.TrimSpace(s.ImmutableRevision) == "" {
		return errors.New("external Git artifact requires content_digest and immutable_revision")
	}
	return nil
}

func readBoundedUTF8(path string, limit int) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return "", err
	}
	if len(data) > limit {
		return "", fmt.Errorf("file exceeds %d bytes", limit)
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", errors.New("file must be valid UTF-8 text without NUL bytes")
	}
	return string(data), nil
}

// execWrite retries ambiguous failures with the identical request, which the
// lease set and the API treat as an idempotent replay.
func execWrite(ctx context.Context, s *leaseSet, path string, in Input) (client.Response, error) {
	var res client.Response
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return res, err
			case <-time.After(time.Duration(attempt) * time.Second):
			}
		}
		res, _, err = s.call(ctx, "POST", path, in)
		if err == nil || definitive(err) {
			return res, err
		}
	}
	return res, err
}

func writeSnapshot(ctx context.Context, s *leaseSet, id, path string) error {
	if !identifier.MatchString(id) {
		return errors.New("claimed Run has no valid context_snapshot_id")
	}
	res, _, err := s.call(ctx, "GET", "/context-snapshots/"+id, Input{})
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(res.Body, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// childEnv drops the Session token (least privilege) and overrides the Run
// variables. Windows environment names are case-insensitive.
func childEnv(base []string, set map[string]string) []string {
	env := make([]string, 0, len(base)+len(set))
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		drop := strings.EqualFold(name, "ACCP_SESSION_TOKEN")
		for k := range set {
			drop = drop || strings.EqualFold(name, k)
		}
		if !drop {
			env = append(env, kv)
		}
	}
	for k, v := range set {
		env = append(env, k+"="+v)
	}
	return env
}

// stopChild interrupts the child, then kills it after grace. Windows cannot
// deliver an interrupt to another process, so Signal fails and it is killed.
func stopChild(p *os.Process, done <-chan error, grace time.Duration) {
	if p.Signal(os.Interrupt) != nil {
		_ = p.Kill()
	}
	select {
	case <-done:
	case <-time.After(grace):
		_ = p.Kill()
		<-done
	}
}

func exitCode(err error) int {
	if err == nil || errors.Is(err, exec.ErrWaitDelay) { // exited 0; a grandchild kept the pipes open
		return 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() > 0 {
		return exit.ExitCode()
	}
	return 1 // signaled or I/O failure
}

func acceptanceReport(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxReportFile+1))
	if err != nil {
		return "", err
	}
	text, cut := sanitize(string(data), maxReportFile)
	if cut {
		text += "\n[accp-bridge: report file truncated to 64 KiB]"
	}
	return strings.TrimSpace(text), nil
}

// evidence builds bounded artifact text: header, optional truncation note and
// the output tail, without NUL bytes or invalid UTF-8.
func evidence(header string, tail []byte, total int64) (string, bool) {
	body, cut := sanitize(string(tail), maxEvidence-evidenceReserve)
	truncated := cut || int64(len(tail)) < total
	if truncated {
		header += fmt.Sprintf("[accp-bridge: output truncated; showing the last %d of %d bytes]\n", len(body), total)
	}
	header, _ = sanitize(header, evidenceReserve)
	return header + body, truncated
}

// sanitize keeps at most limit bytes of valid UTF-8 without NUL, keeping the end.
func sanitize(s string, limit int) (string, bool) {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "\uFFFD")
	if len(s) <= limit {
		return s, false
	}
	s = s[len(s)-limit:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s, true
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// tailBuffer keeps the last max bytes of combined output with amortized O(1) writes.
type tailBuffer struct {
	mu    sync.Mutex
	buf   []byte
	total int64
	max   int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := len(p)
	t.total += int64(n)
	if len(p) > t.max {
		p = p[len(p)-t.max:]
	}
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2*t.max {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-t.max:]...)
	}
	return n, nil
}

func (t *tailBuffer) snapshot() ([]byte, int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	data := t.buf
	if len(data) > t.max {
		data = data[len(data)-t.max:]
	}
	return bytes.Clone(data), t.total
}
