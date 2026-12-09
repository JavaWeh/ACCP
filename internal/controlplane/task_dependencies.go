package controlplane

import "encoding/json"

// listTaskDependenciesBy queries task_dependencies filtered optionally by
// successor_task_id (predecessors of a task), predecessor_task_id (dependents
// waiting on a task), or unfiltered (project-wide DAG edges), hydrating the
// server-resolved artifact pointer when present.
func listTaskDependenciesBy(filterColumn string) func(*request) (reply, error) {
	return func(q *request) (reply, error) {
		limit, cursor, err := pageParams(q.http)
		if err != nil {
			return reply{}, err
		}
		sql := `SELECT document,resolved_artifact_id FROM task_dependencies WHERE project_id=$1 AND organization_id=$2 AND id>$3`
		args := []any{q.project, q.org, cursor, limit + 1}
		if filterColumn != "" {
			sql += ` AND ` + filterColumn + `=$5`
			args = append(args, q.http.PathValue("id"))
		}
		rows, err := q.tx.Query(q.http.Context(), sql+` ORDER BY id LIMIT $4`, args...)
		if err != nil {
			return reply{}, err
		}
		defer rows.Close()
		items := []Object{}
		for rows.Next() {
			var data []byte
			var resolved *string
			if err = rows.Scan(&data, &resolved); err != nil {
				return reply{}, err
			}
			var doc Object
			if err = json.Unmarshal(data, &doc); err != nil {
				return reply{}, err
			}
			if resolved != nil && *resolved != "" {
				doc["resolved_artifact_id"] = *resolved
			}
			items = append(items, doc)
		}
		return page(q.http, items, limit), rows.Err()
	}
}

// listTaskAssignments lists task assignments with their live active flag
// hydrated from the relational column so callers can identify the current target.
func listTaskAssignments(q *request) (reply, error) {
	limit, cursor, err := pageParams(q.http)
	if err != nil {
		return reply{}, err
	}
	rows, err := q.tx.Query(q.http.Context(),
		`SELECT document,active FROM assignments WHERE project_id=$1 AND organization_id=$2 AND id>$3 AND task_id=$5 ORDER BY id LIMIT $4`,
		q.project, q.org, cursor, limit+1, q.http.PathValue("id"))
	if err != nil {
		return reply{}, err
	}
	defer rows.Close()
	items := []Object{}
	for rows.Next() {
		var data []byte
		var active bool
		if err = rows.Scan(&data, &active); err != nil {
			return reply{}, err
		}
		var doc Object
		if err = json.Unmarshal(data, &doc); err != nil {
			return reply{}, err
		}
		doc["active"] = active
		items = append(items, doc)
	}
	return page(q.http, items, limit), rows.Err()
}
