package app

import (
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"loglensai/backend-go/internal/db"
	"loglensai/backend-go/internal/models"
)

func TestGetDashboardStats_FiltersNullTimestampsBucketingAndTriage(t *testing.T) {
	a := newAIExtraTestApp(t)
	if a.Cluster != nil {
		a.Cluster.Stop()
	}

	// Seed log sources.
	for _, src := range []struct{ id, ws, name string }{
		{"src-a", "ws1", "Auth Service"},
		{"src-b", "ws1", "Billing API"},
		{"src-c", "ws2", "Other Workspace Source"},
	} {
		if _, err := a.DB.Conn.Exec(
			`INSERT INTO log_sources (id, workspace_id, name, type, path) VALUES (?, ?, ?, 'file', '/tmp/x.log')`,
			src.id, src.ws, src.name,
		); err != nil {
			t.Fatalf("seed source %s: %v", src.id, err)
		}
	}

	// Seed clusters and partial cluster_triage (only c-err1 and c-info have triage; c-err2 does not).
	for _, c := range []struct{ ws, id, tmpl string }{
		{"ws1", "c-info", "Request handled <*>"},
		{"ws1", "c-err1", "DB timeout after <*>ms"},
		{"ws1", "c-err2", "Panic in worker <*>"},
	} {
		if _, err := a.DB.Conn.Exec(
			`INSERT INTO clusters (workspace_id, cluster_id, template, count) VALUES (?, ?, ?, 1)`,
			c.ws, c.id, c.tmpl,
		); err != nil {
			t.Fatalf("seed cluster %s: %v", c.id, err)
		}
	}
	if err := a.DB.UpsertClusterTriage(db.ClusterTriage{
		WorkspaceID: "ws1",
		ClusterID:   "c-err1",
		Template:    "DB timeout after <*>ms",
		Category:    "database",
		Severity:    4.5,
		IsOutage:    true,
		Confidence:  0.92,
	}); err != nil {
		t.Fatalf("seed triage c-err1: %v", err)
	}
	if err := a.DB.UpsertClusterTriage(db.ClusterTriage{
		WorkspaceID: "ws1",
		ClusterID:   "c-info",
		Template:    "Request handled <*>",
		Category:    "application",
		Severity:    1.0,
		IsOutage:    false,
		Confidence:  0.85,
	}); err != nil {
		t.Fatalf("seed triage c-info: %v", err)
	}

	// Seed logs across 2 workspaces.
	// Span in ws1 is 2 hours (10:00 -> 12:00 = 7200s => determineBucketInterval = "5 minutes", format "%Y-%m-%d %H:%M").
	// Note 10:07:23 tests the exact bucketing difference:
	//   - time_series uses time_bucket('5 minutes', ...) -> "2024-01-01 10:05"
	//   - source_heatmap uses strftime('%Y-%m-%d %H:%M', ...) -> "2024-01-01 10:07"
	logs := []struct {
		ws, src, cid, level string
		ts                  any // string or nil
	}{
		{"ws1", "src-a", "c-info", "INFO", "2024-01-01 10:00:00"},
		{"ws1", "src-a", "c-info", "INFO", "2024-01-01 10:07:23"},
		{"ws1", "src-a", "c-err1", "ERROR", "2024-01-01 10:07:45"},
		{"ws1", "src-a", "c-err1", "FATAL", "2024-01-01 12:00:00"},
		{"ws1", "src-b", "c-err2", "CRITICAL", "2024-01-01 11:00:00"},
		{"ws1", "src-a", "c-info", "WARN", nil}, // NULL timestamp: excluded from time_series, included in source_heatmap with ""
		{"ws2", "src-c", "c-other", "ERROR", "2024-01-01 10:30:00"},
	}
	for i, l := range logs {
		if _, err := a.DB.Conn.Exec(
			`INSERT INTO logs (workspace_id, source_id, cluster_id, timestamp, level, processed) VALUES (?, ?, ?, ?, ?, TRUE)`,
			l.ws, l.src, l.cid, l.ts, l.level,
		); err != nil {
			t.Fatalf("seed log %d: %v", i, err)
		}
	}

	// 1. Workspace-filtered query (ws1)
	res, rpcErr := a.GetDashboardStats(models.GetDashboardStatsRequest{
		WorkspaceID: strPtr("ws1"),
	})
	m := mustMap(t, res, rpcErr)

	if got := m["total_logs"].(int64); got != 6 {
		t.Errorf("total_logs = %d, want 6", got)
	}
	if got := m["total_clusters"].(int64); got != 3 {
		t.Errorf("total_clusters = %d, want 3", got)
	}
	// workspace_count counts across all workspaces when ActiveWorkspaceIDs is empty.
	if got := m["workspace_count"].(int64); got != 2 {
		t.Errorf("workspace_count = %d, want 2", got)
	}
	if got := m["bucket_interval"].(string); got != "5 minutes" {
		t.Errorf("bucket_interval = %q, want %q", got, "5 minutes")
	}

	lc := m["level_counts"].(map[string]int64)
	if lc["INFO"] != 2 || lc["ERROR"] != 1 || lc["FATAL"] != 1 || lc["CRITICAL"] != 1 || lc["WARN"] != 1 {
		t.Errorf("unexpected level_counts: %+v", lc)
	}

	// Verify top_clusters and batched cluster_triage hydration.
	topClusters := m["top_clusters"].([]map[string]any)
	if len(topClusters) != 3 {
		t.Fatalf("len(top_clusters) = %d, want 3", len(topClusters))
	}
	byID := map[string]map[string]any{}
	for _, c := range topClusters {
		byID[c["cluster_id"].(string)] = c
	}
	if byID["c-err1"]["category"] != "database" || byID["c-err1"]["is_outage"] != true || byID["c-err1"]["severity"] != 4.5 {
		t.Errorf("c-err1 triage mismatch: %+v", byID["c-err1"])
	}
	if byID["c-info"]["category"] != "application" || byID["c-info"]["is_outage"] != false {
		t.Errorf("c-info triage mismatch: %+v", byID["c-info"])
	}
	if _, hasCat := byID["c-err2"]["category"]; hasCat {
		t.Errorf("c-err2 should omit triage fields when no cluster_triage row exists: %+v", byID["c-err2"])
	}

	// Verify top_error_clusters includes ERROR + FATAL + CRITICAL with triage hydrated.
	topErr := m["top_error_clusters"].([]map[string]any)
	if len(topErr) != 2 {
		t.Fatalf("len(top_error_clusters) = %d, want 2 (%+v)", len(topErr), topErr)
	}
	if topErr[0]["cluster_id"] != "c-err1" || topErr[0]["count"].(int64) != 2 || topErr[0]["category"] != "database" {
		t.Errorf("top_error_clusters[0] = %+v", topErr[0])
	}
	if topErr[1]["cluster_id"] != "c-err2" || topErr[1]["count"].(int64) != 1 {
		t.Errorf("top_error_clusters[1] = %+v", topErr[1])
	}
	if _, hasCat := topErr[1]["category"]; hasCat {
		t.Errorf("top_error_clusters[1] should omit triage fields: %+v", topErr[1])
	}

	// Verify time_series bucketing (10:07:23 + 10:07:45 -> 10:05) and NULL timestamp exclusion.
	ts := m["time_series"].([]map[string]any)
	var found1005 bool
	var totalWarnInTS int64
	for _, slot := range ts {
		if w, ok := slot["WARN"].(int64); ok {
			totalWarnInTS += w
		}
		if slot["timestamp"] == "2024-01-01 10:05" {
			found1005 = true
			if slot["INFO"].(int64) != 1 || slot["ERROR"].(int64) != 1 {
				t.Errorf("slot 10:05 = %+v, want INFO=1 ERROR=1", slot)
			}
		}
	}
	if !found1005 {
		t.Errorf("expected time_series slot '2024-01-01 10:05' from time_bucket('5 minutes', ...)")
	}
	if totalWarnInTS != 0 {
		t.Errorf("NULL-timestamp WARN log should be excluded from time_series, got WARN=%d", totalWarnInTS)
	}

	// Verify source_heatmap bucketing (10:07:23 + 10:07:45 -> 10:07), log_sources join, and NULL timestamp inclusion.
	hm := m["source_heatmap"].([]map[string]any)
	var found1007, foundNullHM bool
	for _, item := range hm {
		if item["timestamp"] == "2024-01-01 10:07" && item["source_id"] == "src-a" {
			found1007 = true
			if item["source_name"] != "Auth Service" || item["count"].(int64) != 2 {
				t.Errorf("heatmap 10:07/src-a = %+v, want source_name='Auth Service' count=2", item)
			}
		}
		if item["timestamp"] == "" && item["source_id"] == "src-a" {
			foundNullHM = true
			if item["source_name"] != "Auth Service" || item["count"].(int64) != 1 {
				t.Errorf("heatmap null-ts/src-a = %+v, want count=1", item)
			}
		}
	}
	if !found1007 {
		t.Errorf("expected source_heatmap bucket '2024-01-01 10:07' from strftime, got %+v", hm)
	}
	if !foundNullHM {
		t.Errorf("expected source_heatmap to include NULL-timestamp row with timestamp='', got %+v", hm)
	}

	// 2. Source + Time-range + ActiveWorkspaceIDs filter.
	resFiltered, rpcErr := a.GetDashboardStats(models.GetDashboardStatsRequest{
		WorkspaceID:        strPtr("ws1"),
		SourceID:           strPtr("src-a"),
		StartTime:          strPtr("2024-01-01 10:05:00"),
		EndTime:            strPtr("2024-01-01 10:10:00"),
		ActiveWorkspaceIDs: []string{"ws1"},
	})
	mf := mustMap(t, resFiltered, rpcErr)
	if got := mf["total_logs"].(int64); got != 2 {
		t.Errorf("filtered total_logs = %d, want 2", got)
	}
	if got := mf["workspace_count"].(int64); got != 1 {
		t.Errorf("filtered workspace_count (active=[ws1]) = %d, want 1", got)
	}
}

func TestGetDashboardStats_FilteredSummaryEdgeCases(t *testing.T) {
	a := newAIExtraTestApp(t)
	if a.Cluster != nil {
		a.Cluster.Stop()
	}

	// ws-sources-only has a log_sources row but NO logs rows (must NOT be counted).
	// ws-logs-only has logs rows but NO log_sources rows (MUST be counted).
	// ws-nulls has logs with NULL level and NULL timestamp.
	if _, err := a.DB.Conn.Exec(
		`INSERT INTO log_sources (id, workspace_id, name, type, path) VALUES ('src-only', 'ws-sources-only', 'Sources Only', 'file', '/tmp/s.log')`,
	); err != nil {
		t.Fatalf("seed ws-sources-only source: %v", err)
	}
	if _, err := a.DB.Conn.Exec(
		`INSERT INTO log_sources (id, workspace_id, name, type, path) VALUES ('src-both', 'ws-both', 'Both', 'file', '/tmp/b.log')`,
	); err != nil {
		t.Fatalf("seed ws-both source: %v", err)
	}

	seedLogs := []struct {
		ws, src, cid string
		level, ts    any
	}{
		{"ws-both", "src-both", "c1", "INFO", "2024-01-01 10:00:00"},
		{"ws-logs-only", "src-unregistered", "c2", "ERROR", "2024-01-01 10:05:00"},
		{"ws-nulls", "src-nulls", "c3", nil, nil},
		{"ws-nulls", "src-nulls", "c3", "WARN", nil},
	}
	for i, l := range seedLogs {
		if _, err := a.DB.Conn.Exec(
			`INSERT INTO logs (workspace_id, source_id, cluster_id, level, timestamp, processed) VALUES (?, ?, ?, ?, ?, TRUE)`,
			l.ws, l.src, l.cid, l.level, l.ts,
		); err != nil {
			t.Fatalf("seed log %d: %v", i, err)
		}
	}

	t.Run("zero-match filter preserves global and active workspace_count", func(t *testing.T) {
		resGlobal, rpcErr := a.GetDashboardStats(models.GetDashboardStatsRequest{
			WorkspaceID: strPtr("ws-nonexistent"),
		})
		mg := mustMap(t, resGlobal, rpcErr)
		if got := mg["total_logs"].(int64); got != 0 {
			t.Errorf("total_logs = %d, want 0", got)
		}
		if got := mg["total_clusters"].(int64); got != 0 {
			t.Errorf("total_clusters = %d, want 0", got)
		}
		if lc := mg["level_counts"].(map[string]int64); len(lc) != 0 {
			t.Errorf("level_counts = %+v, want empty", lc)
		}
		tb := mg["time_bounds"].(map[string]any)
		if tb["min"] != "" || tb["max"] != "" {
			t.Errorf("time_bounds = %+v, want empty min/max", tb)
		}
		// Global logs exist in ws-both, ws-logs-only, ws-nulls (NOT ws-sources-only).
		if got := mg["workspace_count"].(int64); got != 3 {
			t.Errorf("global workspace_count = %d, want 3", got)
		}

		resActive, rpcErr := a.GetDashboardStats(models.GetDashboardStatsRequest{
			WorkspaceID:        strPtr("ws-both"),
			StartTime:          strPtr("2030-01-01 00:00:00"),
			EndTime:            strPtr("2030-01-02 00:00:00"),
			ActiveWorkspaceIDs: []string{"ws-sources-only", "ws-logs-only"},
		})
		ma := mustMap(t, resActive, rpcErr)
		if got := ma["total_logs"].(int64); got != 0 {
			t.Errorf("zero-match time range total_logs = %d, want 0", got)
		}
		// Only ws-logs-only has rows in logs; ws-sources-only does not.
		if got := ma["workspace_count"].(int64); got != 1 {
			t.Errorf("active workspace_count = %d, want 1", got)
		}
	})

	t.Run("duplicate ActiveWorkspaceIDs are deduplicated", func(t *testing.T) {
		res, rpcErr := a.GetDashboardStats(models.GetDashboardStatsRequest{
			WorkspaceID:        strPtr("ws-both"),
			ActiveWorkspaceIDs: []string{"ws-both", "ws-both", "ws-logs-only", "ws-logs-only", "ws-sources-only", "ws-sources-only"},
		})
		m := mustMap(t, res, rpcErr)
		if got := m["workspace_count"].(int64); got != 2 {
			t.Errorf("workspace_count with duplicate active IDs = %d, want 2", got)
		}
	})

	t.Run("over 64 unique ActiveWorkspaceIDs uses COUNT DISTINCT fallback", func(t *testing.T) {
		activeIDs := make([]string, 0, 72)
		activeIDs = append(activeIDs, "ws-both", "ws-both", "ws-logs-only", "ws-sources-only")
		for i := 0; i < 68; i++ {
			activeIDs = append(activeIDs, fmt.Sprintf("ws-extra-%d", i))
		}
		res, rpcErr := a.GetDashboardStats(models.GetDashboardStatsRequest{
			WorkspaceID:        strPtr("ws-both"),
			ActiveWorkspaceIDs: activeIDs,
		})
		m := mustMap(t, res, rpcErr)
		if got := m["workspace_count"].(int64); got != 2 {
			t.Errorf("workspace_count with >64 active IDs = %d, want 2", got)
		}
	})

	t.Run("NULL levels and NULL timestamps on filtered query", func(t *testing.T) {
		res, rpcErr := a.GetDashboardStats(models.GetDashboardStatsRequest{
			WorkspaceID:        strPtr("ws-nulls"),
			ActiveWorkspaceIDs: []string{"ws-nulls", "ws-logs-only"},
		})
		m := mustMap(t, res, rpcErr)
		if got := m["total_logs"].(int64); got != 2 {
			t.Errorf("total_logs = %d, want 2", got)
		}
		if got := m["total_clusters"].(int64); got != 1 {
			t.Errorf("total_clusters = %d, want 1", got)
		}
		if got := m["workspace_count"].(int64); got != 2 {
			t.Errorf("workspace_count = %d, want 2", got)
		}
		if got := m["bucket_interval"].(string); got != "1 hour" {
			t.Errorf("bucket_interval = %q, want %q", got, "1 hour")
		}
		tb := m["time_bounds"].(map[string]any)
		if tb["min"] != "" || tb["max"] != "" {
			t.Errorf("time_bounds = %+v, want empty min/max for all-NULL timestamps", tb)
		}
		lc := m["level_counts"].(map[string]int64)
		if lc["WARN"] != 1 || lc[""] != 1 {
			t.Errorf("level_counts = %+v, want WARN=1 and ''=1", lc)
		}
	})
}

func TestFetchDashboardSummary_ExplainPushesWhereIntoLogsScan(t *testing.T) {
	a := newAIExtraTestApp(t)
	if a.Cluster != nil {
		a.Cluster.Stop()
	}

	// Seed rows across workspaces so DuckDB plans a real table scan instead of EMPTY_RESULT.
	for i, l := range []struct{ ws, src, ts string }{
		{"ws-1", "src-1", "2024-01-01 01:00:00"},
		{"ws-2", "src-2", "2024-01-01 02:00:00"},
	} {
		if _, err := a.DB.Conn.Exec(
			`INSERT INTO logs (workspace_id, source_id, cluster_id, level, timestamp, processed) VALUES (?, ?, 'c1', 'INFO', ?, TRUE)`,
			l.ws, l.src, l.ts,
		); err != nil {
			t.Fatalf("seed log %d: %v", i, err)
		}
	}

	whereSQL, params, _ := a.prepareDashboardWhere(
		"ws-1",
		"src-1",
		"2024-01-01 00:00:00",
		"2024-01-01 04:00:00",
		[]string{"ws-1", "ws-2"},
	)
	query := buildDashboardSummaryQuery(true, whereSQL)

	rows, err := a.DB.Conn.Query("EXPLAIN "+query, params...)
	if err != nil {
		t.Fatalf("EXPLAIN filtered dashboard summary query: %v", err)
	}
	defer rows.Close()

	var planBuilder strings.Builder
	for rows.Next() {
		var key, val string
		if err := rows.Scan(&key, &val); err != nil {
			t.Fatalf("scan EXPLAIN row: %v", err)
		}
		planBuilder.WriteString(key)
		planBuilder.WriteString(":\n")
		planBuilder.WriteString(val)
		planBuilder.WriteString("\n")
	}
	plan := planBuilder.String()

	if !strings.Contains(plan, "SEQ_SCAN") || !strings.Contains(plan, "logs") {
		t.Fatalf("expected EXPLAIN plan to scan logs table, got:\n%s", plan)
	}
	if !strings.Contains(plan, "Filters:") {
		t.Errorf("expected EXPLAIN plan to push WHERE Filters into logs scan, got:\n%s", plan)
	}
	if !strings.Contains(plan, "workspace_id") || !strings.Contains(plan, "source_id") || !strings.Contains(plan, "timestamp") {
		t.Errorf("expected EXPLAIN plan to reference pushed workspace_id, source_id, and timestamp filters, got:\n%s", plan)
	}
}

func TestGetDashboardStats_DoesNotBlockOnAnomalyDetection(t *testing.T) {
	a := newAIExtraTestApp(t)
	if a.Cluster != nil {
		a.Cluster.Stop()
	}

	started := make(chan struct{}, 4)
	release := make(chan struct{})
	var calls atomic.Int32

	a.anomalyMu.Lock()
	a.anomalyDetectFn = func(workspaceID string) error {
		calls.Add(1)
		started <- struct{}{}
		<-release
		return nil
	}
	a.anomalyMu.Unlock()

	ws := "ws-async"
	// Trigger two concurrent GetDashboardStats calls while detectAnomalies is blocked.
	start := time.Now()
	if _, rpcErr := a.GetDashboardStats(models.GetDashboardStatsRequest{WorkspaceID: &ws}); rpcErr != nil {
		t.Fatalf("first GetDashboardStats: %+v", rpcErr)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("GetDashboardStats blocked for %v while detectAnomalies was paused", elapsed)
	}

	// Wait until the first background goroutine has entered anomalyDetectFn.
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("expected async anomaly detection goroutine to start")
	}

	// A second call for the same workspace while in-flight must deduplicate and not spawn another run.
	if _, rpcErr := a.GetDashboardStats(models.GetDashboardStatsRequest{WorkspaceID: &ws}); rpcErr != nil {
		t.Fatalf("second GetDashboardStats: %+v", rpcErr)
	}

	close(release)
	a.stopAnomalyDetection()

	if got := calls.Load(); got != 1 {
		t.Errorf("expected concurrent triggers for same workspace to deduplicate to 1 run, got %d", got)
	}
}

func TestGetDashboardStats_CachesClustersCreatedAtSchemaProbe(t *testing.T) {
	a := newAIExtraTestApp(t)
	if a.Cluster != nil {
		a.Cluster.Stop()
	}

	ws := "ws-schema-cache"
	if _, rpcErr := a.GetDashboardStats(models.GetDashboardStatsRequest{WorkspaceID: &ws}); rpcErr != nil {
		t.Fatalf("first GetDashboardStats: %+v", rpcErr)
	}
	if probes := a.clustersCreatedAtProbes.Load(); probes != 1 {
		t.Fatalf("expected 1 information_schema probe after first call, got %d", probes)
	}

	// Even if a column is added later, the cached schema check must NOT re-query information_schema.columns.
	if _, err := a.DB.Conn.Exec(`ALTER TABLE clusters ADD COLUMN created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP`); err != nil {
		t.Fatalf("alter clusters: %v", err)
	}
	if _, err := a.DB.Conn.Exec(`INSERT INTO clusters (workspace_id, cluster_id, template, count) VALUES ('ws-schema-cache', 'c1', 'tmpl', 1)`); err != nil {
		t.Fatalf("insert cluster: %v", err)
	}

	res, rpcErr := a.GetDashboardStats(models.GetDashboardStatsRequest{WorkspaceID: &ws})
	m := mustMap(t, res, rpcErr)

	if probes := a.clustersCreatedAtProbes.Load(); probes != 1 {
		t.Errorf("expected information_schema probe count to remain 1, got %d", probes)
	}
	if got := m["new_patterns_count"].(int64); got != 0 {
		t.Errorf("expected cached false schema check to keep new_patterns_count=0, got %d", got)
	}
}

func TestDetectAnomalies_ConcurrentWithClusteringBatchWrites(t *testing.T) {
	a := newAIExtraTestApp(t)
	if a.Cluster != nil {
		a.Cluster.Stop()
	}

	// Seed logs to update and scan.
	for i := 0; i < 20; i++ {
		if _, err := a.DB.Conn.Exec(
			`INSERT INTO logs (workspace_id, source_id, cluster_id, timestamp, level, processed) VALUES (?, 'src1', 'c1', ?, 'INFO', FALSE)`,
			"ws-conc", fmt.Sprintf("2024-01-02 11:%02d:00", i),
		); err != nil {
			t.Fatalf("seed log %d: %v", i, err)
		}
	}

	rows, err := a.DB.SelectUnprocessedLogs(20)
	if err != nil {
		t.Fatalf("SelectUnprocessedLogs: %v", err)
	}
	updates := make([]db.LogUpdate, 0, len(rows))
	for _, r := range rows {
		updates = append(updates, db.LogUpdate{
			LogID:      r.ID,
			Timestamp:  sql.NullString{String: "2024-01-02 11:30:00", Valid: true},
			Level:      sql.NullString{String: "INFO", Valid: true},
			FacetsJSON: "{}",
			ClusterID:  sql.NullString{String: "c1", Valid: true},
		})
	}
	increments := []db.ClusterIncrement{{WorkspaceID: "ws-conc", ClusterID: "c1", Template: "tmpl", Count: len(updates)}}

	var wg sync.WaitGroup
	errCh := make(chan error, 2)

	wg.Add(2)
	go func() {
		defer wg.Done()
		if err := a.DB.ApplyClusteringBatch(updates, increments); err != nil {
			errCh <- fmt.Errorf("ApplyClusteringBatch: %w", err)
		}
	}()
	go func() {
		defer wg.Done()
		if err := a.detectAnomalies("ws-conc"); err != nil {
			errCh <- fmt.Errorf("detectAnomalies: %w", err)
		}
	}()
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Error(err)
	}
}

func TestDetectAnomalies_ConcurrentApplyClusteringBatchPreservesIncrements(t *testing.T) {
	a := newAIExtraTestApp(t)
	if a.Cluster != nil {
		a.Cluster.Stop()
	}

	// Seed pre-existing hourly count (e.g., from earlier batches) plus logs in another workspace.
	if _, err := a.DB.Conn.Exec(
		`INSERT INTO hourly_cluster_counts (workspace_id, cluster_id, hour_bucket, count) VALUES ('ws-conc', 'c1', '2024-01-02 11', 50)`,
	); err != nil {
		t.Fatalf("seed hourly_cluster_counts: %v", err)
	}
	for i := 0; i < 10; i++ {
		if _, err := a.DB.Conn.Exec(
			`INSERT INTO logs (workspace_id, source_id, cluster_id, timestamp, level, processed) VALUES ('ws-other', 'src2', 'c-other', '2024-01-02 11:10:00', 'INFO', TRUE)`,
		); err != nil {
			t.Fatalf("seed other workspace log %d: %v", i, err)
		}
	}

	// Seed 20 unprocessed logs in ws-conc to be committed via ApplyClusteringBatch.
	for i := 0; i < 20; i++ {
		if _, err := a.DB.Conn.Exec(
			`INSERT INTO logs (workspace_id, source_id, cluster_id, timestamp, level, processed) VALUES ('ws-conc', 'src1', NULL, ?, 'INFO', FALSE)`,
			fmt.Sprintf("2024-01-02 11:%02d:00", i),
		); err != nil {
			t.Fatalf("seed unprocessed log %d: %v", i, err)
		}
	}

	rows, err := a.DB.SelectUnprocessedLogs(20)
	if err != nil {
		t.Fatalf("SelectUnprocessedLogs: %v", err)
	}
	updates := make([]db.LogUpdate, 0, len(rows))
	for _, r := range rows {
		updates = append(updates, db.LogUpdate{
			LogID:      r.ID,
			Timestamp:  sql.NullString{String: "2024-01-02 11:30:00", Valid: true},
			Level:      sql.NullString{String: "INFO", Valid: true},
			FacetsJSON: "{}",
			ClusterID:  sql.NullString{String: "c1", Valid: true},
		})
	}
	increments := []db.ClusterIncrement{{WorkspaceID: "ws-conc", ClusterID: "c1", Template: "tmpl", Count: len(updates)}}

	var wg sync.WaitGroup
	errCh := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		if err := a.DB.ApplyClusteringBatch(updates, increments); err != nil {
			errCh <- fmt.Errorf("ApplyClusteringBatch: %w", err)
		}
	}()
	go func() {
		defer wg.Done()
		if err := a.detectAnomalies("ws-conc"); err != nil {
			errCh <- fmt.Errorf("detectAnomalies: %w", err)
		}
	}()
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatal(err)
	}

	// ApplyClusteringBatch incremented 50 + 20 = 70; detectAnomalies must not regress it down to 20.
	var count int
	if err := a.DB.Conn.QueryRow(
		`SELECT count FROM hourly_cluster_counts WHERE workspace_id = 'ws-conc' AND cluster_id = 'c1' AND hour_bucket = '2024-01-02 11'`,
	).Scan(&count); err != nil {
		t.Fatalf("query ws-conc count: %v", err)
	}
	if count != 70 {
		t.Errorf("ws-conc hourly_cluster_counts = %d, want 70 (must not regress concurrent increment)", count)
	}

	// ws-other must not be touched by ws-conc healing.
	var otherRows int
	if err := a.DB.Conn.QueryRow(
		`SELECT COUNT(*) FROM hourly_cluster_counts WHERE workspace_id = 'ws-other'`,
	).Scan(&otherRows); err != nil {
		t.Fatalf("query ws-other count: %v", err)
	}
	if otherRows != 0 {
		t.Errorf("ws-other hourly_cluster_counts rows = %d, want 0", otherRows)
	}
}

func BenchmarkDetectAnomalies_ConcurrentApplyClusteringBatch(b *testing.B) {
	a, err := NewApp(db.MemoryDB)
	if err != nil {
		b.Fatalf("NewApp: %v", err)
	}
	b.Cleanup(func() { _ = a.Close() })
	if a.Cluster != nil {
		a.Cluster.Stop()
	}

	// Seed multi-workspace logs (50,000 rows across 10 background workspaces + 500 in target workspace).
	if _, err := a.DB.Conn.Exec(`
		INSERT INTO logs (workspace_id, source_id, cluster_id, timestamp, level, processed)
		SELECT
			'ws-bg-' || CAST(i % 10 AS VARCHAR),
			'src-bg',
			'c-' || CAST(i % 25 AS VARCHAR),
			'2024-01-02 ' || LPAD(CAST((i % 12) AS VARCHAR), 2, '0') || ':15:00',
			'INFO',
			TRUE
		FROM range(50000) t(i)
	`); err != nil {
		b.Fatalf("seed background workspace logs: %v", err)
	}
	if _, err := a.DB.Conn.Exec(`
		INSERT INTO logs (workspace_id, source_id, cluster_id, timestamp, level, processed)
		SELECT
			'ws-target',
			'src-target',
			'c-' || CAST(i % 5 AS VARCHAR),
			'2024-01-02 ' || LPAD(CAST((i % 12) AS VARCHAR), 2, '0') || ':20:00',
			'INFO',
			TRUE
		FROM range(500) t(i)
	`); err != nil {
		b.Fatalf("seed target workspace logs: %v", err)
	}

	// Seed a small batch of logs in ws-target for ApplyClusteringBatch updates.
	if _, err := a.DB.Conn.Exec(`
		INSERT INTO logs (workspace_id, source_id, cluster_id, timestamp, level, processed)
		SELECT 'ws-target', 'src-target', 'c-0', '2024-01-02 11:30:00', 'INFO', FALSE
		FROM range(20) t(i)
	`); err != nil {
		b.Fatalf("seed batch logs: %v", err)
	}
	rows, err := a.DB.SelectUnprocessedLogs(20)
	if err != nil {
		b.Fatalf("SelectUnprocessedLogs: %v", err)
	}
	updates := make([]db.LogUpdate, 0, len(rows))
	for _, r := range rows {
		updates = append(updates, db.LogUpdate{
			LogID:      r.ID,
			Timestamp:  sql.NullString{String: "2024-01-02 11:30:00", Valid: true},
			Level:      sql.NullString{String: "INFO", Valid: true},
			FacetsJSON: "{}",
			ClusterID:  sql.NullString{String: "c-0", Valid: true},
		})
	}
	increments := []db.ClusterIncrement{{WorkspaceID: "ws-target", ClusterID: "c-0", Template: "tmpl", Count: len(updates)}}

	key := anomalyThrottleKey(a, "ws-target")
	stopCh := make(chan struct{})
	startedCh := make(chan struct{})
	var bgWg sync.WaitGroup
	bgWg.Add(1)
	go func() {
		defer bgWg.Done()
		first := true
		for {
			select {
			case <-stopCh:
				return
			default:
			}
			anomalyThrottleMu.Lock()
			delete(anomalyLastRun, key)
			anomalyThrottleMu.Unlock()
			if first {
				close(startedCh)
				first = false
			}
			_ = a.detectAnomalies("ws-target")
		}
	}()
	<-startedCh
	// Give the background goroutine a moment to enter detectAnomalies.
	time.Sleep(5 * time.Millisecond)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := a.DB.ApplyClusteringBatch(updates, increments); err != nil {
			b.StopTimer()
			close(stopCh)
			bgWg.Wait()
			b.Fatalf("ApplyClusteringBatch: %v", err)
		}
	}
	b.StopTimer()

	close(stopCh)
	bgWg.Wait()
}
