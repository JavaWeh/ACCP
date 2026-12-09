package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// retentionWindow is governance's event read-back horizon (docs/governance.md:54):
// events stay readable for 7 days, so rows in the event_feed and notifications
// projections older than this window are past the read window and physically
// reapable. Terminal webhook deliveries (delivered or abandoned) are retained
// for 30 days before becoming reapable; expired idempotency caches are reapable
// once expires_at has passed. None of the 17 WORM tables are ever touched.
const (
	retentionWindow        = "7 days"
	webhookRetentionWindow = "30 days"
	defaultRetentionBatch  = 5000
	maxRetentionBatch      = 50000
)

type reapableTableSpec struct {
	table     string
	ageColumn string
	predicate string
	optional  bool
}

// reapableTableSpecs is the closed static whitelist of non-WORM tables that
// retention-plan measures and retention-apply may reap in bounded batches.
var reapableTableSpecs = []reapableTableSpec{
	{table: "event_feed", ageColumn: "recorded_at", predicate: "recorded_at < now()-interval '" + retentionWindow + "'"},
	{table: "notifications", ageColumn: "occurred_at", predicate: "occurred_at < now()-interval '" + retentionWindow + "'"},
	{table: "idempotency_records", ageColumn: "expires_at", predicate: "expires_at < now()", optional: true},
	{table: "organization_idempotency", ageColumn: "expires_at", predicate: "expires_at < now()", optional: true},
	{table: "webhook_deliveries", ageColumn: "coalesce(delivered_at,abandoned_at)", predicate: "coalesce(delivered_at,abandoned_at) < now()-interval '" + webhookRetentionWindow + "'", optional: true},
}

// ProtectedTable names a table that is intentionally never reaped. Each is made
// WORM at the database layer by an immutable trigger (and grants.sql withholds
// DELETE from the runtime roles), so it holds retained audit/evidence that
// governance.md:54 forbids cleaning independently.
type ProtectedTable struct {
	Table   string `json:"table"`
	Trigger string `json:"trigger"`
	Reason  string `json:"reason"`
}

// protectedTables mirrors the immutable triggers declared in
// internal/database/migrations/*.sql. The retention plan lists these so a
// reviewer can confirm at a glance that audit, snapshots, run reports,
// artifacts, approvals and the outbox intent ledger are all out of scope.
var protectedTables = []ProtectedTable{
	{Table: "organization_audit", Trigger: "immutable_organization_audit", Reason: "organization audit trail"},
	{Table: "audit_records", Trigger: "immutable_audit", Reason: "180-day audit metadata (WORM)"},
	{Table: "context_contents", Trigger: "immutable_content", Reason: "immutable context content"},
	{Table: "context_versions", Trigger: "immutable_version", Reason: "immutable context version"},
	{Table: "context_snapshots", Trigger: "immutable_snapshot", Reason: "retained execution snapshot"},
	{Table: "snapshot_entries", Trigger: "immutable_snapshot_entry", Reason: "retained snapshot entry"},
	{Table: "run_reports", Trigger: "immutable_run_report", Reason: "30-day run report (WORM)"},
	{Table: "artifact_contents", Trigger: "immutable_artifact_content", Reason: "immutable artifact content"},
	{Table: "artifacts", Trigger: "immutable_artifact_identity", Reason: "immutable artifact identity"},
	{Table: "task_runs", Trigger: "immutable_run_identity", Reason: "immutable run identity"},
	{Table: "tool_invocations", Trigger: "immutable_invocation_binding", Reason: "immutable tool invocation binding"},
	{Table: "approvals", Trigger: "immutable_approval", Reason: "immutable approval record"},
	{Table: "artifact_reviews", Trigger: "immutable_artifact_review", Reason: "immutable artifact review"},
	{Table: "task_reviews", Trigger: "immutable_task_review", Reason: "immutable task review"},
	{Table: "artifact_verifications", Trigger: "immutable_artifact_verification", Reason: "immutable artifact verification"},
	{Table: "maintenance_records", Trigger: "immutable_maintenance_record", Reason: "immutable maintenance record"},
	{Table: "outbox_events", Trigger: "immutable_outbox_intent", Reason: "event intent ledger (replay source)"},
}

// TablePlan reports, for one reapable projection table, how many rows exist and
// how many sit past the retention window. Unread/Read split the candidates for
// notifications only (nil for event_feed) so an operator can see honestly that
// reaping would drop never-read notifications.
type TablePlan struct {
	Table      string     `json:"table"`
	AgeColumn  string     `json:"age_column"`
	Total      int64      `json:"total"`
	Candidates int64      `json:"candidates"`
	Oldest     *time.Time `json:"oldest,omitempty"`
	Unread     *int64     `json:"candidates_unread,omitempty"`
	Read       *int64     `json:"candidates_read,omitempty"`
}

// Guard is a reference-safety assertion proving the plan would not strand or
// orphan retained evidence. Count carries the measured value behind the claim.
type Guard struct {
	Name   string `json:"name"`
	Count  int64  `json:"count"`
	Detail string `json:"detail"`
}

// RetentionPlan is the read-only output of `accp-ops retention-plan`. DryRun is
// always true: this command issues no DELETE and changes no grants.
type RetentionPlan struct {
	DryRun           bool             `json:"dry_run"`
	Window           string           `json:"window"`
	GeneratedAt      time.Time        `json:"generated_at"`
	WouldDeleteTotal int64            `json:"would_delete_total"`
	Tables           []TablePlan      `json:"tables"`
	Guards           []Guard          `json:"guards"`
	Protected        []ProtectedTable `json:"protected"`
}

// feedCounts and notifCounts are the raw measurements for each projection table.
type feedCounts struct {
	total, candidates int64
	oldest            *time.Time
}

type notifCounts struct {
	total, candidates, unread, read int64
	oldest                          *time.Time
}

// PlanRetention measures reap candidates in the two projection tables and
// returns the dry-run plan. It only issues SELECTs, so a read-only role can run
// it. The apply path is deliberately absent (see .handoff/f9-f10-plan.md D1).
func PlanRetention(ctx context.Context, url string) (*RetentionPlan, error) {
	db, err := pgx.Connect(ctx, url)
	if err != nil {
		return nil, errors.New("database unavailable")
	}
	defer db.Close(ctx)
	return planRetention(ctx, db, "accp,public")
}

// planRetention runs the read-only measurements against db using searchPath.
// The explicit search path lets tests target an isolated schema.
func planRetention(ctx context.Context, db *pgx.Conn, searchPath string) (*RetentionPlan, error) {
	if _, err := db.Exec(ctx, `SET search_path=`+searchPath); err != nil {
		return nil, err
	}
	var feed feedCounts
	if err := db.QueryRow(ctx, `SELECT count(*),
		count(*) FILTER (WHERE recorded_at < now()-interval '`+retentionWindow+`'),
		min(recorded_at)
		FROM event_feed`).Scan(&feed.total, &feed.candidates, &feed.oldest); err != nil {
		return nil, err
	}
	var notif notifCounts
	if err := db.QueryRow(ctx, `SELECT count(*),
		count(*) FILTER (WHERE occurred_at < now()-interval '`+retentionWindow+`'),
		count(*) FILTER (WHERE occurred_at < now()-interval '`+retentionWindow+`' AND read_at IS NULL),
		count(*) FILTER (WHERE occurred_at < now()-interval '`+retentionWindow+`' AND read_at IS NOT NULL),
		min(occurred_at)
		FROM notifications`).Scan(&notif.total, &notif.candidates, &notif.unread, &notif.read, &notif.oldest); err != nil {
		return nil, err
	}
	// Count foreign keys that reference notifications; zero proves reaping a
	// notification cannot orphan a child row (memberships is the referenced
	// parent and is never touched).
	var notifDependents int64
	if err := db.QueryRow(ctx, `SELECT count(*) FROM pg_constraint
		WHERE contype='f' AND confrelid='notifications'::regclass`).Scan(&notifDependents); err != nil {
		return nil, err
	}
	extras := []TablePlan{}
	for _, spec := range reapableTableSpecs {
		if !spec.optional {
			continue
		}
		var exists bool
		if err := db.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, spec.table).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		var total, candidates int64
		var oldest *time.Time
		q := fmt.Sprintf(`SELECT count(*), count(*) FILTER (WHERE %s), min(%s) FROM %s`, spec.predicate, spec.ageColumn, spec.table)
		if err := db.QueryRow(ctx, q).Scan(&total, &candidates, &oldest); err != nil {
			return nil, err
		}
		extras = append(extras, TablePlan{
			Table:      spec.table,
			AgeColumn:  spec.ageColumn,
			Total:      total,
			Candidates: candidates,
			Oldest:     oldest,
		})
	}
	return assemblePlanWithExtras(retentionWindow, feed, notif, notifDependents, extras), nil
}

// assemblePlan builds the plan from measured counts. It is pure so the summing,
// unread/read split and guard wording stay unit-testable without a database.
func assemblePlan(window string, feed feedCounts, notif notifCounts, notifDependents int64) *RetentionPlan {
	return assemblePlanWithExtras(window, feed, notif, notifDependents, nil)
}

func assemblePlanWithExtras(window string, feed feedCounts, notif notifCounts, notifDependents int64, extras []TablePlan) *RetentionPlan {
	unread, read := notif.unread, notif.read
	tables := []TablePlan{
		{
			Table:      "event_feed",
			AgeColumn:  "recorded_at",
			Total:      feed.total,
			Candidates: feed.candidates,
			Oldest:     feed.oldest,
		},
		{
			Table:      "notifications",
			AgeColumn:  "occurred_at",
			Total:      notif.total,
			Candidates: notif.candidates,
			Oldest:     notif.oldest,
			Unread:     &unread,
			Read:       &read,
		},
	}
	totalCandidates := feed.candidates + notif.candidates
	for _, ex := range extras {
		tables = append(tables, ex)
		totalCandidates += ex.Candidates
	}
	guards := []Guard{
		{
			Name:   "outbox_events_retained",
			Count:  feed.candidates,
			Detail: "event_feed.event_id references the protected outbox_events ledger; reaping these feed rows deletes 0 outbox rows, so replay can rebuild the feed.",
		},
		{
			Name:   "notifications_no_dependents",
			Count:  notifDependents,
			Detail: "foreign keys referencing notifications (must be 0): no child row is orphaned by reaping a notification.",
		},
	}
	return &RetentionPlan{
		DryRun:           true,
		Window:           window,
		GeneratedAt:      time.Now().UTC(),
		WouldDeleteTotal: totalCandidates,
		Tables:           tables,
		Guards:           guards,
		Protected:        protectedTables,
	}
}

// TableApplyResult records the rows deleted from one whitelisted non-WORM table.
type TableApplyResult struct {
	Table   string `json:"table"`
	Deleted int64  `json:"deleted"`
	Batches int    `json:"batches"`
}

// RetentionApplyResult is the audited output of `accp-ops retention-apply`.
type RetentionApplyResult struct {
	DryRun        bool               `json:"dry_run"`
	OperationID   string             `json:"operation_id"`
	ActorID       string             `json:"actor_id"`
	Reason        string             `json:"reason"`
	Window        string             `json:"window"`
	WebhookWindow string             `json:"webhook_window"`
	BatchSize     int                `json:"batch_size"`
	AppliedAt     time.Time          `json:"applied_at"`
	DeletedTotal  int64              `json:"deleted_total"`
	Tables        []TableApplyResult `json:"tables"`
	Protected     []ProtectedTable   `json:"protected"`
}

func isProtectedTable(table string) bool {
	for _, p := range protectedTables {
		if p.Table == table {
			return true
		}
	}
	return false
}

func validateRetentionApplyArgs(actor, reason string, batchSize int) error {
	if strings.TrimSpace(actor) == "" {
		return errors.New("accountable admin --actor is required")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 2000 {
		return errors.New("bounded --reason (1..2000 chars) is required")
	}
	if batchSize < 1 || batchSize > maxRetentionBatch {
		return fmt.Errorf("--batch-size must be between 1 and %d", maxRetentionBatch)
	}
	for _, spec := range reapableTableSpecs {
		if isProtectedTable(spec.table) {
			return fmt.Errorf("refusing to reap protected WORM table %q", spec.table)
		}
	}
	return nil
}

// ApplyRetention deletes expired rows strictly from whitelisted non-WORM
// projection and cache tables in bounded CTID batches and records an immutable
// maintenance_records entry. It requires the local operator/migrator database
// credential; runtime roles (accp_api, accp_worker) never receive DELETE grants.
func ApplyRetention(ctx context.Context, url, actor, reason string, batchSize int) (*RetentionApplyResult, error) {
	if batchSize == 0 {
		batchSize = defaultRetentionBatch
	}
	if err := validateRetentionApplyArgs(actor, reason, batchSize); err != nil {
		return nil, err
	}
	db, err := pgx.Connect(ctx, url)
	if err != nil {
		return nil, errors.New("database unavailable")
	}
	defer db.Close(ctx)
	return applyRetention(ctx, db, "accp,public", actor, reason, batchSize)
}

func applyRetention(ctx context.Context, db *pgx.Conn, searchPath, actor, reason string, batchSize int) (*RetentionApplyResult, error) {
	if err := validateRetentionApplyArgs(actor, reason, batchSize); err != nil {
		return nil, err
	}
	if _, err := db.Exec(ctx, `SET search_path=`+searchPath); err != nil {
		return nil, err
	}
	var allowed bool
	if err := db.QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM human_users h
		WHERE h.id=$1 AND h.active AND (
			h.is_org_admin OR EXISTS(
				SELECT 1 FROM memberships m WHERE m.user_id=h.id AND m.active AND 'ADMIN'=ANY(m.roles)
			)
		)
	)`, actor).Scan(&allowed); err != nil {
		return nil, err
	}
	if !allowed {
		return nil, errors.New("actor must be an active administrator")
	}
	plan, err := planRetention(ctx, db, searchPath)
	if err != nil {
		return nil, err
	}
	for _, g := range plan.Guards {
		if g.Name == "notifications_no_dependents" && g.Count != 0 {
			return nil, fmt.Errorf("refusing retention-apply: notifications has %d foreign-key dependents", g.Count)
		}
	}

	started := time.Now().UTC()
	opID := "retention_" + started.Format("20060102T150405.000000000")
	results := make([]TableApplyResult, 0, len(reapableTableSpecs))
	var deletedTotal int64

	for _, spec := range reapableTableSpecs {
		if isProtectedTable(spec.table) {
			return nil, fmt.Errorf("refusing to reap protected WORM table %q", spec.table)
		}
		if spec.optional {
			var exists bool
			if err := db.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, spec.table).Scan(&exists); err != nil {
				return nil, err
			}
			if !exists {
				continue
			}
		}
		var tableDeleted int64
		batches := 0
		delSQL := fmt.Sprintf(`DELETE FROM %s WHERE ctid IN (SELECT ctid FROM %s WHERE %s LIMIT $1)`, spec.table, spec.table, spec.predicate)
		for {
			tx, err := db.Begin(ctx)
			if err != nil {
				return nil, err
			}
			if _, err = tx.Exec(ctx, `SET LOCAL search_path=`+searchPath); err != nil {
				_ = tx.Rollback(ctx)
				return nil, err
			}
			tag, err := tx.Exec(ctx, delSQL, batchSize)
			if err != nil {
				_ = tx.Rollback(ctx)
				return nil, err
			}
			if err = tx.Commit(ctx); err != nil {
				return nil, err
			}
			n := tag.RowsAffected()
			if n > 0 {
				tableDeleted += n
				batches++
			}
			if n < int64(batchSize) {
				break
			}
		}
		deletedTotal += tableDeleted
		results = append(results, TableApplyResult{Table: spec.table, Deleted: tableDeleted, Batches: batches})
	}

	details, _ := json.Marshal(map[string]any{
		"window":         retentionWindow,
		"webhook_window": webhookRetentionWindow,
		"batch_size":     batchSize,
		"deleted_total":  deletedTotal,
		"tables":         results,
	})
	if _, err = db.Exec(ctx, `INSERT INTO maintenance_records(operation_id,action,actor_id,reason,phase,details) VALUES($1,'retention.apply',$2,$3,'SUCCEEDED',$4)`,
		opID, actor, strings.TrimSpace(reason), details); err != nil {
		return nil, err
	}
	return &RetentionApplyResult{
		DryRun:        false,
		OperationID:   opID,
		ActorID:       actor,
		Reason:        strings.TrimSpace(reason),
		Window:        retentionWindow,
		WebhookWindow: webhookRetentionWindow,
		BatchSize:     batchSize,
		AppliedAt:     time.Now().UTC(),
		DeletedTotal:  deletedTotal,
		Tables:        results,
		Protected:     protectedTables,
	}, nil
}
