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
	}
}
