package app

import (
	"fmt"
	"testing"
	"time"

	"loglensai/backend-go/internal/db"
	"loglensai/backend-go/internal/models"
)

func seedDashboardBenchmarkDB(b *testing.B, rowCount int) *App {
	b.Helper()
	a, err := NewApp(db.MemoryDB)
	if err != nil {
		b.Fatalf("NewApp: %v", err)
	}
	// Stop clustering worker so benchmark measures GetDashboardStats deterministically.
	if a.Cluster != nil {
		a.Cluster.Stop()
	}
	b.Cleanup(func() { _ = a.Close() })

	// Seed log_sources, clusters, and cluster_triage.
	for i := 0; i < 5; i++ {
		if _, err := a.DB.Conn.Exec(
			`INSERT INTO log_sources (id, workspace_id, name, type, path) VALUES (?, 'ws1', ?, 'file', '/tmp/a.log')`,
			fmt.Sprintf("src-%d", i), fmt.Sprintf("Source %d", i),
		); err != nil {
			b.Fatalf("seed source: %v", err)
		}
	}
	for i := 0; i < 20; i++ {
		cid := fmt.Sprintf("c-%d", i)
		if _, err := a.DB.Conn.Exec(
			`INSERT INTO clusters (workspace_id, cluster_id, template, count) VALUES ('ws1', ?, ?, 100)`,
			cid, fmt.Sprintf("Template message <*> number %d", i),
		); err != nil {
			b.Fatalf("seed cluster: %v", err)
		}
		if err := a.DB.UpsertClusterTriage(db.ClusterTriage{
			WorkspaceID: "ws1",
			ClusterID:   cid,
			Template:    fmt.Sprintf("Template message <*> number %d", i),
			Category:    "application",
			Severity:    3.0,
			IsOutage:    i%5 == 0,
			Confidence:  0.9,
		}); err != nil {
			b.Fatalf("seed triage: %v", err)
		}
	}

	// Bulk-generate rows directly inside DuckDB using generate_series for speed.
	_, err = a.DB.Conn.Exec(fmt.Sprintf(`
		INSERT INTO logs (workspace_id, source_id, line_id, raw_text, timestamp, level, cluster_id, processed)
		SELECT
			'ws1',
			'src-' || (i %% 5),
			i,
			'raw log line ' || i,
			strftime(TIMESTAMP '2024-01-01 00:00:00' + INTERVAL (i %% 86400) SECOND, '%%Y-%%m-%%d %%H:%%M:%%S'),
			CASE
				WHEN i %% 10 = 0 THEN 'ERROR'
				WHEN i %% 5 = 0 THEN 'WARN'
				WHEN i %% 3 = 0 THEN 'DEBUG'
				ELSE 'INFO'
			END,
			'c-' || (i %% 20),
			TRUE
		FROM range(0, %d) t(i)
	`, rowCount))
	if err != nil {
		b.Fatalf("seed %d logs: %v", rowCount, err)
	}
	return a
}

func seedMultiWorkspaceDashboardBenchmarkDB(b *testing.B, rowCount int) *App {
	b.Helper()
	a, err := NewApp(db.MemoryDB)
	if err != nil {
		b.Fatalf("NewApp: %v", err)
	}
	if a.Cluster != nil {
		a.Cluster.Stop()
	}
	b.Cleanup(func() { _ = a.Close() })

	// 5 workspaces, 10 sources (2 sources per workspace), 20 clusters per workspace.
	for w := 0; w < 5; w++ {
		ws := fmt.Sprintf("ws-%d", w)
		for s := 0; s < 2; s++ {
			srcIdx := w*2 + s
			if _, err := a.DB.Conn.Exec(
				`INSERT INTO log_sources (id, workspace_id, name, type, path) VALUES (?, ?, ?, 'file', '/tmp/a.log')`,
				fmt.Sprintf("src-%d", srcIdx), ws, fmt.Sprintf("Source %d", srcIdx),
			); err != nil {
				b.Fatalf("seed source: %v", err)
			}
		}
		for c := 0; c < 20; c++ {
			cid := fmt.Sprintf("c-%d-%d", w, c)
			if _, err := a.DB.Conn.Exec(
				`INSERT INTO clusters (workspace_id, cluster_id, template, count) VALUES (?, ?, ?, 100)`,
				ws, cid, fmt.Sprintf("Template message <*> number %d", c),
			); err != nil {
				b.Fatalf("seed cluster: %v", err)
			}
		}
	}

	// Bulk-generate rows grouped by workspace/source with monotonic timestamps per source
	// so DuckDB row-group zone maps reflect realistic multi-workspace ingestion.
	// 1 workspace (20%) + 1 source (10%) + 20% time window = 2% selectivity.
	rowsPerSource := rowCount / 10
	if rowsPerSource < 1 {
		rowsPerSource = 1
	}
	_, err = a.DB.Conn.Exec(fmt.Sprintf(`
		INSERT INTO logs (workspace_id, source_id, line_id, raw_text, timestamp, level, cluster_id, processed)
		SELECT
			'ws-' || CAST(CAST(i / %d AS BIGINT) / 2 AS VARCHAR),
			'src-' || CAST(CAST(i / %d AS BIGINT) AS VARCHAR),
			i,
			'raw log line ' || i,
			strftime(TIMESTAMP '2024-01-01 00:00:00' + INTERVAL (CAST(((i %% %d) * 86400) / %d AS BIGINT)) SECOND, '%%Y-%%m-%%d %%H:%%M:%%S'),
			CASE
				WHEN i %% 10 = 0 THEN 'ERROR'
				WHEN i %% 5 = 0 THEN 'WARN'
				WHEN i %% 3 = 0 THEN 'DEBUG'
				ELSE 'INFO'
			END,
			'c-' || CAST(CAST(i / %d AS BIGINT) / 2 AS VARCHAR) || '-' || CAST(i %% 20 AS VARCHAR),
			TRUE
		FROM range(0, %d) t(i)
	`, rowsPerSource, rowsPerSource, rowsPerSource, rowsPerSource, rowsPerSource, rowsPerSource*10))
	if err != nil {
		b.Fatalf("seed %d multi-workspace logs: %v", rowCount, err)
	}
	return a
}

func BenchmarkGetDashboardStats(b *testing.B) {
	sizes := []int{50_000, 500_000, 1_000_000}
	for _, n := range sizes {
		b.Run(fmt.Sprintf("Warm_%d", n), func(b *testing.B) {
			a := seedDashboardBenchmarkDB(b, n)
			ws := "ws1"
			req := models.GetDashboardStatsRequest{WorkspaceID: &ws}
			// Warmup call (primes anomaly throttle).
			if _, rpcErr := a.GetDashboardStats(req); rpcErr != nil {
				b.Fatalf("warmup: %+v", rpcErr)
			}
			// Wait briefly for any async anomaly goroutine to settle before measuring warm path.
			time.Sleep(100 * time.Millisecond)

			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, rpcErr := a.GetDashboardStats(req); rpcErr != nil {
					b.Fatalf("GetDashboardStats: %+v", rpcErr)
				}
			}
		})

		b.Run(fmt.Sprintf("Unthrottled_%d", n), func(b *testing.B) {
			a := seedDashboardBenchmarkDB(b, n)
			ws := "ws1"
			req := models.GetDashboardStatsRequest{WorkspaceID: &ws}
			key := anomalyThrottleKey(a, ws)

			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				anomalyThrottleMu.Lock()
				delete(anomalyLastRun, key)
				anomalyThrottleMu.Unlock()
				if _, rpcErr := a.GetDashboardStats(req); rpcErr != nil {
					b.Fatalf("GetDashboardStats: %+v", rpcErr)
				}
			}
		})

		b.Run(fmt.Sprintf("MultiWorkspaceFiltered_2pct_%d", n), func(b *testing.B) {
			a := seedMultiWorkspaceDashboardBenchmarkDB(b, n)
			ws := "ws-0"
			src := "src-0"
			// 20% of 86400s = 17280s (00:00:00 to 04:48:00) on 1 of 10 sources => 2% selectivity.
			start := "2024-01-01 00:00:00"
			end := "2024-01-01 04:47:59"
			req := models.GetDashboardStatsRequest{
				WorkspaceID:        &ws,
				SourceID:           &src,
				StartTime:          &start,
				EndTime:            &end,
				ActiveWorkspaceIDs: []string{"ws-0", "ws-1", "ws-2", "ws-3", "ws-4"},
			}
			// Warmup call (primes anomaly throttle and schema probe cache).
			if _, rpcErr := a.GetDashboardStats(req); rpcErr != nil {
				b.Fatalf("warmup: %+v", rpcErr)
			}
			time.Sleep(100 * time.Millisecond)

			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, rpcErr := a.GetDashboardStats(req); rpcErr != nil {
					b.Fatalf("GetDashboardStats: %+v", rpcErr)
				}
			}
			b.StopTimer()
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/1e6, "ms/op")
		})
	}
}
