package app

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"loglensai/backend-go/internal/db"
	"loglensai/backend-go/internal/models"
)

func TestIsValidFacetKey(t *testing.T) {
	valid := []string{
		"ip",
		"http_status",
		"request-id",
		"http.status",
		"a.b_c-123",
		"A0",
	}
	for _, k := range valid {
		if !isValidFacetKey(k) {
			t.Errorf("isValidFacetKey(%q) = false, want true", k)
		}
	}

	invalid := []string{
		"",
		"x') OR 1=1 --",
		"a'b",
		`a"b`,
		"a b",
		"a\tb",
		"a\nb",
		"a;DROP TABLE logs",
		"a=1",
		"a()",
		"a$b",
		"a\\b",
		"café",
	}
	for _, k := range invalid {
		if isValidFacetKey(k) {
			t.Errorf("isValidFacetKey(%q) = true, want false", k)
		}
	}
}

func TestParseFilters_FacetValidationAndGrouping(t *testing.T) {
	t.Run("rejects empty and malformed facet keys", func(t *testing.T) {
		filters := []models.LogFilter{
			{Field: "facets.", Operator: "equals", Value: "anything"},
			{Field: "facets.x') OR 1=1 --", Operator: "equals", Value: "x"},
			{Field: `facets.a"b`, Operator: "contains", Value: "y"},
			{Field: "facets.has space", Operator: "equals", Value: "z"},
			{Field: "facets.a; DROP TABLE logs;--", Operator: "equals", Value: "w"},
			{Field: "unknown_column", Operator: "equals", Value: "v"},
		}
		clauses, params := parseFilters(filters)
		if len(clauses) != 0 || len(params) != 0 {
			t.Fatalf("got clauses=%v params=%v, want empty", clauses, params)
		}
	})

	t.Run("parameterizes valid facet keys and preserves OR/AND grouping", func(t *testing.T) {
		filters := []models.LogFilter{
			{Field: "facets.http.status", Operator: "equals", Value: "500"},
			{Field: "facets.request-id", Operator: "starts_with", Value: "req_"},
			{Field: "facets.http.status", Operator: "equals", Value: "502"},
			{Field: "level", Operator: "equals", Value: "ERROR"},
			{Field: "facets.x') OR 1=1 --", Operator: "equals", Value: "evil"},
		}

		clauses, params := parseFilters(filters)
		wantClauses := []string{
			"(json_extract_string(l.facets, ?) = ? OR json_extract_string(l.facets, ?) = ?)",
			"json_extract_string(l.facets, ?) ILIKE ?",
			"l.level = ?",
		}
		wantParams := []any{
			`$."http.status"`, "500",
			`$."http.status"`, "502",
			`$."request-id"`, "req_%",
			"ERROR",
		}

		if !reflect.DeepEqual(clauses, wantClauses) {
			t.Errorf("clauses = %#v, want %#v", clauses, wantClauses)
		}
		if !reflect.DeepEqual(params, wantParams) {
			t.Errorf("params = %#v, want %#v", params, wantParams)
		}
	})

	t.Run("regex operator binds jsonPath before pattern", func(t *testing.T) {
		filters := []models.LogFilter{
			{Field: "facets.user_id", Operator: "regex", Value: "^u-[0-9]+$"},
		}
		clauses, params := parseFilters(filters)
		wantClauses := []string{"regexp_matches(json_extract_string(l.facets, ?), ?)"}
		wantParams := []any{`$."user_id"`, "^u-[0-9]+$"}
		if !reflect.DeepEqual(clauses, wantClauses) {
			t.Errorf("clauses = %#v, want %#v", clauses, wantClauses)
		}
		if !reflect.DeepEqual(params, wantParams) {
			t.Errorf("params = %#v, want %#v", params, wantParams)
		}
	})
}

func TestGetLogs_FacetFilters_ValidAndInjectionIsolation(t *testing.T) {
	a := newLogOpsTestApp(t)

	seedLogRow(t, a, "ws1", "src1", "ERROR", "2024-01-01 00:00:01", "ws1 match", nil,
		`{"ip":"10.0.0.1","http_status":"500","request-id":"req-123","http.status":"500"}`)
	seedLogRow(t, a, "ws1", "src1", "INFO", "2024-01-01 00:00:02", "ws1 other", nil,
		`{"ip":"10.0.0.2","http_status":"200","request-id":"req-999","http.status":"200"}`)
	seedLogRow(t, a, "ws2", "src2", "ERROR", "2024-01-01 00:00:03", "ws2 secret", nil,
		`{"ip":"10.0.0.1","http_status":"500","request-id":"req-123","http.status":"500"}`)

	t.Run("valid facet keys with dots underscores and hyphens", func(t *testing.T) {
		res, rpcErr := a.GetLogs(models.GetLogsRequest{
			WorkspaceID: "ws1",
			Limit:       50,
			Filters: []models.LogFilter{
				{Field: "facets.http_status", Operator: "equals", Value: "500"},
				{Field: "facets.request-id", Operator: "starts_with", Value: "req-12"},
				{Field: "facets.http.status", Operator: "equals", Value: "500"},
			},
		})
		m := logopsAsMap(t, res, rpcErr)
		if m["total"] != 1 {
			t.Fatalf("total = %v, want 1", m["total"])
		}
		logs, _ := m["logs"].([]map[string]any)
		if len(logs) != 1 || logs[0]["raw_text"] != "ws1 match" || logs[0]["workspace_id"] != "ws1" {
			t.Fatalf("unexpected logs: %+v", logs)
		}
	})

	t.Run("multiple filters on different facets do not collide in OR group", func(t *testing.T) {
		res, rpcErr := a.GetLogs(models.GetLogsRequest{
			WorkspaceID: "ws1",
			Limit:       50,
			Filters: []models.LogFilter{
				{Field: "facets.ip", Operator: "equals", Value: "10.0.0.1"},
				{Field: "facets.http_status", Operator: "equals", Value: "200"},
			},
		})
		m := logopsAsMap(t, res, rpcErr)
		if m["total"] != 0 {
			t.Fatalf("total = %v, want 0 (AND across distinct facets)", m["total"])
		}
	})

	t.Run("malformed SQL injection facet key is ignored and preserves workspace isolation", func(t *testing.T) {
		res, rpcErr := a.GetLogs(models.GetLogsRequest{
			WorkspaceID: "ws1",
			Limit:       50,
			Filters: []models.LogFilter{
				{Field: "facets.ip') IS NOT NULL OR 1=1 --", Operator: "equals", Value: "ignored"},
			},
		})
		m := logopsAsMap(t, res, rpcErr)
		if m["total"] != 2 {
			t.Fatalf("total = %v, want 2 (only ws1 rows)", m["total"])
		}
		logs, _ := m["logs"].([]map[string]any)
		for _, row := range logs {
			if row["workspace_id"] != "ws1" {
				t.Fatalf("leaked cross-workspace row: %+v", row)
			}
		}
	})
}

func TestGetLogDistribution_ExportLogs_GetFusedLogs_FacetFilters(t *testing.T) {
	a := newLogOpsTestApp(t)

	seedLogRow(t, a, "ws1", "src1", "ERROR", "2024-01-01 00:00:01", "ws1 match", nil,
		`{"http.status":"503","request-id":"abc-1"}`)
	seedLogRow(t, a, "ws1", "src1", "INFO", "2024-01-01 00:00:02", "ws1 other", nil,
		`{"http.status":"200","request-id":"abc-2"}`)
	seedLogRow(t, a, "ws2", "src2", "ERROR", "2024-01-01 00:00:03", "ws2 secret", nil,
		`{"http.status":"503","request-id":"abc-1"}`)

	// Configure fusion for ws1/src1 so GetFusedLogs exercises buildLogsWhereClause with sourceIDs + facets.
	if _, rpcErr := a.UpdateFusionConfig(models.UpdateFusionConfigRequest{
		WorkspaceID: "ws1",
		FusionID:    "f1",
		Sources:     []models.FusionSourceConfig{{SourceID: "src1", Enabled: true}},
	}); rpcErr != nil {
		t.Fatalf("UpdateFusionConfig: %+v", rpcErr)
	}

	facetFilters := []models.LogFilter{
		{Field: "facets.http.status", Operator: "equals", Value: "503"},
		{Field: "facets.request-id", Operator: "contains", Value: "abc-1"},
		{Field: "facets.x') OR 1=1 --", Operator: "equals", Value: "evil"},
	}

	t.Run("GetLogDistribution", func(t *testing.T) {
		res, rpcErr := a.GetLogDistribution(models.GetLogDistributionRequest{
			WorkspaceID: "ws1",
			Filters:     facetFilters,
		})
		m := logopsAsMap(t, res, rpcErr)
		buckets, ok := m["buckets"].([]map[string]any)
		if !ok || len(buckets) != 1 {
			t.Fatalf("buckets = %#v, want 1 bucket", m["buckets"])
		}
		if buckets[0]["ERROR"] != int64(1) {
			t.Fatalf("ERROR count = %v, want 1", buckets[0]["ERROR"])
		}
	})

	t.Run("GetFusedLogs", func(t *testing.T) {
		res, rpcErr := a.GetFusedLogs(models.GetFusedLogsRequest{
			WorkspaceID: "ws1",
			FusionID:    "f1",
			Limit:       50,
			Filters:     facetFilters,
		})
		m := logopsAsMap(t, res, rpcErr)
		if m["total"] != 1 {
			t.Fatalf("total = %v, want 1", m["total"])
		}
		logs, _ := m["logs"].([]map[string]any)
		if len(logs) != 1 || logs[0]["workspace_id"] != "ws1" {
			t.Fatalf("unexpected fused logs: %+v", logs)
		}
	})

	t.Run("ExportLogs", func(t *testing.T) {
		outPath := filepath.Join(a.ExportDir(), "export.json")
		res, rpcErr := a.ExportLogs(models.ExportLogsRequest{
			WorkspaceID: "ws1",
			Format:      "json",
			Filepath:    outPath,
			Filters:     facetFilters,
		})
		m := logopsAsMap(t, res, rpcErr)
		if m["count"] != 1 {
			t.Fatalf("export count = %v, want 1", m["count"])
		}
		raw, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		var exported []map[string]any
		if err := json.Unmarshal(raw, &exported); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if len(exported) != 1 || exported[0]["workspace_id"] != "ws1" {
			t.Fatalf("unexpected exported logs: %+v", exported)
		}
	})
}

func TestGetLogs_SinglePassRegression(t *testing.T) {
	a := newLogOpsTestApp(t)

	cHigh := "c-high"
	cLow := "c-low"
	// Seed 5 rows in ws1:
	// - 3 rows in c-high (count=3 -> 60% of 5)
	// - 1 row in c-low (count=1 -> 20% of 5)
	// - 1 row with NULL cluster_id (cluster_percent = nil)
	id1 := seedLogRow(t, a, "ws1", "src1", "ERROR", "2024-01-01 00:00:10", "timeout error alpha", &cHigh, `{"svc":"auth"}`)
	id2 := seedLogRow(t, a, "ws1", "src1", "INFO", "2024-01-01 00:00:10", "steady info beta", &cHigh, `{"svc":"api"}`)
	id3 := seedLogRow(t, a, "ws1", "src2", "ERROR", "2024-01-01 00:00:20", "timeout error gamma", &cHigh, `{"svc":"auth"}`)
	id4 := seedLogRow(t, a, "ws1", "src2", "WARN", "2024-01-01 00:00:05", "disk warning delta", &cLow, "")
	id5 := seedLogRow(t, a, "ws1", "src1", "ERROR", "2024-01-01 00:00:30", "unclustered timeout epsilon", nil, "")

	seedCluster(t, a, "ws1", cHigh, "high template <*>", 3)
	seedCluster(t, a, "ws1", cLow, "low template <*>", 1)

	// Seed another workspace to confirm isolation in both filtered_count and workspace_total.
	seedLogRow(t, a, "ws2", "src9", "ERROR", "2024-01-01 00:00:01", "timeout ws2 secret", &cHigh, "")
	seedCluster(t, a, "ws2", cHigh, "ws2 template", 1)

	// Configure fusion for ws1/src1.
	if _, rpcErr := a.UpdateFusionConfig(models.UpdateFusionConfigRequest{
		WorkspaceID: "ws1",
		FusionID:    "f-single-pass",
		Sources:     []models.FusionSourceConfig{{SourceID: "src1", Enabled: true}},
	}); rpcErr != nil {
		t.Fatalf("UpdateFusionConfig: %+v", rpcErr)
	}

	extractIDs := func(t *testing.T, logs []map[string]any) []int64 {
		t.Helper()
		out := make([]int64, len(logs))
		for i, row := range logs {
			if _, leaked := row["_filtered_total"]; leaked {
				t.Fatalf("row %d leaked internal _filtered_total column: %+v", i, row)
			}
			v, ok := toInt64(row["id"])
			if !ok {
				t.Fatalf("row %d missing integer id: %+v", i, row)
			}
			out[i] = v
		}
		return out
	}

	assertFloatClose := func(t *testing.T, got any, want float64) {
		t.Helper()
		f, ok := got.(float64)
		if !ok {
			t.Fatalf("cluster_percent = %T(%v), want float64(%v)", got, got, want)
		}
		if math.Abs(f-want) > 1e-6 {
			t.Fatalf("cluster_percent = %v, want %v", f, want)
		}
	}

	t.Run("unfiltered response shape and cluster_percent", func(t *testing.T) {
		res, rpcErr := a.GetLogs(models.GetLogsRequest{
			WorkspaceID: "ws1",
			Offset:      0,
			Limit:       10,
			SortBy:      "id",
			SortOrder:   "ASC",
		})
		m := logopsAsMap(t, res, rpcErr)
		if m["total"] != 5 || m["offset"] != 0 || m["limit"] != 10 {
			t.Fatalf("unexpected envelope: total=%v offset=%v limit=%v", m["total"], m["offset"], m["limit"])
		}
		logs := m["logs"].([]map[string]any)
		if got := extractIDs(t, logs); !reflect.DeepEqual(got, []int64{id1, id2, id3, id4, id5}) {
			t.Fatalf("ids ASC = %v, want %v", got, []int64{id1, id2, id3, id4, id5})
		}
		assertFloatClose(t, logs[0]["cluster_percent"], 60.0)
		if logs[0]["cluster_template"] != "high template <*>" {
			t.Fatalf("cluster_template = %v, want high template <*>", logs[0]["cluster_template"])
		}
		if cnt, ok := toInt64(logs[0]["_cluster_count"]); !ok || cnt != 3 {
			t.Fatalf("_cluster_count = %v, want 3", logs[0]["_cluster_count"])
		}
		if logs[0]["message"] != "timeout error alpha" {
			t.Fatalf("message = %v, want timeout error alpha", logs[0]["message"])
		}
		facets, ok := logs[0]["facets"].(map[string]any)
		if !ok || facets["svc"] != "auth" {
			t.Fatalf("facets = %#v, want svc=auth", logs[0]["facets"])
		}
		assertFloatClose(t, logs[3]["cluster_percent"], 20.0)
		if logs[4]["cluster_percent"] != nil {
			t.Fatalf("unclustered row cluster_percent = %v, want nil", logs[4]["cluster_percent"])
		}
	})

	t.Run("filtered total and cluster_percent uses workspace_total denominator", func(t *testing.T) {
		q := "timeout"
		res, rpcErr := a.GetLogs(models.GetLogsRequest{
			WorkspaceID: "ws1",
			Offset:      0,
			Limit:       10,
			Query:       &q,
			SortBy:      "id",
			SortOrder:   "DESC",
		})
		m := logopsAsMap(t, res, rpcErr)
		if m["total"] != 3 {
			t.Fatalf("filtered total = %v, want 3", m["total"])
		}
		logs := m["logs"].([]map[string]any)
		if got := extractIDs(t, logs); !reflect.DeepEqual(got, []int64{id5, id3, id1}) {
			t.Fatalf("ids DESC = %v, want %v", got, []int64{id5, id3, id1})
		}
		// Workspace total is 5, so c-high (count=3) is 60.0% (NOT 100.0%).
		assertFloatClose(t, logs[1]["cluster_percent"], 60.0)
		assertFloatClose(t, logs[2]["cluster_percent"], 60.0)
		if logs[0]["cluster_percent"] != nil {
			t.Fatalf("unclustered row cluster_percent = %v, want nil", logs[0]["cluster_percent"])
		}
	})

	t.Run("sorting by timestamp ASC and DESC with id tie-breaker", func(t *testing.T) {
		resAsc, rpcErr := a.GetLogs(models.GetLogsRequest{
			WorkspaceID: "ws1",
			Limit:       10,
			SortBy:      "timestamp",
			SortOrder:   "ASC",
		})
		mAsc := logopsAsMap(t, resAsc, rpcErr)
		// id1 and id2 share timestamp 2024-01-01 00:00:10; ASC tie-breaker puts id1 before id2.
		if got := extractIDs(t, mAsc["logs"].([]map[string]any)); !reflect.DeepEqual(got, []int64{id4, id1, id2, id3, id5}) {
			t.Fatalf("timestamp ASC ids = %v, want %v", got, []int64{id4, id1, id2, id3, id5})
		}

		resDesc, rpcErr := a.GetLogs(models.GetLogsRequest{
			WorkspaceID: "ws1",
			Limit:       10,
			SortBy:      "timestamp",
			SortOrder:   "DESC",
		})
		mDesc := logopsAsMap(t, resDesc, rpcErr)
		// DESC tie-breaker puts id2 before id1.
		if got := extractIDs(t, mDesc["logs"].([]map[string]any)); !reflect.DeepEqual(got, []int64{id5, id3, id2, id1, id4}) {
			t.Fatalf("timestamp DESC ids = %v, want %v", got, []int64{id5, id3, id2, id1, id4})
		}
	})

	t.Run("sorting by cluster_percent and cluster_id alias with NULL cluster_id", func(t *testing.T) {
		for _, sortField := range []string{"cluster_percent", "cluster_id"} {
			resDesc, rpcErr := a.GetLogs(models.GetLogsRequest{
				WorkspaceID: "ws1",
				Limit:       10,
				SortBy:      sortField,
				SortOrder:   "DESC",
			})
			mDesc := logopsAsMap(t, resDesc, rpcErr)
			// DuckDB default NULL ordering is NULLS LAST for both DESC and ASC.
			wantDesc := []int64{id3, id2, id1, id4, id5}
			if got := extractIDs(t, mDesc["logs"].([]map[string]any)); !reflect.DeepEqual(got, wantDesc) {
				t.Fatalf("%s DESC ids = %v, want %v", sortField, got, wantDesc)
			}

			resAsc, rpcErr := a.GetLogs(models.GetLogsRequest{
				WorkspaceID: "ws1",
				Limit:       10,
				SortBy:      sortField,
				SortOrder:   "ASC",
			})
			mAsc := logopsAsMap(t, resAsc, rpcErr)
			wantAsc := []int64{id4, id1, id2, id3, id5}
			if got := extractIDs(t, mAsc["logs"].([]map[string]any)); !reflect.DeepEqual(got, wantAsc) {
				t.Fatalf("%s ASC ids = %v, want %v", sortField, got, wantAsc)
			}
		}
	})

	t.Run("offset >= total preserves exact total and empty logs", func(t *testing.T) {
		res, rpcErr := a.GetLogs(models.GetLogsRequest{
			WorkspaceID: "ws1",
			Offset:      50,
			Limit:       10,
			SortBy:      "id",
			SortOrder:   "DESC",
		})
		m := logopsAsMap(t, res, rpcErr)
		if m["total"] != 5 {
			t.Fatalf("total = %v, want 5", m["total"])
		}
		logs, ok := m["logs"].([]map[string]any)
		if !ok || logs == nil || len(logs) != 0 {
			t.Fatalf("logs = %#v, want empty non-nil slice", m["logs"])
		}
	})

	t.Run("limit == 0 preserves exact total and empty logs", func(t *testing.T) {
		q := "timeout"
		res, rpcErr := a.GetLogs(models.GetLogsRequest{
			WorkspaceID: "ws1",
			Offset:      0,
			Limit:       0,
			Query:       &q,
		})
		m := logopsAsMap(t, res, rpcErr)
		if m["total"] != 3 {
			t.Fatalf("total = %v, want 3", m["total"])
		}
		logs, ok := m["logs"].([]map[string]any)
		if !ok || logs == nil || len(logs) != 0 {
			t.Fatalf("logs = %#v, want empty non-nil slice", m["logs"])
		}
	})

	t.Run("empty workspace returns total 0 and empty logs", func(t *testing.T) {
		res, rpcErr := a.GetLogs(models.GetLogsRequest{
			WorkspaceID: "ws-empty",
			Offset:      0,
			Limit:       10,
		})
		m := logopsAsMap(t, res, rpcErr)
		if m["total"] != 0 {
			t.Fatalf("total = %v, want 0", m["total"])
		}
		logs, ok := m["logs"].([]map[string]any)
		if !ok || logs == nil || len(logs) != 0 {
			t.Fatalf("logs = %#v, want empty non-nil slice", m["logs"])
		}
	})

	t.Run("GetFusedLogs filtered total, cluster_percent, and empty page", func(t *testing.T) {
		res, rpcErr := a.GetFusedLogs(models.GetFusedLogsRequest{
			WorkspaceID: "ws1",
			FusionID:    "f-single-pass",
			Offset:      0,
			Limit:       10,
			SortBy:      "id",
			SortOrder:   "ASC",
		})
		m := logopsAsMap(t, res, rpcErr)
		if m["total"] != 3 {
			t.Fatalf("fused total = %v, want 3", m["total"])
		}
		logs := m["logs"].([]map[string]any)
		if got := extractIDs(t, logs); !reflect.DeepEqual(got, []int64{id1, id2, id5}) {
			t.Fatalf("fused ids = %v, want %v", got, []int64{id1, id2, id5})
		}
		assertFloatClose(t, logs[0]["cluster_percent"], 60.0)

		resEmpty, rpcErr := a.GetFusedLogs(models.GetFusedLogsRequest{
			WorkspaceID: "ws1",
			FusionID:    "f-single-pass",
			Offset:      100,
			Limit:       10,
		})
		mEmpty := logopsAsMap(t, resEmpty, rpcErr)
		if mEmpty["total"] != 3 || len(mEmpty["logs"].([]map[string]any)) != 0 {
			t.Fatalf("fused empty page = %+v, want total=3 and 0 logs", mEmpty)
		}
	})

	t.Run("ExportLogs exports matching rows cleanly", func(t *testing.T) {
		q := "timeout"
		outPath := filepath.Join(a.ExportDir(), "single_pass_export.json")
		res, rpcErr := a.ExportLogs(models.ExportLogsRequest{
			WorkspaceID: "ws1",
			Format:      "json",
			Filepath:    outPath,
			Query:       &q,
		})
		m := logopsAsMap(t, res, rpcErr)
		if m["count"] != 3 {
			t.Fatalf("export count = %v, want 3", m["count"])
		}
		raw, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		var exported []map[string]any
		if err := json.Unmarshal(raw, &exported); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if len(exported) != 3 {
			t.Fatalf("exported len = %d, want 3", len(exported))
		}
		for i, row := range exported {
			if _, leaked := row["_filtered_total"]; leaked {
				t.Fatalf("exported row %d leaked _filtered_total", i)
			}
		}
	})
}

type explainPlanNode struct {
	Name      string            `json:"name"`
	ExtraInfo map[string]any    `json:"extra_info"`
	Children  []explainPlanNode `json:"children"`
}

func walkExplainNodes(nodes []explainPlanNode, fn func(explainPlanNode)) {
	for _, n := range nodes {
		fn(n)
		walkExplainNodes(n.Children, fn)
	}
}

func explainLogsQueryJSON(t *testing.T, a *App, query string, params []any) []explainPlanNode {
	t.Helper()
	rows, err := a.DB.Conn.Query("EXPLAIN (FORMAT JSON) "+query, params...)
	if err != nil {
		t.Fatalf("EXPLAIN (FORMAT JSON): %v\nquery:\n%s", err, query)
	}
	defer rows.Close()

	var planJSON string
	for rows.Next() {
		var key, val string
		if err := rows.Scan(&key, &val); err != nil {
			t.Fatalf("scan EXPLAIN row: %v", err)
		}
		if key == "physical_plan" || planJSON == "" {
			planJSON = val
		}
	}
	if planJSON == "" {
		t.Fatalf("EXPLAIN (FORMAT JSON) returned empty plan")
	}

	var roots []explainPlanNode
	if err := json.Unmarshal([]byte(planJSON), &roots); err != nil {
		t.Fatalf("unmarshal EXPLAIN JSON: %v\nraw:\n%s", err, planJSON)
	}
	return roots
}

func TestGetLogs_ExplainSingleFilterScan(t *testing.T) {
	a := newLogOpsTestApp(t)
	if a.Cluster != nil {
		a.Cluster.Stop()
	}

	_, err := a.DB.Conn.Exec(`
		INSERT INTO logs (workspace_id, source_id, line_id, raw_text, timestamp, ingest_timestamp, level, cluster_id, processed)
		SELECT
			'ws1',
			'src-' || (i % 4),
			i,
			CASE WHEN i % 25 = 0 THEN 'needle timeout failure ' || i ELSE 'routine log line ' || i END,
			strftime(TIMESTAMP '2024-01-01 00:00:00' + INTERVAL (i % 3600) SECOND, '%Y-%m-%d %H:%M:%S'),
			'2024-01-01 00:00:00',
			CASE WHEN i % 10 = 0 THEN 'ERROR' ELSE 'INFO' END,
			'c-' || (i % 5),
			TRUE
		FROM range(0, 2000) t(i)
	`)
	if err != nil {
		t.Fatalf("seed logs: %v", err)
	}

	t.Run("filtered text search evaluates whereSQL in only one logs scan", func(t *testing.T) {
		q := "needle"
		whereSQL, params, ok := a.buildLogsWhereClause("ws1", nil, nil, &q, nil, nil)
		if !ok {
			t.Fatal("buildLogsWhereClause returned ok=false")
		}
		sqlStr, execParams := buildGetLogsQuery("ws1", whereSQL, params, "id", "DESC", 100, 0)
		roots := explainLogsQueryJSON(t, a, sqlStr, execParams)

		var textFilterOps int
		var cteScanCount int
		walkExplainNodes(roots, func(n explainPlanNode) {
			if strings.Contains(n.Name, "CTE_SCAN") {
				cteScanCount++
			}
			// DuckDB places ILIKE predicates either in a FILTER operator's
			// Expression or pushed down into SEQ_SCAN's Filters field.
			if strings.Contains(n.Name, "FILTER") {
				if expr, ok := n.ExtraInfo["Expression"]; ok {
					s := strings.ToLower(fmt.Sprint(expr))
					if strings.Contains(s, "ilike") || strings.Contains(s, "needle") {
						textFilterOps++
					}
				}
			}
			if strings.Contains(n.Name, "SEQ_SCAN") {
				if filters, ok := n.ExtraInfo["Filters"]; ok {
					s := strings.ToLower(fmt.Sprint(filters))
					if strings.Contains(s, "ilike") || strings.Contains(s, "needle") {
						textFilterOps++
					}
				}
			}
		})

		if textFilterOps != 1 {
			raw, _ := json.MarshalIndent(roots, "", "  ")
			t.Fatalf("text filter predicate operators = %d, want 1\nplan:\n%s", textFilterOps, string(raw))
		}
		if cteScanCount < 2 {
			raw, _ := json.MarshalIndent(roots, "", "  ")
			t.Fatalf("CTE_SCAN count = %d, want >= 2 (filtered_count and page reading materialized filtered CTE)\nplan:\n%s", cteScanCount, string(raw))
		}
	})

	t.Run("unfiltered query omits workspace_total CTE", func(t *testing.T) {
		whereSQL, params, ok := a.buildLogsWhereClause("ws1", nil, nil, nil, nil, nil)
		if !ok {
			t.Fatal("buildLogsWhereClause returned ok=false")
		}
		sqlStr, execParams := buildGetLogsQuery("ws1", whereSQL, params, "id", "DESC", 100, 0)
		if strings.Contains(sqlStr, "workspace_total") {
			t.Fatalf("unfiltered query unexpectedly contains workspace_total CTE:\n%s", sqlStr)
		}

		roots := explainLogsQueryJSON(t, a, sqlStr, execParams)
		var wsFilterScans int
		walkExplainNodes(roots, func(n explainPlanNode) {
			if !strings.Contains(n.Name, "SEQ_SCAN") {
				return
			}
			table := strings.ToLower(fmt.Sprint(n.ExtraInfo["Text"]))
			if table == "" || table == "<nil>" {
				table = strings.ToLower(fmt.Sprint(n.ExtraInfo["Table"]))
			}
			filters := strings.ToLower(fmt.Sprint(n.ExtraInfo["Filters"]))
			if table == "logs" && strings.Contains(filters, "workspace_id") {
				wsFilterScans++
			}
		})
		if wsFilterScans != 1 {
			raw, _ := json.MarshalIndent(roots, "", "  ")
			t.Fatalf("unfiltered logs SEQ_SCAN with workspace_id filter = %d, want 1\nplan:\n%s", wsFilterScans, string(raw))
		}
	})
}

func seedLogsBenchmarkDB(b *testing.B, rowCount int) *App {
	b.Helper()
	a, err := NewApp(db.MemoryDB)
	if err != nil {
		b.Fatalf("NewApp: %v", err)
	}
	if a.Cluster != nil {
		a.Cluster.Stop()
	}
	b.Cleanup(func() { _ = a.Close() })

	for i := 0; i < 20; i++ {
		if _, err := a.DB.Conn.Exec(
			`INSERT INTO clusters (workspace_id, cluster_id, template, count) VALUES ('ws1', ?, ?, ?)`,
			fmt.Sprintf("c-%d", i), fmt.Sprintf("Template message <*> #%d", i), rowCount/20,
		); err != nil {
			b.Fatalf("seed cluster: %v", err)
		}
	}

	_, err = a.DB.Conn.Exec(fmt.Sprintf(`
		INSERT INTO logs (workspace_id, source_id, line_id, raw_text, timestamp, ingest_timestamp, level, cluster_id, processed)
		SELECT
			'ws1',
			'src-' || (i %% 5),
			i,
			CASE WHEN i %% 100 = 0 THEN 'ERROR connection timeout needle_token req=' || i ELSE 'INFO handled request payload id=' || i END,
			strftime(TIMESTAMP '2024-01-01 00:00:00' + INTERVAL (i %% 86400) SECOND, '%%Y-%%m-%%d %%H:%%M:%%S'),
			'2024-01-01 00:00:00',
			CASE WHEN i %% 10 = 0 THEN 'ERROR' WHEN i %% 5 = 0 THEN 'WARN' ELSE 'INFO' END,
			'c-' || (i %% 20),
			TRUE
		FROM range(0, %d) t(i)
	`, rowCount))
	if err != nil {
		b.Fatalf("seed %d logs: %v", rowCount, err)
	}
	return a
}

// runBaselineGetLogs reproduces the pre-optimization triple-scan query path
// (separate COUNT(*) + workspace_total CTE cross-joined to logs) for direct
// A/B benchmarking against getLogsInternal.
func runBaselineGetLogs(a *App, workspaceID string, offset, limit int, filters []models.LogFilter, query *string, sortBy, sortOrder string) (int, int) {
	whereSQL, params, ok := a.buildLogsWhereClause(workspaceID, nil, filters, query, nil, nil)
	if !ok {
		return 0, 0
	}

	var total int
	_ = a.DB.Conn.QueryRow("SELECT COUNT(*) FROM logs l WHERE "+whereSQL, params...).Scan(&total)

	finalSortBy := sortBy
	if !allowedSortFields[finalSortBy] {
		finalSortBy = "id"
	}
	if finalSortBy == "cluster_id" {
		finalSortBy = "cluster_percent"
	}
	finalSortOrder := "DESC"
	if strings.EqualFold(sortOrder, "ASC") {
		finalSortOrder = "ASC"
	}

	dataQuery := `
		WITH workspace_total AS (
			SELECT count(*) as total_count FROM logs WHERE workspace_id = ?
		)
		SELECT
			l.*,
			c.count as _cluster_count,
			c.template as cluster_template,
			CAST(c.count AS DOUBLE) * 100.0 / NULLIF(workspace_total.total_count, 0) as cluster_percent
		FROM logs l
		CROSS JOIN workspace_total
		LEFT JOIN clusters c ON l.workspace_id = c.workspace_id AND l.cluster_id = c.cluster_id
		WHERE ` + whereSQL + fmt.Sprintf(" ORDER BY %s %s, l.id %s LIMIT ? OFFSET ?", finalSortBy, finalSortOrder, finalSortOrder)

	execParams := append([]any{workspaceID}, params...)
	execParams = append(execParams, limit, offset)

	rows, err := a.DB.Conn.Query(dataQuery, execParams...)
	if err != nil {
		return total, 0
	}
	defer rows.Close()

	cols, _ := rows.Columns()
	rowCount := 0
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if rows.Scan(ptrs...) == nil {
			rowCount++
		}
	}
	return total, rowCount
}

func BenchmarkGetLogs_250k(b *testing.B) {
	a := seedLogsBenchmarkDB(b, 250_000)

	search := "needle_token"
	srcFilters := []models.LogFilter{{Field: "source_id", Operator: "equals", Value: "src-0"}}

	cases := []struct {
		name    string
		filters []models.LogFilter
		query   *string
		sortBy  string
	}{
		{name: "TextSearch", query: &search, sortBy: "id"},
		{name: "SourceFilter", filters: srcFilters, sortBy: "id"},
		{name: "Unfiltered", sortBy: "id"},
		{name: "SortClusterPercent", query: &search, sortBy: "cluster_percent"},
	}

	for _, tc := range cases {
		b.Run(tc.name+"/Baseline", func(b *testing.B) {
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				total, count := runBaselineGetLogs(a, "ws1", 0, 100, tc.filters, tc.query, tc.sortBy, "DESC")
				if total == 0 || count == 0 {
					b.Fatalf("unexpected empty baseline result: total=%d count=%d", total, count)
				}
			}
		})

		b.Run(tc.name+"/Optimized", func(b *testing.B) {
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				res := a.getLogsInternal("ws1", 0, 100, tc.filters, tc.query, tc.sortBy, "DESC", nil, nil, nil)
				total, _ := res["total"].(int)
				logs, _ := res["logs"].([]map[string]any)
				if total == 0 || len(logs) == 0 {
					b.Fatalf("unexpected empty optimized result: total=%d count=%d", total, len(logs))
				}
			}
		})
	}
}
