package db

import (
	"database/sql"
	"path/filepath"
	"sort"
	"testing"
)

func listIndexes(t *testing.T, conn *sql.DB, table string) []string {
	t.Helper()
	var (
		rows *sql.Rows
		err  error
	)
	if table == "" {
		rows, err = conn.Query(`SELECT index_name FROM duckdb_indexes() ORDER BY index_name`)
	} else {
		rows, err = conn.Query(`SELECT index_name FROM duckdb_indexes() WHERE table_name = ? ORDER BY index_name`, table)
	}
	if err != nil {
		t.Fatalf("querying duckdb_indexes(): %v", err)
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scanning index_name: %v", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterating duckdb_indexes(): %v", err)
	}
	sort.Strings(names)
	return names
}

// TestOpen_NoLogsSecondaryIndexes_PreservesPKAndOtherIndexes verifies that
// opening a fresh DB results in zero secondary ART indexes on `logs` while
// preserving `logs.id` PRIMARY KEY and the secondary indexes on other tables.
func TestOpen_NoLogsSecondaryIndexes_PreservesPKAndOtherIndexes(t *testing.T) {
	d, err := Open(MemoryDB)
	if err != nil {
		t.Fatalf("Open(MemoryDB): %v", err)
	}
	defer d.Close()

	if got := listIndexes(t, d.Conn, "logs"); len(got) != 0 {
		t.Fatalf("expected zero secondary indexes on logs, got %v", got)
	}

	// Verify PRIMARY KEY (id) is still enforced on logs.
	var pkCol string
	if err := d.Conn.QueryRow(`SELECT name FROM pragma_table_info('logs') WHERE pk > 0`).Scan(&pkCol); err != nil {
		t.Fatalf("checking logs primary key: %v", err)
	}
	if pkCol != "id" {
		t.Fatalf("expected logs primary key column 'id', got %q", pkCol)
	}

	if _, err := d.Conn.Exec(`INSERT INTO logs (id, workspace_id, raw_text) VALUES (42, 'ws1', 'first')`); err != nil {
		t.Fatalf("initial insert into logs failed: %v", err)
	}
	if _, err := d.Conn.Exec(`INSERT INTO logs (id, workspace_id, raw_text) VALUES (42, 'ws1', 'dup')`); err == nil {
		t.Fatal("expected duplicate primary key insert on logs(id) to fail, but it succeeded")
	}

	// Verify non-logs secondary indexes remain intact.
	wantOther := []string{
		"idx_ai_messages_session_id",
		"idx_folders_workspace_id",
		"idx_log_sources_workspace_id",
	}
	gotAll := listIndexes(t, d.Conn, "")
	if len(gotAll) != len(wantOther) {
		t.Fatalf("expected indexes %v, got %v", wantOther, gotAll)
	}
	for i := range wantOther {
		if gotAll[i] != wantOther[i] {
			t.Fatalf("index[%d] = %q, want %q (all=%v)", i, gotAll[i], wantOther[i], gotAll)
		}
	}
}

// TestOpen_UpgradedDB_DropsLegacyLogsSecondaryIndexes verifies that opening an
// existing database containing the five legacy secondary ART indexes on `logs`
// drops them idempotently while retaining non-logs indexes and existing rows.
func TestOpen_UpgradedDB_DropsLegacyLogsSecondaryIndexes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy_upgrade.duckdb")

	d1, err := Open(path)
	if err != nil {
		t.Fatalf("initial Open: %v", err)
	}
	legacyStmts := []string{
		`CREATE INDEX idx_logs_workspace_id ON logs (workspace_id);`,
		`CREATE INDEX idx_logs_source_id ON logs (source_id);`,
		`CREATE INDEX idx_logs_timestamp ON logs (timestamp);`,
		`CREATE INDEX idx_logs_cluster_id ON logs (cluster_id);`,
		`CREATE INDEX idx_logs_processed ON logs (processed);`,
	}
	for _, stmt := range legacyStmts {
		if _, err := d1.Conn.Exec(stmt); err != nil {
			t.Fatalf("seeding legacy index (%s): %v", stmt, err)
		}
	}
	if _, err := d1.Conn.Exec(
		`INSERT INTO logs (id, workspace_id, source_id, raw_text, timestamp, processed) VALUES (1, 'ws1', 'src1', 'hello', '2026-01-01 10:00:00', FALSE)`,
	); err != nil {
		t.Fatalf("seeding log row: %v", err)
	}
	if got := listIndexes(t, d1.Conn, "logs"); len(got) != 5 {
		t.Fatalf("expected 5 seeded legacy indexes before upgrade, got %v", got)
	}
	if err := d1.Close(); err != nil {
		t.Fatalf("closing d1: %v", err)
	}

	// Reopen via Open() — startup migration must drop all 5 secondary indexes on logs.
	d2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen Open(): %v", err)
	}
	defer d2.Close()

	if got := listIndexes(t, d2.Conn, "logs"); len(got) != 0 {
		t.Fatalf("expected zero secondary indexes on logs after upgrade, got %v", got)
	}

	// Verify non-logs indexes survived.
	for _, tc := range []struct{ table, idx string }{
		{"ai_messages", "idx_ai_messages_session_id"},
		{"folders", "idx_folders_workspace_id"},
		{"log_sources", "idx_log_sources_workspace_id"},
	} {
		got := listIndexes(t, d2.Conn, tc.table)
		if len(got) != 1 || got[0] != tc.idx {
			t.Fatalf("expected index %q on %s, got %v", tc.idx, tc.table, got)
		}
	}

	// ApplyClusteringBatch must succeed on the upgraded database without PK constraint errors.
	if err := d2.ApplyClusteringBatch(
		[]LogUpdate{{
			Timestamp:  sql.NullString{Valid: false}, // preserve existing timestamp via COALESCE
			Level:      sql.NullString{String: "INFO", Valid: true},
			FacetsJSON: `{"k":"v"}`,
			ClusterID:  sql.NullString{String: "c1", Valid: true},
			LogID:      1,
		}},
		[]ClusterIncrement{{
			WorkspaceID: "ws1",
			ClusterID:   "c1",
			Template:    "hello",
			Count:       1,
		}},
	); err != nil {
		t.Fatalf("ApplyClusteringBatch on upgraded DB failed: %v", err)
	}
}

// TestApplyClusteringBatch_NoSecondaryIndexesAndAtomicSemantics is a regression
// test that queries duckdb_indexes() before and after ApplyClusteringBatch to
// ensure no secondary index is created or rebuilt on `logs`, while verifying
// exact transaction semantics (COALESCE timestamp preservation, processed=TRUE,
// hourly_cluster_counts upserts, and clusters upserts).
func TestApplyClusteringBatch_NoSecondaryIndexesAndAtomicSemantics(t *testing.T) {
	d, err := Open(MemoryDB)
	if err != nil {
		t.Fatalf("Open(MemoryDB): %v", err)
	}
	defer d.Close()

	if _, err := d.Conn.Exec(`
		INSERT INTO logs (id, workspace_id, source_id, raw_text, timestamp, processed) VALUES
		(1, 'ws1', 'src1', 'line 1', '2026-01-01 10:15:00', FALSE),
		(2, 'ws1', 'src1', 'line 2', '2026-01-01 10:30:00', FALSE)
	`); err != nil {
		t.Fatalf("inserting logs: %v", err)
	}

	if before := listIndexes(t, d.Conn, "logs"); len(before) != 0 {
		t.Fatalf("expected zero secondary indexes on logs before ApplyClusteringBatch, got %v", before)
	}

	updates := []LogUpdate{
		{
			Timestamp:  sql.NullString{Valid: false}, // COALESCE should preserve 2026-01-01 10:15:00
			Level:      sql.NullString{String: "ERROR", Valid: true},
			FacetsJSON: `{"code":"500"}`,
			ClusterID:  sql.NullString{String: "c1", Valid: true},
			LogID:      1,
		},
		{
			Timestamp:  sql.NullString{String: "2026-01-01T11:45:00", Valid: true},
			Level:      sql.NullString{String: "INFO", Valid: true},
			FacetsJSON: `{"code":"200"}`,
			ClusterID:  sql.NullString{String: "c1", Valid: true},
			LogID:      2,
		},
	}
	increments := []ClusterIncrement{
		{WorkspaceID: "ws1", ClusterID: "c1", Template: "line <*>", Count: 2},
	}

	if err := d.ApplyClusteringBatch(updates, increments); err != nil {
		t.Fatalf("ApplyClusteringBatch: %v", err)
	}

	if after := listIndexes(t, d.Conn, "logs"); len(after) != 0 {
		t.Fatalf("expected zero secondary indexes on logs after ApplyClusteringBatch, got %v", after)
	}

	// Verify logs row 1 preserved timestamp via COALESCE and was marked processed.
	var ts1, lvl1, cid1 string
	var proc1 bool
	if err := d.Conn.QueryRow(`SELECT timestamp, level, cluster_id, processed FROM logs WHERE id = 1`).Scan(&ts1, &lvl1, &cid1, &proc1); err != nil {
		t.Fatalf("querying log 1: %v", err)
	}
	if ts1 != "2026-01-01 10:15:00" || lvl1 != "ERROR" || cid1 != "c1" || !proc1 {
		t.Fatalf("unexpected log 1 state: ts=%q lvl=%q cid=%q proc=%v", ts1, lvl1, cid1, proc1)
	}

	// Verify logs row 2 updated timestamp and was marked processed.
	var ts2 string
	var proc2 bool
	if err := d.Conn.QueryRow(`SELECT timestamp, processed FROM logs WHERE id = 2`).Scan(&ts2, &proc2); err != nil {
		t.Fatalf("querying log 2: %v", err)
	}
	if ts2 != "2026-01-01T11:45:00" || !proc2 {
		t.Fatalf("unexpected log 2 state: ts=%q proc=%v", ts2, proc2)
	}

	// Verify hourly_cluster_counts upserts for both hour buckets.
	var hr10, hr11 int
	if err := d.Conn.QueryRow(`SELECT count FROM hourly_cluster_counts WHERE workspace_id = 'ws1' AND cluster_id = 'c1' AND hour_bucket = '2026-01-01 10'`).Scan(&hr10); err != nil {
		t.Fatalf("querying hourly_cluster_counts hour 10: %v", err)
	}
	if err := d.Conn.QueryRow(`SELECT count FROM hourly_cluster_counts WHERE workspace_id = 'ws1' AND cluster_id = 'c1' AND hour_bucket = '2026-01-01 11'`).Scan(&hr11); err != nil {
		t.Fatalf("querying hourly_cluster_counts hour 11: %v", err)
	}
	if hr10 != 1 || hr11 != 1 {
		t.Fatalf("unexpected hourly counts: hr10=%d hr11=%d, want 1, 1", hr10, hr11)
	}

	// Verify clusters upsert.
	var tpl string
	var cnt int
	if err := d.Conn.QueryRow(`SELECT template, count FROM clusters WHERE workspace_id = 'ws1' AND cluster_id = 'c1'`).Scan(&tpl, &cnt); err != nil {
		t.Fatalf("querying clusters: %v", err)
	}
	if tpl != "line <*>" || cnt != 2 {
		t.Fatalf("unexpected cluster state: template=%q count=%d", tpl, cnt)
	}
}
