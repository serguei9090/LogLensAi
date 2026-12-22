package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strings"

	duckdb "github.com/marcboeker/go-duckdb"
)

// This file adds query helpers used only by the clustering worker
// (internal/services/clustering), ported from the raw SQL embedded in
// sidecar/src/workers/clustering.py. It is intentionally kept separate from
// schema.go/migrations.go/settings.go (Phase 1 files this task was told not
// to modify) — nothing here changes schema, it only reads/writes rows.

// UnprocessedLog mirrors one row of clustering.py's
// `SELECT id, workspace_id, source_id, line_id, facets, raw_text FROM logs
// WHERE processed = FALSE ORDER BY id ASC LIMIT ?`
// (clustering.py:266-276, ClusteringWorker._select_unprocessed_logs).
type UnprocessedLog struct {
	ID          int64
	WorkspaceID string
	SourceID    string
	LineID      sql.NullInt64
	FacetsJSON  sql.NullString
	RawText     sql.NullString
}

// SelectUnprocessedLogs fetches up to limit unprocessed log rows, oldest
// first. Mirrors ClusteringWorker._select_unprocessed_logs, including its
// specific tolerance for querying a not-yet-created `logs` table (returns
// an empty result instead of erroring, matching Python's string-matched
// "Table with name logs does not exist" special case).
func (d *DB) SelectUnprocessedLogs(limit int) ([]UnprocessedLog, error) {
	// facets is cast to VARCHAR explicitly: the go-duckdb driver
	// auto-decodes JSON-typed columns into native Go values
	// (map[string]interface{}/[]interface{}) rather than handing back raw
	// text, which sql.NullString.Scan cannot accept ("unsupported Scan,
	// storing driver.Value type map[string]interface {} into type
	// *string") — confirmed empirically against a live ingest+cluster run.
	// Casting in SQL keeps the Go-side type (sql.NullString) simple and
	// matches what every consumer of UnprocessedLog.FacetsJSON already
	// expects (raw JSON text, subsequently json.Unmarshal'd).
	rows, err := d.Conn.Query(
		`SELECT id, workspace_id, source_id, line_id, CAST(facets AS VARCHAR), raw_text
		 FROM logs WHERE processed = FALSE ORDER BY id ASC LIMIT ?`,
		limit,
	)
	if err != nil {
		if strings.Contains(err.Error(), "Table with name logs does not exist") {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()

	var out []UnprocessedLog
	for rows.Next() {
		var u UnprocessedLog
		if err := rows.Scan(&u.ID, &u.WorkspaceID, &u.SourceID, &u.LineID, &u.FacetsJSON, &u.RawText); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// CountUnprocessedLogs returns the current backlog size, for
// clustering.Worker.GetStatus (mirrors ClusteringWorker.get_status,
// clustering.py:959-971).
func (d *DB) CountUnprocessedLogs() (int, error) {
	var n int
	err := d.Conn.QueryRow(`SELECT COUNT(*) FROM logs WHERE processed = FALSE`).Scan(&n)
	if err != nil && strings.Contains(err.Error(), "Table with name logs does not exist") {
		return 0, nil
	}
	return n, err
}

// LogUpdate is one row of the batched (timestamp, level, facets,
// cluster_id, log_id) tuple clustering.py accumulates into its `updates`
// list (e.g. clustering.py:335-343, 391-399) before applying them all in
// one vectorized UPDATE via a temp table (clustering.py:756-775).
type LogUpdate struct {
	Timestamp  sql.NullString
	Level      sql.NullString
	FacetsJSON string
	ClusterID  sql.NullString
	LogID      int64
}

// ClusterIncrement is one (workspace, cluster, template) => count delta,
// mirroring clustering.py's `cluster_increments` dict keyed by
// (ws_id, cluster_id, template) (e.g. clustering.py:333-334).
type ClusterIncrement struct {
	WorkspaceID string
	ClusterID   string
	Template    string
	Count       int
}

// ApplyClusteringBatch atomically applies one clustering-worker cycle's
// results: a batch of LogUpdates (via a temp-table + vectorized JOIN
// UPDATE, mirroring ClusteringWorker._apply_batch_updates's "Performance
// Trick" of avoiding slow row-by-row UPDATEs, clustering.py:745-820) plus
// the derived hourly_cluster_counts increments and cluster count/template
// upserts (clustering.py:776-807).
//
// Note on DuckDB secondary indexes: in go-duckdb v1.8.5, `UPDATE ... FROM`
// against a table with any secondary ART index triggers a spurious duplicate
// primary key constraint error. Because `logs` intentionally has no secondary
// ART indexes (relying on DuckDB columnar scans, zone maps, and
// `PRIMARY KEY (id)`), ApplyClusteringBatch executes directly in a single
// transaction with zero index DDL overhead. Do not re-add secondary ART
// indexes on `logs` while on go-duckdb v1.8.5.
func (d *DB) ApplyClusteringBatch(updates []LogUpdate, increments []ClusterIncrement) error {
	if len(updates) == 0 && len(increments) == 0 {
		return nil
	}

	d.WriteMu.Lock()
	defer d.WriteMu.Unlock()

	ctx := context.Background()
	conn, err := d.Conn.Conn(ctx)
	if err != nil {
		return fmt.Errorf("clustering: acquire conn: %w", err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, `BEGIN TRANSACTION`); err != nil {
		return fmt.Errorf("clustering: begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(ctx, `ROLLBACK`)
		}
	}()

	if err := applyLogUpdatesTx(ctx, conn, updates); err != nil {
		return err
	}
	if err := upsertClustersTx(ctx, conn, increments); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return fmt.Errorf("clustering: commit: %w", err)
	}
	committed = true
	return nil
}

func nullStringValue(ns sql.NullString) any {
	if !ns.Valid {
		return nil
	}
	return ns.String
}

// applyLogUpdatesTx applies a batch of LogUpdates plus the derived
// hourly_cluster_counts increments via a DuckDB temporary table bulk-loaded
// with the native Appender + vectorized JOIN update. Must run inside the same
// explicit transaction on the pinned connection as the rest of
// ApplyClusteringBatch's work.
func applyLogUpdatesTx(ctx context.Context, conn *sql.Conn, updates []LogUpdate) error {
	if len(updates) == 0 {
		return nil
	}

	if _, err := conn.ExecContext(ctx, `CREATE TEMPORARY TABLE updates_temp (ts VARCHAR, lvl VARCHAR, fcts VARCHAR, cid VARCHAR, lid BIGINT)`); err != nil {
		return fmt.Errorf("clustering: creating updates_temp: %w", err)
	}
	// Best-effort cleanup; a failure here shouldn't mask the real error
	// from the caller, and DuckDB drops temp tables on rollback or
	// connection close regardless.
	defer func() { _, _ = conn.ExecContext(ctx, `DROP TABLE IF EXISTS updates_temp`) }()

	if err := conn.Raw(func(driverConn any) error {
		dc, ok := driverConn.(driver.Conn)
		if !ok {
			return fmt.Errorf("clustering: driverConn is not driver.Conn")
		}
		appender, err := duckdb.NewAppenderFromConn(dc, "", "updates_temp")
		if err != nil {
			return fmt.Errorf("clustering: creating updates_temp appender: %w", err)
		}
		closed := false
		defer func() {
			if !closed {
				_ = appender.Close()
			}
		}()

		for _, u := range updates {
			if err := appender.AppendRow(
				nullStringValue(u.Timestamp),
				nullStringValue(u.Level),
				u.FacetsJSON,
				nullStringValue(u.ClusterID),
				u.LogID,
			); err != nil {
				return fmt.Errorf("clustering: appending update row for log %d: %w", u.LogID, err)
			}
		}

		if err := appender.Flush(); err != nil {
			return fmt.Errorf("clustering: flushing updates_temp appender: %w", err)
		}
		if err := appender.Close(); err != nil {
			return fmt.Errorf("clustering: closing updates_temp appender: %w", err)
		}
		closed = true
		return nil
	}); err != nil {
		return err
	}

	if _, err := conn.ExecContext(ctx, `
		UPDATE logs
		SET timestamp = COALESCE(updates_temp.ts, logs.timestamp),
		    level = updates_temp.lvl,
		    facets = updates_temp.fcts::JSON,
		    cluster_id = updates_temp.cid,
		    processed = TRUE
		FROM updates_temp
		WHERE logs.id = updates_temp.lid
	`); err != nil {
		return fmt.Errorf("clustering: applying log updates: %w", err)
	}

	if _, err := conn.ExecContext(ctx, `
		INSERT INTO hourly_cluster_counts (workspace_id, cluster_id, hour_bucket, count)
		SELECT
		    logs.workspace_id,
		    updates_temp.cid,
		    SUBSTRING(REPLACE(COALESCE(updates_temp.ts, logs.timestamp), 'T', ' '), 1, 13) AS hr,
		    COUNT(*)
		FROM updates_temp
		JOIN logs ON logs.id = updates_temp.lid
		WHERE updates_temp.cid IS NOT NULL AND COALESCE(updates_temp.ts, logs.timestamp) IS NOT NULL
		GROUP BY logs.workspace_id, updates_temp.cid, hr
		ON CONFLICT (workspace_id, cluster_id, hour_bucket)
		DO UPDATE SET count = count + excluded.count
	`); err != nil {
		return fmt.Errorf("clustering: upserting hourly_cluster_counts: %w", err)
	}

	return nil
}

type clusterKey struct {
	workspaceID string
	clusterID   string
}

// aggregateClusterIncrements merges duplicate (workspace_id, cluster_id)
// entries by summing Count and keeping the last Template, preserving first-seen
// order so DuckDB's single-statement INSERT ... ON CONFLICT never encounters
// duplicate conflict keys within one batch.
func aggregateClusterIncrements(increments []ClusterIncrement) []ClusterIncrement {
	merged := make([]ClusterIncrement, 0, len(increments))
	idxByKey := make(map[clusterKey]int, len(increments))
	for _, inc := range increments {
		key := clusterKey{workspaceID: inc.WorkspaceID, clusterID: inc.ClusterID}
		if idx, exists := idxByKey[key]; exists {
			merged[idx].Count += inc.Count
			merged[idx].Template = inc.Template
		} else {
			idxByKey[key] = len(merged)
			merged = append(merged, inc)
		}
	}
	return merged
}

// upsertClustersTx applies cluster count increments (and refreshes each
// cluster's stored template) via a DuckDB temporary table bulk-loaded with
// the native Appender + a single vectorized ON CONFLICT DO UPDATE statement.
// Must run inside the same explicit transaction on the pinned connection as
// the rest of ApplyClusteringBatch's work.
func upsertClustersTx(ctx context.Context, conn *sql.Conn, increments []ClusterIncrement) error {
	if len(increments) == 0 {
		return nil
	}

	merged := aggregateClusterIncrements(increments)

	if _, err := conn.ExecContext(ctx, `CREATE TEMPORARY TABLE clusters_temp (workspace_id VARCHAR, cluster_id VARCHAR, template VARCHAR, count INTEGER)`); err != nil {
		return fmt.Errorf("clustering: creating clusters_temp: %w", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, `DROP TABLE IF EXISTS clusters_temp`) }()

	if err := conn.Raw(func(driverConn any) error {
		dc, ok := driverConn.(driver.Conn)
		if !ok {
			return fmt.Errorf("clustering: driverConn is not driver.Conn")
		}
		appender, err := duckdb.NewAppenderFromConn(dc, "", "clusters_temp")
		if err != nil {
			return fmt.Errorf("clustering: creating clusters_temp appender: %w", err)
		}
		closed := false
		defer func() {
			if !closed {
				_ = appender.Close()
			}
		}()

		for _, inc := range merged {
			if err := appender.AppendRow(inc.WorkspaceID, inc.ClusterID, inc.Template, int32(inc.Count)); err != nil {
				return fmt.Errorf("clustering: appending cluster %s/%s: %w", inc.WorkspaceID, inc.ClusterID, err)
			}
		}

		if err := appender.Flush(); err != nil {
			return fmt.Errorf("clustering: flushing clusters_temp appender: %w", err)
		}
		if err := appender.Close(); err != nil {
			return fmt.Errorf("clustering: closing clusters_temp appender: %w", err)
		}
		closed = true
		return nil
	}); err != nil {
		return err
	}

	if _, err := conn.ExecContext(ctx, `
		INSERT INTO clusters (workspace_id, cluster_id, template, count)
		SELECT workspace_id, cluster_id, template, count
		FROM clusters_temp
		ON CONFLICT (workspace_id, cluster_id)
		DO UPDATE SET count = count + excluded.count, template = excluded.template
	`); err != nil {
		return fmt.Errorf("clustering: upserting clusters: %w", err)
	}
	return nil
}

// UpdateIngestionJobProgress bumps processed_lines for the most recent
// active ingestion job matching (workspaceID, sourceID) and marks it
// completed once it has processed at least total_lines, mirroring
// ClusteringWorker._update_ingestion_jobs (clustering.py:821-840). Runs in
// its own transaction — matches Python, where this call commits separately
// from the main _apply_batch_updates transaction.
func (d *DB) UpdateIngestionJobProgress(workspaceID, sourceID string, count int) error {
	tx, err := d.Conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op once committed

	if _, err := tx.Exec(`
		UPDATE ingestion_jobs
		SET processed_lines = processed_lines + ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = (
		    SELECT id FROM ingestion_jobs
		    WHERE workspace_id = ? AND source_id = ? AND status IN ('pending', 'processing')
		    ORDER BY created_at DESC LIMIT 1
		)
	`, count, workspaceID, sourceID); err != nil {
		return fmt.Errorf("clustering: bumping ingestion job progress: %w", err)
	}

	if _, err := tx.Exec(`
		UPDATE ingestion_jobs SET status = 'completed'
		WHERE workspace_id = ? AND source_id = ? AND status = 'processing' AND processed_lines >= total_lines
	`, workspaceID, sourceID); err != nil {
		return fmt.Errorf("clustering: completing ingestion job: %w", err)
	}

	return tx.Commit()
}
