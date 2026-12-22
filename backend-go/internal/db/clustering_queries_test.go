package db

import (
	"database/sql"
	"fmt"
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

func TestApplyClusteringBatch_NullFields(t *testing.T) {
	d, err := Open(MemoryDB)
	if err != nil {
		t.Fatalf("Open(MemoryDB): %v", err)
	}
	defer d.Close()

	if _, err := d.Conn.Exec(`
		INSERT INTO logs (id, workspace_id, source_id, raw_text, timestamp, level, processed) VALUES
		(1, 'ws1', 'src1', 'preserve ts, null lvl+cid', '2026-01-02 08:10:00', 'WARN', FALSE),
		(2, 'ws1', 'src1', 'both ts null, valid cid', NULL, 'INFO', FALSE),
		(3, 'ws1', 'src1', 'all null fields', NULL, 'DEBUG', FALSE),
		(4, 'ws1', 'src1', 'valid ts and cid, null lvl', '2026-01-02 09:20:00', 'INFO', FALSE)
	`); err != nil {
		t.Fatalf("inserting logs: %v", err)
	}

	updates := []LogUpdate{
		{
			Timestamp:  sql.NullString{Valid: false}, // COALESCE preserves 2026-01-02 08:10:00
			Level:      sql.NullString{Valid: false},
			FacetsJSON: `{"a":1}`,
			ClusterID:  sql.NullString{Valid: false},
			LogID:      1,
		},
		{
			Timestamp:  sql.NullString{Valid: false}, // stays NULL; excluded from hourly_cluster_counts
			Level:      sql.NullString{String: "INFO", Valid: true},
			FacetsJSON: `{"a":2}`,
			ClusterID:  sql.NullString{String: "c_null_ts", Valid: true},
			LogID:      2,
		},
		{
			Timestamp:  sql.NullString{Valid: false},
			Level:      sql.NullString{Valid: false},
			FacetsJSON: `{}`,
			ClusterID:  sql.NullString{Valid: false},
			LogID:      3,
		},
		{
			Timestamp:  sql.NullString{Valid: false}, // COALESCE preserves 2026-01-02 09:20:00
			Level:      sql.NullString{Valid: false},
			FacetsJSON: `{"a":4}`,
			ClusterID:  sql.NullString{String: "c_ok", Valid: true},
			LogID:      4,
		},
	}

	if err := d.ApplyClusteringBatch(updates, nil); err != nil {
		t.Fatalf("ApplyClusteringBatch: %v", err)
	}

	// Row 1: timestamp preserved, level NULL, cluster_id NULL, processed TRUE.
	var ts1, lvl1, cid1 sql.NullString
	var proc1 bool
	if err := d.Conn.QueryRow(`SELECT timestamp, level, cluster_id, processed FROM logs WHERE id = 1`).Scan(&ts1, &lvl1, &cid1, &proc1); err != nil {
		t.Fatalf("querying log 1: %v", err)
	}
	if !ts1.Valid || ts1.String != "2026-01-02 08:10:00" || lvl1.Valid || cid1.Valid || !proc1 {
		t.Fatalf("unexpected log 1 state: ts=%+v lvl=%+v cid=%+v proc=%v", ts1, lvl1, cid1, proc1)
	}

	// Row 2: timestamp NULL, level INFO, cluster_id c_null_ts, processed TRUE.
	var ts2, lvl2, cid2 sql.NullString
	var proc2 bool
	if err := d.Conn.QueryRow(`SELECT timestamp, level, cluster_id, processed FROM logs WHERE id = 2`).Scan(&ts2, &lvl2, &cid2, &proc2); err != nil {
		t.Fatalf("querying log 2: %v", err)
	}
	if ts2.Valid || !lvl2.Valid || lvl2.String != "INFO" || !cid2.Valid || cid2.String != "c_null_ts" || !proc2 {
		t.Fatalf("unexpected log 2 state: ts=%+v lvl=%+v cid=%+v proc=%v", ts2, lvl2, cid2, proc2)
	}

	// Row 3: all nullable fields NULL, processed TRUE.
	var ts3, lvl3, cid3 sql.NullString
	var proc3 bool
	if err := d.Conn.QueryRow(`SELECT timestamp, level, cluster_id, processed FROM logs WHERE id = 3`).Scan(&ts3, &lvl3, &cid3, &proc3); err != nil {
		t.Fatalf("querying log 3: %v", err)
	}
	if ts3.Valid || lvl3.Valid || cid3.Valid || !proc3 {
		t.Fatalf("unexpected log 3 state: ts=%+v lvl=%+v cid=%+v proc=%v", ts3, lvl3, cid3, proc3)
	}

	// hourly_cluster_counts should only contain row 4 (the only row with non-NULL cid and non-NULL effective timestamp).
	var totalBuckets int
	if err := d.Conn.QueryRow(`SELECT COUNT(*) FROM hourly_cluster_counts`).Scan(&totalBuckets); err != nil {
		t.Fatalf("counting hourly_cluster_counts: %v", err)
	}
	if totalBuckets != 1 {
		t.Fatalf("expected 1 hourly_cluster_counts row, got %d", totalBuckets)
	}
	var cnt4 int
	if err := d.Conn.QueryRow(`SELECT count FROM hourly_cluster_counts WHERE workspace_id = 'ws1' AND cluster_id = 'c_ok' AND hour_bucket = '2026-01-02 09'`).Scan(&cnt4); err != nil {
		t.Fatalf("querying hourly_cluster_counts for c_ok: %v", err)
	}
	if cnt4 != 1 {
		t.Fatalf("expected count=1 for c_ok, got %d", cnt4)
	}
}

func TestApplyClusteringBatch_DuplicateClusterIncrements(t *testing.T) {
	d, err := Open(MemoryDB)
	if err != nil {
		t.Fatalf("Open(MemoryDB): %v", err)
	}
	defer d.Close()

	// Pre-seed one existing cluster to verify ON CONFLICT accumulation + template refresh.
	if _, err := d.Conn.Exec(`INSERT INTO clusters (workspace_id, cluster_id, template, count) VALUES ('ws1', 'c1', 'initial tpl', 10)`); err != nil {
		t.Fatalf("seeding clusters: %v", err)
	}

	increments := []ClusterIncrement{
		{WorkspaceID: "ws1", ClusterID: "c1", Template: "intermediate tpl", Count: 3},
		{WorkspaceID: "ws1", ClusterID: "c2", Template: "c2 first", Count: 2},
		{WorkspaceID: "ws1", ClusterID: "c1", Template: "final c1 tpl", Count: 5},
		{WorkspaceID: "ws2", ClusterID: "c1", Template: "ws2 c1 tpl", Count: 7},
		{WorkspaceID: "ws1", ClusterID: "c2", Template: "c2 final", Count: 4},
	}

	if err := d.ApplyClusteringBatch(nil, increments); err != nil {
		t.Fatalf("ApplyClusteringBatch: %v", err)
	}

	checkCluster := func(ws, cid, wantTpl string, wantCnt int) {
		t.Helper()
		var gotTpl string
		var gotCnt int
		if err := d.Conn.QueryRow(`SELECT template, count FROM clusters WHERE workspace_id = ? AND cluster_id = ?`, ws, cid).Scan(&gotTpl, &gotCnt); err != nil {
			t.Fatalf("querying cluster %s/%s: %v", ws, cid, err)
		}
		if gotTpl != wantTpl || gotCnt != wantCnt {
			t.Fatalf("cluster %s/%s = (%q, %d), want (%q, %d)", ws, cid, gotTpl, gotCnt, wantTpl, wantCnt)
		}
	}

	checkCluster("ws1", "c1", "final c1 tpl", 18) // 10 + 3 + 5
	checkCluster("ws1", "c2", "c2 final", 6)      // 2 + 4
	checkCluster("ws2", "c1", "ws2 c1 tpl", 7)
}

func TestApplyClusteringBatch_EmptySlices(t *testing.T) {
	d, err := Open(MemoryDB)
	if err != nil {
		t.Fatalf("Open(MemoryDB): %v", err)
	}
	defer d.Close()

	if err := d.ApplyClusteringBatch(nil, nil); err != nil {
		t.Fatalf("ApplyClusteringBatch(nil, nil): %v", err)
	}
	if err := d.ApplyClusteringBatch([]LogUpdate{}, []ClusterIncrement{}); err != nil {
		t.Fatalf("ApplyClusteringBatch(empty, empty): %v", err)
	}
}

func TestApplyClusteringBatch_RollbackOnFailure(t *testing.T) {
	t.Run("invalid facets JSON rolls back log updates and skips clusters", func(t *testing.T) {
		d, err := Open(MemoryDB)
		if err != nil {
			t.Fatalf("Open(MemoryDB): %v", err)
		}
		defer d.Close()

		if _, err := d.Conn.Exec(`
			INSERT INTO logs (id, workspace_id, source_id, raw_text, timestamp, processed) VALUES
			(1, 'ws1', 'src1', 'line 1', '2026-01-03 10:00:00', FALSE),
			(2, 'ws1', 'src1', 'line 2', '2026-01-03 10:05:00', FALSE)
		`); err != nil {
			t.Fatalf("inserting logs: %v", err)
		}

		badUpdates := []LogUpdate{
			{
				Timestamp:  sql.NullString{String: "2026-01-03 10:00:00", Valid: true},
				Level:      sql.NullString{String: "INFO", Valid: true},
				FacetsJSON: `{"ok":true}`,
				ClusterID:  sql.NullString{String: "c1", Valid: true},
				LogID:      1,
			},
			{
				Timestamp:  sql.NullString{String: "2026-01-03 10:05:00", Valid: true},
				Level:      sql.NullString{String: "ERROR", Valid: true},
				FacetsJSON: `{not-valid-json`,
				ClusterID:  sql.NullString{String: "c1", Valid: true},
				LogID:      2,
			},
		}
		increments := []ClusterIncrement{
			{WorkspaceID: "ws1", ClusterID: "c1", Template: "line <*>", Count: 2},
		}

		if err := d.ApplyClusteringBatch(badUpdates, increments); err == nil {
			t.Fatal("expected error for invalid facets JSON, got nil")
		}

		var processedCnt, hourlyCnt, clusterCnt int
		if err := d.Conn.QueryRow(`SELECT COUNT(*) FROM logs WHERE processed = TRUE`).Scan(&processedCnt); err != nil {
			t.Fatalf("checking logs: %v", err)
		}
		if err := d.Conn.QueryRow(`SELECT COUNT(*) FROM hourly_cluster_counts`).Scan(&hourlyCnt); err != nil {
			t.Fatalf("checking hourly_cluster_counts: %v", err)
		}
		if err := d.Conn.QueryRow(`SELECT COUNT(*) FROM clusters`).Scan(&clusterCnt); err != nil {
			t.Fatalf("checking clusters: %v", err)
		}
		if processedCnt != 0 || hourlyCnt != 0 || clusterCnt != 0 {
			t.Fatalf("expected full rollback (0,0,0), got processed=%d hourly=%d clusters=%d", processedCnt, hourlyCnt, clusterCnt)
		}

		// Subsequent valid batch must succeed cleanly on the same DB.
		badUpdates[1].FacetsJSON = `{"fixed":true}`
		if err := d.ApplyClusteringBatch(badUpdates, increments); err != nil {
			t.Fatalf("subsequent valid ApplyClusteringBatch failed: %v", err)
		}
		if err := d.Conn.QueryRow(`SELECT COUNT(*) FROM logs WHERE processed = TRUE`).Scan(&processedCnt); err != nil {
			t.Fatalf("checking logs after retry: %v", err)
		}
		if processedCnt != 2 {
			t.Fatalf("expected 2 processed logs after retry, got %d", processedCnt)
		}
	})

	t.Run("cluster upsert failure rolls back prior log updates and hourly counts", func(t *testing.T) {
		d, err := Open(MemoryDB)
		if err != nil {
			t.Fatalf("Open(MemoryDB): %v", err)
		}
		defer d.Close()

		if _, err := d.Conn.Exec(`
			INSERT INTO logs (id, workspace_id, source_id, raw_text, timestamp, processed) VALUES
			(1, 'ws1', 'src1', 'line 1', '2026-01-03 12:00:00', FALSE)
		`); err != nil {
			t.Fatalf("inserting log: %v", err)
		}

		// Drop clusters table so applyLogUpdatesTx succeeds and upsertClustersTx fails.
		if _, err := d.Conn.Exec(`DROP TABLE clusters`); err != nil {
			t.Fatalf("dropping clusters table: %v", err)
		}

		updates := []LogUpdate{
			{
				Timestamp:  sql.NullString{String: "2026-01-03 12:00:00", Valid: true},
				Level:      sql.NullString{String: "INFO", Valid: true},
				FacetsJSON: `{"k":"v"}`,
				ClusterID:  sql.NullString{String: "c1", Valid: true},
				LogID:      1,
			},
		}
		increments := []ClusterIncrement{
			{WorkspaceID: "ws1", ClusterID: "c1", Template: "line <*>", Count: 1},
		}

		if err := d.ApplyClusteringBatch(updates, increments); err == nil {
			t.Fatal("expected error when clusters table is missing, got nil")
		}

		var proc bool
		var cid sql.NullString
		if err := d.Conn.QueryRow(`SELECT processed, cluster_id FROM logs WHERE id = 1`).Scan(&proc, &cid); err != nil {
			t.Fatalf("checking log 1 after rollback: %v", err)
		}
		if proc || cid.Valid {
			t.Fatalf("expected log 1 to be rolled back (processed=false, cid=NULL), got processed=%v cid=%+v", proc, cid)
		}

		var hourlyCnt int
		if err := d.Conn.QueryRow(`SELECT COUNT(*) FROM hourly_cluster_counts`).Scan(&hourlyCnt); err != nil {
			t.Fatalf("checking hourly_cluster_counts after rollback: %v", err)
		}
		if hourlyCnt != 0 {
			t.Fatalf("expected hourly_cluster_counts to be rolled back (0 rows), got %d", hourlyCnt)
		}
	})
}

func BenchmarkApplyClusteringBatch(b *testing.B) {
	const numClusters = 200
	sizes := []int{500, 5000, 20000}

	for _, batchSize := range sizes {
		b.Run(fmt.Sprintf("rows=%d_clusters=%d", batchSize, numClusters), func(b *testing.B) {
			d, err := Open(MemoryDB)
			if err != nil {
				b.Fatalf("Open(MemoryDB): %v", err)
			}
			defer d.Close()

			seedRows := make([]LogInsertRow, batchSize)
			updates := make([]LogUpdate, batchSize)
			clusterCounts := make([]int, numClusters)

			for i := 0; i < batchSize; i++ {
				hour := i % 24
				ts := fmt.Sprintf("2026-01-01 %02d:%02d:00", hour, i%60)
				cidIdx := i % numClusters
				cid := fmt.Sprintf("c%d", cidIdx)
				clusterCounts[cidIdx]++

				seedRows[i] = LogInsertRow{
					WorkspaceID:     "ws1",
					SourceID:        "src1",
					LineID:          int64(i + 1),
					RawText:         fmt.Sprintf("benchmark log line %d", i),
					Timestamp:       ts,
					IngestTimestamp: ts,
					Level:           "INFO",
				}
				updates[i] = LogUpdate{
					Timestamp:  sql.NullString{String: ts, Valid: true},
					Level:      sql.NullString{String: "INFO", Valid: true},
					FacetsJSON: `{"service":"api","code":"200"}`,
					ClusterID:  sql.NullString{String: cid, Valid: true},
					LogID:      int64(i + 1),
				}
			}

			increments := make([]ClusterIncrement, numClusters)
			for i := 0; i < numClusters; i++ {
				increments[i] = ClusterIncrement{
					WorkspaceID: "ws1",
					ClusterID:   fmt.Sprintf("c%d", i),
					Template:    fmt.Sprintf("benchmark log line <*> #%d", i),
					Count:       clusterCounts[i],
				}
			}

			if err := d.InsertLogBatchAppender(seedRows); err != nil {
				b.Fatalf("seeding %d logs: %v", batchSize, err)
			}

			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := d.ApplyClusteringBatch(updates, increments); err != nil {
					b.Fatalf("ApplyClusteringBatch: %v", err)
				}
				b.StopTimer()
				if _, err := d.Conn.Exec(`UPDATE logs SET processed = FALSE, cluster_id = NULL`); err != nil {
					b.Fatalf("resetting logs: %v", err)
				}
				if _, err := d.Conn.Exec(`DELETE FROM hourly_cluster_counts`); err != nil {
					b.Fatalf("resetting hourly_cluster_counts: %v", err)
				}
				if _, err := d.Conn.Exec(`DELETE FROM clusters`); err != nil {
					b.Fatalf("resetting clusters: %v", err)
				}
				b.StartTimer()
			}
		})
	}
}
