package app

import (
	"fmt"
	"path/filepath"
	"testing"

	"loglensai/backend-go/internal/models"
)

func seedBenchmarkLogs(b *testing.B, a *App, workspaceID string, rowCount int) {
	b.Helper()
	_, err := a.DB.Conn.Exec(`
		INSERT INTO logs (
			workspace_id, source_id, line_id, raw_text, timestamp, ingest_timestamp,
			level, cluster_id, has_comment, comment, facets, processed
		)
		SELECT
			?,
			'src-' || (i % 4),
			i,
			'log line ' || i,
			'2025-01-01 00:00:00',
			'2025-01-01 00:00:00',
			CASE i % 5
				WHEN 0 THEN 'ERROR'
				WHEN 1 THEN 'WARN'
				WHEN 2 THEN 'INFO'
				WHEN 3 THEN 'DEBUG'
				ELSE NULL
			END,
			NULL,
			FALSE,
			NULL,
			CASE WHEN i % 10 = 0 THEN NULL
			ELSE CAST(json_object(
				'ip', '10.0.' || ((i / 256) % 20) || '.' || (i % 25),
				'uuid', '00000000-0000-0000-0000-' || lpad(CAST(i % 50 AS VARCHAR), 12, '0'),
				'user_id', 'user-' || (i % 30),
				'host', 'host-' || (i % 15),
				'thread', 'worker-' || (i % 16),
				'logger', 'svc.module.' || (i % 12),
				'status', CASE i % 4 WHEN 0 THEN 'ok' WHEN 1 THEN 'fail' WHEN 2 THEN 'retry' ELSE 'timeout' END,
				'method', 'handle_' || (i % 14),
				'email', 'u' || (i % 25) || '@example.com',
				'http_method', CASE i % 4 WHEN 0 THEN 'GET' WHEN 1 THEN 'POST' WHEN 2 THEN 'PUT' ELSE 'DELETE' END,
				'http_status', CASE i % 5 WHEN 0 THEN '200' WHEN 1 THEN '201' WHEN 2 THEN '400' WHEN 3 THEN '404' ELSE '500' END
			) AS JSON)
			END,
			TRUE
		FROM range(?) t(i)
	`, workspaceID, rowCount)
	if err != nil {
		b.Fatalf("seedBenchmarkLogs(%d): %v", rowCount, err)
	}
}

func BenchmarkGetMetadataFacets(b *testing.B) {
	sizes := []int{10_000, 50_000, 100_000, 200_000}
	for _, n := range sizes {
		b.Run(fmt.Sprintf("rows=%d", n), func(b *testing.B) {
			dbPath := filepath.Join(b.TempDir(), "bench.duckdb")
			a, err := NewApp(dbPath)
			if err != nil {
				b.Fatalf("NewApp: %v", err)
			}
			b.Cleanup(func() { _ = a.Close() })

			seedBenchmarkLogs(b, a, "ws-bench", n)

			req := models.GetMetadataFacetsRequest{WorkspaceID: "ws-bench"}
			// Warmup one call to ensure everything is initialized.
			res, rpcErr := a.GetMetadataFacets(req)
			if rpcErr != nil {
				b.Fatalf("warmup GetMetadataFacets: %+v", rpcErr)
			}
			if m, ok := res.(map[string]any); !ok || len(m) != len(baseFacetKeys) {
				b.Fatalf("warmup returned %d keys, want %d", len(m), len(baseFacetKeys))
			}

			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, rpcErr := a.GetMetadataFacets(req); rpcErr != nil {
					b.Fatalf("GetMetadataFacets: %+v", rpcErr)
				}
			}
		})
	}
}
