package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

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
