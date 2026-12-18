package app

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/marcboeker/go-duckdb"

	"loglensai/backend-go/internal/models"
)

// referenceSequentialGetMetadataFacets mirrors the original per-key sequential
// DuckDB loop so parity tests can compare GetMetadataFacets directly against it.
func referenceSequentialGetMetadataFacets(t *testing.T, a *App, req models.GetMetadataFacetsRequest) map[string]any {
	t.Helper()
	results := make(map[string]any)

	for _, key := range a.facetKeys(req.WorkspaceID) {
		var queryField string
		params := []any{req.WorkspaceID}
		whereClauses := []string{"workspace_id = ?"}

		if key == "level" {
			queryField = "level"
			whereClauses = append(whereClauses, "level IS NOT NULL")
		} else {
			safe := sanitizeFacetKey(key)
			if safe == "" {
				continue
			}
			queryField = fmt.Sprintf(`json_extract_string(facets, '$."%s"')`, safe)
			whereClauses = append(whereClauses, queryField+" IS NOT NULL")
		}

		if len(req.SourceIDs) > 0 {
			placeholders := make([]string, len(req.SourceIDs))
			for i, id := range req.SourceIDs {
				placeholders[i] = "?"
				params = append(params, id)
			}
			whereClauses = append(whereClauses, "source_id IN ("+strings.Join(placeholders, ",")+")")
		}

		q := fmt.Sprintf(
			`SELECT %s as val, count(*) as cnt FROM logs WHERE %s GROUP BY val ORDER BY cnt DESC LIMIT 10`,
			queryField, strings.Join(whereClauses, " AND "),
		)
		rows, err := a.DB.Conn.Query(q, params...)
		if err != nil {
			t.Fatalf("reference query for %q failed: %v", key, err)
		}

		var entries []map[string]any
		for rows.Next() {
			var val any
			var cnt int64
			if err := rows.Scan(&val, &cnt); err != nil {
				rows.Close()
				t.Fatalf("reference scan for %q failed: %v", key, err)
			}
			entries = append(entries, map[string]any{
				"value": fmt.Sprintf("%v", normalizeSQLValue(val)),
				"count": cnt,
			})
		}
		rows.Close()

		if len(entries) > 0 {
			results[key] = entries
		}
	}

	return results
}

func seedFacetExtractionRules(t *testing.T, a *App, globalRules, wsID, wsRules string) {
	t.Helper()
	if globalRules != "" {
		if _, err := a.DB.Conn.Exec(
			`INSERT INTO settings (key, value) VALUES ('facet_extractions', ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`,
			globalRules,
		); err != nil {
			t.Fatalf("seed global facet_extractions: %v", err)
		}
	}
	if wsID != "" && wsRules != "" {
		if _, err := a.DB.Conn.Exec(
			`INSERT INTO workspace_settings (workspace_id, key, value) VALUES (?, 'facet_extractions', ?) ON CONFLICT (workspace_id, key) DO UPDATE SET value = excluded.value`,
			wsID, wsRules,
		); err != nil {
			t.Fatalf("seed workspace facet_extractions: %v", err)
		}
	}
}

func assertFacetsEqual(t *testing.T, got, want map[string]any) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("facet key count mismatch: got %d (%v), want %d (%v)", len(got), got, len(want), want)
	}
	normalize := func(entries []map[string]any) []map[string]any {
		cp := make([]map[string]any, len(entries))
		copy(cp, entries)
		sort.Slice(cp, func(i, j int) bool {
			ci, cj := cp[i]["count"].(int64), cp[j]["count"].(int64)
			if ci != cj {
				return ci > cj
			}
			return cp[i]["value"].(string) < cp[j]["value"].(string)
		})
		return cp
	}
	for k, wRaw := range want {
		gRaw, ok := got[k]
		if !ok {
			t.Fatalf("missing facet key %q", k)
		}
		gEntries, ok := gRaw.([]map[string]any)
		if !ok {
			t.Fatalf("got[%q] has type %T, want []map[string]any", k, gRaw)
		}
		wEntries, ok := wRaw.([]map[string]any)
		if !ok {
			t.Fatalf("want[%q] has type %T, want []map[string]any", k, wRaw)
		}
		if len(gEntries) > 10 {
			t.Fatalf("got[%q] has %d entries, want <= 10", k, len(gEntries))
		}
		for i := 1; i < len(gEntries); i++ {
			if gEntries[i]["count"].(int64) > gEntries[i-1]["count"].(int64) {
				t.Fatalf("got[%q] not sorted descending by count: %#v", k, gEntries)
			}
		}
		if !reflect.DeepEqual(normalize(gEntries), normalize(wEntries)) {
			t.Fatalf("facet %q mismatch:\ngot:  %#v\nwant: %#v", k, gEntries, wEntries)
		}
	}
}

func TestGetMetadataFacets_ParityAndEdgeCases(t *testing.T) {
	a := newLogOpsTestApp(t)

	// Global rules include a hyphenated key and an invalid key that sanitizes to "".
	seedFacetExtractionRules(
		t, a,
		`[{"name":"request-id"},{"name":"!!!"}]`,
		"ws1",
		`[{"name":"x-trace-id"},{"name":"$$$"}]`,
	)

	// Seed 15 distinct hosts with strictly decreasing frequencies (15 down to 1)
	// so top-10 truncation and descending count ordering are deterministic.
	for i := 1; i <= 15; i++ {
		host := fmt.Sprintf("host-%02d", i)
		for c := 0; c < i; c++ {
			src := "src1"
			if c%2 == 1 {
				src = "src2"
			}
			lvl := "INFO"
			if i%3 == 0 {
				lvl = "ERROR"
			} else if i%3 == 1 {
				lvl = "WARN"
			}
			facets := fmt.Sprintf(
				`{"ip":"10.0.0.%d","host":"%s","http_status":"%d","request-id":"req-%02d","x-trace-id":"tr-%02d","user_id":null}`,
				(i%5)+1, host, 200+(i%3)*100, (i%4)+1, (i%3)+1,
			)
			seedLogRow(t, a, "ws1", src, lvl, "2025-01-01 00:00:00", "line", nil, facets)
		}
	}

	// Seed rows with NULL facets, empty JSON facets, and NULL level.
	seedLogRow(t, a, "ws1", "src1", "DEBUG", "2025-01-01 00:00:01", "null facets", nil, "")
	seedLogRow(t, a, "ws1", "src1", "DEBUG", "2025-01-01 00:00:02", "empty facets", nil, `{}`)
	if _, err := a.DB.Conn.Exec(`
		INSERT INTO logs (workspace_id, source_id, line_id, raw_text, timestamp, ingest_timestamp, level, cluster_id, has_comment, comment, facets, processed)
		VALUES ('ws1', 'src1', 0, 'null level', '2025-01-01 00:00:03', '2025-01-01 00:00:03', NULL, NULL, FALSE, NULL, CAST('{"email":"a@b.com"}' AS JSON), TRUE)
	`); err != nil {
		t.Fatalf("insert null level row: %v", err)
	}

	// Seed another workspace to verify strict workspace isolation.
	seedLogRow(t, a, "ws2", "src1", "FATAL", "2025-01-01 00:00:04", "ws2 secret", nil,
		`{"ip":"192.168.99.99","host":"ws2-host","request-id":"ws2-req","x-trace-id":"ws2-tr"}`)

	t.Run("full workspace parity with sequential reference", func(t *testing.T) {
		req := models.GetMetadataFacetsRequest{WorkspaceID: "ws1"}
		res, rpcErr := a.GetMetadataFacets(req)
		got := logopsAsMap(t, res, rpcErr)
		want := referenceSequentialGetMetadataFacets(t, a, req)

		assertFacetsEqual(t, got, want)

		// Verify top-10 truncation on host (15 distinct hosts seeded).
		hosts, ok := got["host"].([]map[string]any)
		if !ok || len(hosts) != 10 {
			t.Fatalf("host entries len = %d, want 10: %#v", len(hosts), got["host"])
		}
		if hosts[0]["value"] != "host-15" || hosts[0]["count"] != int64(15) {
			t.Fatalf("top host = %#v, want host-15 with count 15", hosts[0])
		}
		if hosts[9]["value"] != "host-06" || hosts[9]["count"] != int64(6) {
			t.Fatalf("10th host = %#v, want host-06 with count 6", hosts[9])
		}

		// Verify hyphenated custom keys are present and ws2 data did not leak.
		if _, ok := got["request-id"]; !ok {
			t.Fatalf("missing hyphenated global custom key request-id")
		}
		if _, ok := got["x-trace-id"]; !ok {
			t.Fatalf("missing hyphenated workspace custom key x-trace-id")
		}
		if _, ok := got["!!!"]; ok {
			t.Fatalf("invalid sanitized-empty key !!! should be omitted")
		}
		if _, ok := got["user_id"]; ok {
			t.Fatalf("all-null key user_id should be omitted")
		}
	})

	t.Run("source_ids filter parity", func(t *testing.T) {
		req := models.GetMetadataFacetsRequest{WorkspaceID: "ws1", SourceIDs: []string{"src2"}}
		res, rpcErr := a.GetMetadataFacets(req)
		got := logopsAsMap(t, res, rpcErr)
		want := referenceSequentialGetMetadataFacets(t, a, req)

		assertFacetsEqual(t, got, want)
		// email was only seeded in src1, so it must be absent when filtering to src2.
		if _, ok := got["email"]; ok {
			t.Fatalf("src1-only facet email leaked into src2 filter")
		}
	})

	t.Run("empty source returns empty map", func(t *testing.T) {
		req := models.GetMetadataFacetsRequest{WorkspaceID: "ws1", SourceIDs: []string{"src-does-not-exist"}}
		res, rpcErr := a.GetMetadataFacets(req)
		got := logopsAsMap(t, res, rpcErr)
		if len(got) != 0 {
			t.Fatalf("got %#v, want empty map", got)
		}
	})

	t.Run("workspace isolation", func(t *testing.T) {
		req := models.GetMetadataFacetsRequest{WorkspaceID: "ws2"}
		res, rpcErr := a.GetMetadataFacets(req)
		got := logopsAsMap(t, res, rpcErr)
		levels, ok := got["level"].([]map[string]any)
		if !ok || len(levels) != 1 || levels[0]["value"] != "FATAL" || levels[0]["count"] != int64(1) {
			t.Fatalf("ws2 levels = %#v, want single FATAL count 1", got["level"])
		}
		// ws2 does not have ws1's workspace-scoped rule x-trace-id.
		if _, ok := got["x-trace-id"]; ok {
			t.Fatalf("ws1 workspace rule x-trace-id should not appear in ws2")
		}
	})
}

func TestGetMetadataFacets_LevelOnlyAndSingleJSONKeyBatch(t *testing.T) {
	a := newLogOpsTestApp(t)
	seedLogRow(t, a, "ws1", "src1", "ERROR", "2025-01-01 00:00:00", "e1", nil, `{"custom-one":"v1"}`)
	seedLogRow(t, a, "ws1", "src1", "ERROR", "2025-01-01 00:00:01", "e2", nil, `{"custom-one":"v1"}`)
	seedLogRow(t, a, "ws1", "src1", "INFO", "2025-01-01 00:00:02", "i1", nil, "")

	t.Run("level-only batch does not pass empty array to json_extract_string", func(t *testing.T) {
		results := make(map[string]any)
		a.queryMetadataFacetsBatch(
			[]facetKeySpec{{origKey: "level", isLevel: true}},
			"workspace_id = ?",
			[]any{"ws1"},
			results,
		)
		want := map[string]any{
			"level": []map[string]any{
				{"value": "ERROR", "count": int64(2)},
				{"value": "INFO", "count": int64(1)},
			},
		}
		if !reflect.DeepEqual(results, want) {
			t.Fatalf("level-only batch got %#v, want %#v", results, want)
		}
	})

	t.Run("single JSON key batch", func(t *testing.T) {
		results := make(map[string]any)
		a.queryMetadataFacetsBatch(
			[]facetKeySpec{{origKey: "custom-one", safeKey: "custom-one"}},
			"workspace_id = ?",
			[]any{"ws1"},
			results,
		)
		want := map[string]any{
			"custom-one": []map[string]any{
				{"value": "v1", "count": int64(2)},
			},
		}
		if !reflect.DeepEqual(results, want) {
			t.Fatalf("single JSON key batch got %#v, want %#v", results, want)
		}
	})
}

func TestGetMetadataFacets_MoreThan60CustomRules(t *testing.T) {
	a := newLogOpsTestApp(t)

	// 65 custom rules + 12 base keys = 77 total keys (chunks into 60 + 17).
	type rule struct {
		Name string `json:"name"`
	}
	const numCustom = 65
	rules := make([]rule, numCustom)
	facetMap := make(map[string]string, numCustom+1)
	facetMap["ip"] = "10.1.2.3"
	for i := 0; i < numCustom; i++ {
		name := fmt.Sprintf("custom-key-%02d", i)
		rules[i] = rule{Name: name}
		facetMap[name] = fmt.Sprintf("val-%02d", i)
	}
	rulesJSON, err := json.Marshal(rules)
	if err != nil {
		t.Fatalf("marshal rules: %v", err)
	}
	facetsJSON, err := json.Marshal(facetMap)
	if err != nil {
		t.Fatalf("marshal facets: %v", err)
	}

	seedFacetExtractionRules(t, a, "", "ws-many", string(rulesJSON))
	seedLogRow(t, a, "ws-many", "src1", "WARN", "2025-01-01 00:00:00", "row1", nil, string(facetsJSON))
	seedLogRow(t, a, "ws-many", "src1", "WARN", "2025-01-01 00:00:01", "row2", nil, string(facetsJSON))

	req := models.GetMetadataFacetsRequest{WorkspaceID: "ws-many"}
	res, rpcErr := a.GetMetadataFacets(req)
	got := logopsAsMap(t, res, rpcErr)
	want := referenceSequentialGetMetadataFacets(t, a, req)

	assertFacetsEqual(t, got, want)
	// Expect level + ip + all 65 custom keys = 67 keys.
	if len(got) != numCustom+2 {
		t.Fatalf("got %d facet keys, want %d", len(got), numCustom+2)
	}
	// Spot-check keys in both the first batch (index 0) and second batch (index 64).
	for _, idx := range []int{0, 47, 48, 64} {
		k := fmt.Sprintf("custom-key-%02d", idx)
		wantVal := fmt.Sprintf("val-%02d", idx)
		entries, ok := got[k].([]map[string]any)
		if !ok || len(entries) != 1 || entries[0]["value"] != wantVal || entries[0]["count"] != int64(2) {
			t.Fatalf("key %q = %#v, want [{value:%q count:2}]", k, got[k], wantVal)
		}
	}
}

// --- Query-count regression test ---

type countingConnector struct {
	base       driver.Connector
	logsQueryN *atomic.Int64
}

func (c *countingConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.base.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &countingConn{Conn: conn, logsQueryN: c.logsQueryN}, nil
}

func (c *countingConnector) Driver() driver.Driver {
	return c.base.Driver()
}

type countingConn struct {
	driver.Conn
	logsQueryN *atomic.Int64
}

func (c *countingConn) countIfLogsQuery(query string) {
	if strings.Contains(strings.ToLower(query), "from logs") {
		c.logsQueryN.Add(1)
	}
}

func (c *countingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.countIfLogsQuery(query)
	if qc, ok := c.Conn.(driver.QueryerContext); ok {
		return qc.QueryContext(ctx, query, args)
	}
	return nil, driver.ErrSkip
}

func (c *countingConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	c.countIfLogsQuery(query)
	if pc, ok := c.Conn.(driver.ConnPrepareContext); ok {
		return pc.PrepareContext(ctx, query)
	}
	return c.Conn.Prepare(query)
}

func (c *countingConn) Prepare(query string) (driver.Stmt, error) {
	c.countIfLogsQuery(query)
	return c.Conn.Prepare(query)
}

func TestGetMetadataFacets_SingleQueryRegression(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "regression.duckdb")
	a, err := NewApp(dbPath)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })

	seedLogRow(t, a, "ws1", "src1", "ERROR", "2025-01-01 00:00:00", "line 1", nil,
		`{"ip":"10.0.0.1","uuid":"u1","user_id":"usr1","host":"h1","thread":"t1","logger":"l1","status":"ok","method":"m1","email":"a@b.com","http_method":"GET","http_status":"200"}`)

	// Close the original *sql.DB and reopen the same DuckDB file through a
	// counting driver.Connector so every SQL query hitting DuckDB is observed.
	if err := a.DB.Conn.Close(); err != nil {
		t.Fatalf("close original conn: %v", err)
	}
	baseConn, err := duckdb.NewConnector(dbPath, nil)
	if err != nil {
		t.Fatalf("duckdb.NewConnector: %v", err)
	}
	t.Cleanup(func() { _ = baseConn.Close() })

	var logsQueries atomic.Int64
	wrappedDB := sql.OpenDB(&countingConnector{
		base:       baseConn,
		logsQueryN: &logsQueries,
	})
	a.DB.Conn = wrappedDB

	res, rpcErr := a.GetMetadataFacets(models.GetMetadataFacetsRequest{WorkspaceID: "ws1"})
	got := logopsAsMap(t, res, rpcErr)

	if len(got) != len(baseFacetKeys) {
		t.Fatalf("got %d facet keys, want %d", len(got), len(baseFacetKeys))
	}
	if n := logsQueries.Load(); n > 1 {
		t.Fatalf("GetMetadataFacets executed %d queries against logs for %d base keys, want at most 1", n, len(baseFacetKeys))
	} else if n == 0 {
		t.Fatalf("expected 1 query against logs, observed 0 (counting wrapper did not intercept query)")
	}
}
