package controlplane

// F13 (M07) Context version drift inspection. A Task pins exact ContextVersion
// IDs, and an active TaskRun freezes them into an immutable ContextSnapshot.
// This read-only view lets Owners and Agents inspect whether any pinned Context
// has a newer published version without mutating the task or any Run snapshot.

type driftEntry struct {
	ContextID          string
	ContextName        string
	PinnedVersionID    string
	PinnedRevision     string
	LatestVersionID    string
	LatestRevision     string
}

func buildContextDrift(taskID string, hasActiveRun bool, entries []driftEntry) Object {
	items := make([]Object, 0, len(entries))
	driftedCount := 0
	for _, e := range entries {
		drifted := e.LatestVersionID != "" && e.LatestVersionID != e.PinnedVersionID
		if drifted {
			driftedCount++
		}
		item := Object{
			"context_id":                  e.ContextID,
			"context_name":                e.ContextName,
			"pinned_version_id":           e.PinnedVersionID,
			"pinned_source_revision":      e.PinnedRevision,
			"latest_published_version_id": nullableString(e.LatestVersionID),
			"latest_source_revision":      nullableString(e.LatestRevision),
			"drifted":                     drifted,
		}
		items = append(items, item)
	}
	return Object{
		"task_id":        taskID,
		"has_active_run": hasActiveRun,
		"drifted_count":  driftedCount,
		"items":          items,
	}
}

func nullableString(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func getTaskContextDrift(q *request) (reply, error) {
	taskID := q.http.PathValue("id")
	var hasActiveRun bool
	if err := q.tx.QueryRow(q.http.Context(),
		`SELECT EXISTS(SELECT 1 FROM task_runs WHERE task_id=$1 AND project_id=$2 AND organization_id=$3 AND status='RUNNING')`,
		taskID, q.project, q.org).Scan(&hasActiveRun); err != nil {
		return reply{}, err
	}
	rows, err := q.tx.Query(q.http.Context(), `
		SELECT tc.context_id,
		       coalesce(c.document->>'name', ''),
		       tc.version_id,
		       coalesce(pinned.document->>'source_revision', ''),
		       coalesce(c.document->>'current_published_version_id', ''),
		       coalesce(latest.document->>'source_revision', '')
		FROM task_contexts tc
		JOIN contexts c ON c.id=tc.context_id AND c.project_id=tc.project_id AND c.organization_id=tc.organization_id
		JOIN context_versions pinned ON pinned.id=tc.version_id AND pinned.project_id=tc.project_id AND pinned.organization_id=tc.organization_id
		LEFT JOIN context_versions latest ON latest.id=(c.document->>'current_published_version_id') AND latest.project_id=tc.project_id AND latest.organization_id=tc.organization_id
		WHERE tc.task_id=$1 AND tc.project_id=$2 AND tc.organization_id=$3
		ORDER BY tc.context_id`, taskID, q.project, q.org)
	if err != nil {
		return reply{}, err
	}
	defer rows.Close()
	entries := []driftEntry{}
	for rows.Next() {
		var e driftEntry
		if err = rows.Scan(&e.ContextID, &e.ContextName, &e.PinnedVersionID, &e.PinnedRevision, &e.LatestVersionID, &e.LatestRevision); err != nil {
			return reply{}, err
		}
		entries = append(entries, e)
	}
	if err = rows.Err(); err != nil {
		return reply{}, err
	}
	return reply{status: 200, body: buildContextDrift(taskID, hasActiveRun, entries)}, nil
}
