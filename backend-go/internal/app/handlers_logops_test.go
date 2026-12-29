package app

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"loglensai/backend-go/internal/models"
)

// newLogOpsTestApp constructs a real *App backed by a temp-file DuckDB
// database (not db.MemoryDB) so a.dataDir resolves to an isolated per-test
// temp directory rather than app.go's relative "data" fallback (which would
// otherwise create stray files relative to the test binary's working
// directory) -- required for LogTrace (writes under a sibling "logs/" dir)
// and GetSampleLines (needs real .log/.index files under "storage/").
func newLogOpsTestApp(t *testing.T) *App {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.duckdb")
	a, err := NewApp(dbPath)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func logopsAsMap(t *testing.T, res any, rpcErr *models.RPCError) map[string]any {
	t.Helper()
	if rpcErr != nil {
		t.Fatalf("unexpected RPC error: %+v", rpcErr)
	}
	m, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("result is %T, want map[string]any: %+v", res, res)
	}
	return m
}

// seedLogRow inserts one row directly into `logs`, returning its assigned
// id. processed=TRUE keeps the async clustering.Worker from touching these
// rows mid-test.
func seedLogRow(t *testing.T, a *App, ws, src, level, ts, raw string, clusterID *string, facetsJSON string) int64 {
	t.Helper()
	var facetsArg any
	if facetsJSON != "" {
		facetsArg = facetsJSON
	}
	var id int64
	err := a.DB.Conn.QueryRow(`
		INSERT INTO logs (workspace_id, source_id, line_id, raw_text, timestamp, ingest_timestamp, level, cluster_id, has_comment, comment, facets, processed)
		VALUES (?, ?, 0, ?, ?, ?, ?, ?, FALSE, NULL, CAST(? AS JSON), TRUE)
		RETURNING id
	`, ws, src, raw, ts, ts, level, clusterID, facetsArg).Scan(&id)
	if err != nil {
		t.Fatalf("seedLogRow: %v", err)
	}
	return id
}

func seedCluster(t *testing.T, a *App, ws, clusterID, template string, count int) {
	t.Helper()
	if _, err := a.DB.Conn.Exec(`INSERT INTO clusters (workspace_id, cluster_id, template, count) VALUES (?, ?, ?, ?)`,
		ws, clusterID, template, count); err != nil {
		t.Fatalf("seedCluster: %v", err)
	}
}

// --- delete_logs ---

func TestDeleteLogs_SourceScoped_RebuildsClusterCacheFromSurvivors(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "ws1"
	cA, cB := "cA1", "cB1"

	seedLogRow(t, a, ws, "srcA", "INFO", "2024-01-01 00:00:00", "line a", &cA, "")
	seedLogRow(t, a, ws, "srcB", "INFO", "2024-01-01 00:00:01", "line b", &cB, "")
	seedCluster(t, a, ws, cA, "real template A", 1)
	seedCluster(t, a, ws, cB, "real template B", 1)

	res, rpcErr := a.DeleteLogs(models.DeleteLogsRequest{WorkspaceID: ws, SourceID: strPtr("srcA")})
	m := logopsAsMap(t, res, rpcErr)
	if m["status"] != "success" {
		t.Fatalf("status = %v", m["status"])
	}

	var count int
	if err := a.DB.Conn.QueryRow(`SELECT COUNT(*) FROM logs WHERE workspace_id = ? AND source_id = 'srcA'`, ws).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("srcA logs remaining = %d, want 0", count)
	}
	if err := a.DB.Conn.QueryRow(`SELECT COUNT(*) FROM logs WHERE workspace_id = ? AND source_id = 'srcB'`, ws).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("srcB logs remaining = %d, want 1", count)
	}

	// Cluster cache must be rebuilt from surviving rows only, with the
	// placeholder "Pattern <id>" template -- matching db.py's delete_logs
	// exactly (a real, pre-existing loss of the original template text).
	rows, err := a.DB.Conn.Query(`SELECT cluster_id, template FROM clusters WHERE workspace_id = ?`, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]string{}
	for rows.Next() {
		var cid, tmpl string
		if err := rows.Scan(&cid, &tmpl); err != nil {
			t.Fatal(err)
		}
		seen[cid] = tmpl
	}
	if len(seen) != 1 {
		t.Fatalf("clusters after delete = %v, want exactly {%q: ...}", seen, cB)
	}
	if seen[cB] != "Pattern "+cB {
		t.Errorf("cluster %s template = %q, want %q", cB, seen[cB], "Pattern "+cB)
	}
}

func TestDeleteLogs_WorkspaceScoped_WipesEverything(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "ws2"
	c := "c1"
	seedLogRow(t, a, ws, "src", "INFO", "2024-01-01 00:00:00", "line", &c, "")
	seedCluster(t, a, ws, c, "template", 1)

	res, rpcErr := a.DeleteLogs(models.DeleteLogsRequest{WorkspaceID: ws})
	m := logopsAsMap(t, res, rpcErr)
	if m["status"] != "success" {
		t.Fatalf("status = %v", m["status"])
	}

	var logCount, clusterCount int
	_ = a.DB.Conn.QueryRow(`SELECT COUNT(*) FROM logs WHERE workspace_id = ?`, ws).Scan(&logCount)
	_ = a.DB.Conn.QueryRow(`SELECT COUNT(*) FROM clusters WHERE workspace_id = ?`, ws).Scan(&clusterCount)
	if logCount != 0 || clusterCount != 0 {
		t.Errorf("logCount=%d clusterCount=%d, want 0/0", logCount, clusterCount)
	}
}

// --- export_logs ---

func TestExportLogs_CSV(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "export-ws"
	c := "c1"
	seedLogRow(t, a, ws, "src1", "INFO", "2024-01-01 00:00:00", "hello world", &c, `{"ip":"1.2.3.4"}`)
	seedCluster(t, a, ws, c, "hello *", 1)

	out := filepath.Join(a.ExportDir(), "export.csv")
	res, rpcErr := a.ExportLogs(models.ExportLogsRequest{WorkspaceID: ws, Filepath: out, Format: "csv"})
	m := logopsAsMap(t, res, rpcErr)
	if m["status"] != "ok" {
		t.Fatalf("status = %v", m["status"])
	}
	if m["count"] != 1 {
		t.Fatalf("count = %v, want 1", m["count"])
	}

	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := csv.NewReader(f)
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("reading csv: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("csv records = %d, want 2 (header + 1 row)", len(records))
	}
	header := records[0]
	for _, forbidden := range header {
		if strings.HasPrefix(forbidden, "_") {
			t.Errorf("header contains internal column %q", forbidden)
		}
	}
	idxOf := func(col string) int {
		for i, h := range header {
			if h == col {
				return i
			}
		}
		t.Fatalf("column %q missing from header %v", col, header)
		return -1
	}
	row := records[1]
	if row[idxOf("raw_text")] != "hello world" {
		t.Errorf("raw_text = %q", row[idxOf("raw_text")])
	}
	if row[idxOf("level")] != "INFO" {
		t.Errorf("level = %q", row[idxOf("level")])
	}
	if row[idxOf("has_comment")] != "False" {
		t.Errorf("has_comment = %q, want Python-style %q", row[idxOf("has_comment")], "False")
	}
}

func TestExportLogs_CSV_Empty(t *testing.T) {
	a := newLogOpsTestApp(t)
	out := filepath.Join(a.ExportDir(), "empty.csv")
	res, rpcErr := a.ExportLogs(models.ExportLogsRequest{WorkspaceID: "no-such-ws", Filepath: out, Format: "csv"})
	m := logopsAsMap(t, res, rpcErr)
	if m["count"] != 0 {
		t.Fatalf("count = %v, want 0", m["count"])
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 0 {
		t.Errorf("empty export file has %d bytes, want 0", len(b))
	}
}

func TestExportLogs_JSON(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "export-json-ws"
	seedLogRow(t, a, ws, "src1", "ERROR", "2024-01-01 00:00:00", "boom", nil, "")

	out := filepath.Join(a.ExportDir(), "export.json")
	res, rpcErr := a.ExportLogs(models.ExportLogsRequest{WorkspaceID: ws, Filepath: out, Format: "json"})
	m := logopsAsMap(t, res, rpcErr)
	if m["count"] != 1 {
		t.Fatalf("count = %v", m["count"])
	}

	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("invalid JSON export: %v", err)
	}
	if len(decoded) != 1 {
		t.Fatalf("decoded len = %d, want 1", len(decoded))
	}
	if decoded[0]["raw_text"] != "boom" {
		t.Errorf("raw_text = %v", decoded[0]["raw_text"])
	}
}

func TestExportLogs_PathValidationAndConfinement(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "export-sec-ws"
	seedLogRow(t, a, ws, "src1", "ERROR", "2024-01-01 00:00:00", "secret log", nil, "")

	if err := os.MkdirAll(a.ExportDir(), 0o750); err != nil {
		t.Fatalf("MkdirAll exportDir: %v", err)
	}
	outsideDir := t.TempDir()

	// Create a symlink inside ExportDir pointing outside ExportDir.
	symlinkDir := filepath.Join(a.ExportDir(), "escape-dir")
	if err := os.Symlink(outsideDir, symlinkDir); err != nil {
		t.Fatalf("Symlink dir: %v", err)
	}

	// Create a target file symlink inside ExportDir pointing to an outside file.
	outsideTarget := filepath.Join(outsideDir, "victim.json")
	if err := os.WriteFile(outsideTarget, []byte("original-content"), 0o600); err != nil {
		t.Fatalf("WriteFile victim: %v", err)
	}
	symlinkFile := filepath.Join(a.ExportDir(), "link.json")
	if err := os.Symlink(outsideTarget, symlinkFile); err != nil {
		t.Fatalf("Symlink file: %v", err)
	}

	cases := []struct {
		name     string
		filepath string
		format   string
	}{
		{name: "empty_path", filepath: "", format: "csv"},
		{name: "whitespace_path", filepath: "   ", format: "csv"},
		{name: "nul_byte", filepath: filepath.Join(a.ExportDir(), "bad\x00.csv"), format: "csv"},
		{name: "outside_allowed_dir", filepath: filepath.Join(outsideDir, "outside.json"), format: "json"},
		{name: "relative_parent_traversal", filepath: "../outside.csv", format: "csv"},
		{name: "nested_parent_traversal", filepath: filepath.Join(a.ExportDir(), "..", "escape.csv"), format: "csv"},
		{name: "windows_parent_traversal", filepath: `..\outside.csv`, format: "csv"},
		{name: "symlink_parent_escape", filepath: filepath.Join(symlinkDir, "escaped.json"), format: "json"},
		{name: "symlink_target_file", filepath: symlinkFile, format: "json"},
		{name: "disallowed_extension_txt", filepath: filepath.Join(a.ExportDir(), "out.txt"), format: "csv"},
		{name: "disallowed_extension_sh", filepath: filepath.Join(a.ExportDir(), "out.sh"), format: "json"},
		{name: "no_extension", filepath: filepath.Join(a.ExportDir(), "out"), format: "csv"},
		{name: "extension_mismatch_csv_json", filepath: filepath.Join(a.ExportDir(), "out.json"), format: "csv"},
		{name: "extension_mismatch_json_csv", filepath: filepath.Join(a.ExportDir(), "out.csv"), format: "json"},
		{name: "unsupported_format", filepath: filepath.Join(a.ExportDir(), "out.xml"), format: "xml"},
		{name: "missing_nested_parent_dir", filepath: filepath.Join(a.ExportDir(), "does-not-exist", "nested.csv"), format: "csv"},
		{name: "trailing_slash", filepath: filepath.Join(a.ExportDir(), "out.csv") + "/", format: "csv"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, rpcErr := a.ExportLogs(models.ExportLogsRequest{
				WorkspaceID: ws,
				Filepath:    tc.filepath,
				Format:      tc.format,
			})
			if rpcErr == nil {
				t.Fatalf("expected error for %s (%q), got nil", tc.name, tc.filepath)
			}
			if rpcErr.Code != errInvalidParams {
				t.Errorf("error code = %d, want %d (%s)", rpcErr.Code, errInvalidParams, rpcErr.Message)
			}
		})
	}

	// Verify none of the rejected attempts created outside files or nested dirs or modified victim.
	if _, err := os.Stat(filepath.Join(outsideDir, "outside.json")); !os.IsNotExist(err) {
		t.Errorf("outside.json should not have been created")
	}
	if _, err := os.Stat(filepath.Join(outsideDir, "escaped.json")); !os.IsNotExist(err) {
		t.Errorf("escaped.json should not have been created via symlinked parent")
	}
	if _, err := os.Stat(filepath.Join(a.ExportDir(), "does-not-exist")); !os.IsNotExist(err) {
		t.Errorf("missing nested parent directory should not have been created")
	}
	victimBytes, err := os.ReadFile(outsideTarget)
	if err != nil {
		t.Fatalf("ReadFile victim: %v", err)
	}
	if string(victimBytes) != "original-content" {
		t.Errorf("victim file was modified through symlink: %q", string(victimBytes))
	}
}

func TestExportLogs_RejectsSilentOverwriteAndAllowsExplicitOverwrite(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "export-overwrite-ws"
	seedLogRow(t, a, ws, "src1", "INFO", "2024-01-01 00:00:00", "fresh log", nil, "")

	if err := os.MkdirAll(a.ExportDir(), 0o750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	existing := filepath.Join(a.ExportDir(), "existing.json")
	if err := os.WriteFile(existing, []byte("keep-me"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Default (Overwrite: false) must refuse to truncate existing file.
	_, rpcErr := a.ExportLogs(models.ExportLogsRequest{
		WorkspaceID: ws,
		Filepath:    existing,
		Format:      "json",
	})
	if rpcErr == nil || rpcErr.Code != errInvalidParams {
		t.Fatalf("expected errInvalidParams when destination exists, got %+v", rpcErr)
	}
	got, err := os.ReadFile(existing)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "keep-me" {
		t.Fatalf("existing file was truncated or modified: %q", string(got))
	}

	// Explicit Overwrite: true replaces content atomically.
	res, rpcErr := a.ExportLogs(models.ExportLogsRequest{
		WorkspaceID: ws,
		Filepath:    existing,
		Format:      "json",
		Overwrite:   true,
	})
	m := logopsAsMap(t, res, rpcErr)
	if m["count"] != 1 {
		t.Fatalf("count = %v, want 1", m["count"])
	}
	got, err = os.ReadFile(existing)
	if err != nil {
		t.Fatalf("ReadFile after overwrite: %v", err)
	}
	if !strings.Contains(string(got), "fresh log") {
		t.Errorf("overwritten export missing expected log: %q", string(got))
	}
}

func TestExportLogs_RelativeFilenameConfinedToExportDir(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "export-rel-ws"
	seedLogRow(t, a, ws, "src1", "INFO", "2024-01-01 00:00:00", "relative export", nil, "")

	res, rpcErr := a.ExportLogs(models.ExportLogsRequest{
		WorkspaceID: ws,
		Filepath:    "relative.csv",
		Format:      "csv",
	})
	m := logopsAsMap(t, res, rpcErr)
	if m["count"] != 1 {
		t.Fatalf("count = %v, want 1", m["count"])
	}
	b, err := os.ReadFile(filepath.Join(a.ExportDir(), "relative.csv"))
	if err != nil {
		t.Fatalf("ReadFile relative export: %v", err)
	}
	if !strings.Contains(string(b), "relative export") {
		t.Errorf("relative export content = %q", string(b))
	}
}

func TestExportLogs_SchemaParity(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "export-parity-ws"
	c1 := "c1"

	id1 := seedLogRow(t, a, ws, "src1", "ERROR", "2024-01-01 00:00:01", "request failed 500", &c1, `{"ip":"10.0.0.1","status":"500"}`)
	if _, err := a.DB.Conn.Exec(`UPDATE logs SET has_comment = TRUE, comment = 'needs triage' WHERE id = ?`, id1); err != nil {
		t.Fatalf("update comment: %v", err)
	}
	_ = seedLogRow(t, a, ws, "src2", "INFO", "2024-01-01 00:00:02", "healthy check", nil, "")
	seedCluster(t, a, ws, c1, "request failed <*>", 1)

	getRes, rpcErr := a.GetLogs(models.GetLogsRequest{
		WorkspaceID: ws,
		Limit:       100,
		SortBy:      "id",
		SortOrder:   "DESC",
	})
	refMap := logopsAsMap(t, getRes, rpcErr)
	refLogs, ok := refMap["logs"].([]map[string]any)
	if !ok || len(refLogs) != 2 {
		t.Fatalf("reference GetLogs = %+v", refMap["logs"])
	}
	refJSONBytes, err := json.MarshalIndent(refLogs, "", "  ")
	if err != nil {
		t.Fatalf("marshal reference logs: %v", err)
	}

	// JSON parity check (both semantic and exact indented formatting).
	jsonPath := filepath.Join(a.ExportDir(), "parity.json")
	res, rpcErr := a.ExportLogs(models.ExportLogsRequest{
		WorkspaceID: ws,
		Filepath:    jsonPath,
		Format:      "json",
	})
	m := logopsAsMap(t, res, rpcErr)
	if m["count"] != 2 {
		t.Fatalf("json count = %v, want 2", m["count"])
	}
	gotJSONBytes, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("ReadFile json: %v", err)
	}
	if !bytes.Equal(gotJSONBytes, refJSONBytes) {
		t.Errorf("JSON export mismatch:\ngot:\n%s\nwant:\n%s", string(gotJSONBytes), string(refJSONBytes))
	}

	var decoded []map[string]any
	if err := json.Unmarshal(gotJSONBytes, &decoded); err != nil {
		t.Fatalf("Unmarshal json export: %v", err)
	}
	for i, row := range decoded {
		if _, hasClusterCount := row["_cluster_count"]; !hasClusterCount {
			t.Errorf("row %d missing _cluster_count key in JSON export", i)
		}
		if len(row) != 17 {
			t.Errorf("row %d has %d keys, want 17", i, len(row))
		}
	}

	// CSV parity check (exact 16 columns, _cluster_count excluded, CRLF).
	csvPath := filepath.Join(a.ExportDir(), "parity.csv")
	res, rpcErr = a.ExportLogs(models.ExportLogsRequest{
		WorkspaceID: ws,
		Filepath:    csvPath,
		Format:      "csv",
	})
	m = logopsAsMap(t, res, rpcErr)
	if m["count"] != 2 {
		t.Fatalf("csv count = %v, want 2", m["count"])
	}
	csvRaw, err := os.ReadFile(csvPath)
	if err != nil {
		t.Fatalf("ReadFile csv: %v", err)
	}
	if !bytes.Contains(csvRaw, []byte("\r\n")) {
		t.Errorf("expected CRLF line endings in CSV export")
	}
	records, err := csv.NewReader(bytes.NewReader(csvRaw)).ReadAll()
	if err != nil {
		t.Fatalf("ReadAll csv: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("csv rows = %d, want 3", len(records))
	}
	if !reflect.DeepEqual(records[0], exportColumnOrder) {
		t.Errorf("csv header = %v, want %v", records[0], exportColumnOrder)
	}
	for _, col := range records[0] {
		if col == "_cluster_count" {
			t.Errorf("_cluster_count must not appear in CSV header")
		}
	}
	// Row 0 is newest (id2, unclustered), Row 1 is id1 (clustered, commented).
	if records[1][4] != "healthy check" || records[1][11] != "{}" || records[1][14] != "" || records[1][15] != "healthy check" {
		t.Errorf("unexpected unclustered CSV row: %v", records[1])
	}
	if records[2][4] != "request failed 500" || records[2][9] != "True" || records[2][10] != "needs triage" ||
		records[2][11] != `{"ip":"10.0.0.1","status":"500"}` || records[2][13] != "request failed <*>" ||
		records[2][14] != "50" || records[2][15] != "request failed 500" {
		t.Errorf("unexpected clustered CSV row: %v", records[2])
	}
}

func TestExportLogs_JSON_Empty(t *testing.T) {
	a := newLogOpsTestApp(t)
	out := filepath.Join(a.ExportDir(), "empty.json")
	res, rpcErr := a.ExportLogs(models.ExportLogsRequest{WorkspaceID: "no-such-ws", Filepath: out, Format: "json"})
	m := logopsAsMap(t, res, rpcErr)
	if m["count"] != 0 {
		t.Fatalf("count = %v, want 0", m["count"])
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "[]" {
		t.Errorf("empty JSON export = %q, want %q", string(b), "[]")
	}
}

func TestExportLogs_FusionOffsetsAndEmptyFusion(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "export-fusion-ws"

	_, rpcErr := a.UpdateFusionConfig(models.UpdateFusionConfigRequest{
		WorkspaceID: ws,
		FusionID:    "f1",
		Sources: []models.FusionSourceConfig{
			{SourceID: "enabled-src", Enabled: true, TzOffset: 3},
			{SourceID: "disabled-src", Enabled: false, TzOffset: 5},
		},
	})
	if rpcErr != nil {
		t.Fatalf("UpdateFusionConfig: %+v", rpcErr)
	}

	seedLogRow(t, a, ws, "enabled-src", "INFO", "2024-01-01 10:00:00", "from enabled", nil, "")
	seedLogRow(t, a, ws, "disabled-src", "INFO", "2024-01-01 10:00:00", "from disabled", nil, "")

	jsonOut := filepath.Join(a.ExportDir(), "fused.json")
	res, rpcErr := a.ExportLogs(models.ExportLogsRequest{
		WorkspaceID: ws,
		Filepath:    jsonOut,
		Format:      "json",
		FusionID:    strPtr("f1"),
	})
	m := logopsAsMap(t, res, rpcErr)
	if m["count"] != 1 {
		t.Fatalf("fused json count = %v, want 1", m["count"])
	}
	b, err := os.ReadFile(jsonOut)
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(b, &rows); err != nil {
		t.Fatalf("Unmarshal fused json: %v", err)
	}
	if len(rows) != 1 || rows[0]["source_id"] != "enabled-src" || rows[0]["timestamp"] != "2024-01-01 13:00:00" {
		t.Fatalf("unexpected fused json rows: %+v", rows)
	}

	// Empty fusion (no enabled sources) -> 0-byte CSV and "[]" JSON with count 0.
	emptyCSV := filepath.Join(a.ExportDir(), "empty-fusion.csv")
	res, rpcErr = a.ExportLogs(models.ExportLogsRequest{
		WorkspaceID: ws,
		Filepath:    emptyCSV,
		Format:      "csv",
		FusionID:    strPtr("no-enabled-fusion"),
	})
	m = logopsAsMap(t, res, rpcErr)
	if m["count"] != 0 {
		t.Fatalf("empty fusion csv count = %v, want 0", m["count"])
	}
	if data, err := os.ReadFile(emptyCSV); err != nil || len(data) != 0 {
		t.Errorf("empty fusion csv = %q (err=%v), want 0 bytes", string(data), err)
	}

	emptyJSON := filepath.Join(a.ExportDir(), "empty-fusion.json")
	res, rpcErr = a.ExportLogs(models.ExportLogsRequest{
		WorkspaceID: ws,
		Filepath:    emptyJSON,
		Format:      "json",
		FusionID:    strPtr("no-enabled-fusion"),
	})
	m = logopsAsMap(t, res, rpcErr)
	if m["count"] != 0 {
		t.Fatalf("empty fusion json count = %v, want 0", m["count"])
	}
	if data, err := os.ReadFile(emptyJSON); err != nil || string(data) != "[]" {
		t.Errorf("empty fusion json = %q (err=%v), want []", string(data), err)
	}
}

func TestExportLogs_TemporalOffsets(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "export-temporal-ws"

	if _, err := a.DB.Conn.Exec(`INSERT INTO temporal_offsets (workspace_id, source_id, offset_seconds) VALUES (?, 'src1', 90)`, ws); err != nil {
		t.Fatalf("insert temporal_offsets: %v", err)
	}
	_, rpcErr := a.UpdateFusionConfig(models.UpdateFusionConfigRequest{
		WorkspaceID: ws,
		FusionID:    "f1",
		Sources:     []models.FusionSourceConfig{{SourceID: "src1", Enabled: true, TzOffset: 2}},
	})
	if rpcErr != nil {
		t.Fatalf("UpdateFusionConfig: %+v", rpcErr)
	}
	seedLogRow(t, a, ws, "src1", "INFO", "2024-01-01 10:00:00.250", "shifted line", nil, "")

	// Non-fusion: temporal offset (+90s) preserves fractional ms.
	plainOut := filepath.Join(a.ExportDir(), "temporal.json")
	res, rpcErr := a.ExportLogs(models.ExportLogsRequest{WorkspaceID: ws, Filepath: plainOut, Format: "json"})
	_ = logopsAsMap(t, res, rpcErr)
	var plainRows []map[string]any
	if b, err := os.ReadFile(plainOut); err != nil || json.Unmarshal(b, &plainRows) != nil {
		t.Fatalf("read/unmarshal plain temporal export: %v", err)
	}
	if plainRows[0]["timestamp"] != "2024-01-01 10:01:30.250" {
		t.Errorf("temporal timestamp = %v, want 2024-01-01 10:01:30.250", plainRows[0]["timestamp"])
	}

	// Fusion: temporal offset (+90s) then fusion tz_offset (+2h).
	fusedOut := filepath.Join(a.ExportDir(), "temporal-fused.json")
	res, rpcErr = a.ExportLogs(models.ExportLogsRequest{WorkspaceID: ws, Filepath: fusedOut, Format: "json", FusionID: strPtr("f1")})
	_ = logopsAsMap(t, res, rpcErr)
	var fusedRows []map[string]any
	if b, err := os.ReadFile(fusedOut); err != nil || json.Unmarshal(b, &fusedRows) != nil {
		t.Fatalf("read/unmarshal fused temporal export: %v", err)
	}
	if fusedRows[0]["timestamp"] != "2024-01-01 12:01:30" {
		t.Errorf("fused temporal timestamp = %v, want 2024-01-01 12:01:30", fusedRows[0]["timestamp"])
	}
}

func TestExportLogs_FastPathHydration(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "export-hydrate-ws"

	ingestRes, rpcErr := a.IngestLogs(models.IngestLogsRequest{Logs: []models.IngestLogEntry{
		{WorkspaceID: ws, SourceID: "fp-src", RawText: "hydrated from fastpath", Level: "INFO", Timestamp: strPtr("2024-01-01 00:00:01")},
	}})
	_ = logopsAsMap(t, ingestRes, rpcErr)

	// Clear inline raw_text so ExportLogs must hydrate via FastPath.GetLine.
	if _, err := a.DB.Conn.Exec(`UPDATE logs SET raw_text = '', processed = TRUE WHERE workspace_id = ? AND source_id = 'fp-src'`, ws); err != nil {
		t.Fatalf("clear raw_text: %v", err)
	}

	// Row with missing fast-path backing -> "<Missing log content>".
	if _, err := a.DB.Conn.Exec(`
		INSERT INTO logs (id, workspace_id, source_id, line_id, raw_text, timestamp, ingest_timestamp, level, has_comment, processed)
		VALUES (100, ?, 'missing-src', 999, '', '2024-01-01 00:00:02', '2024-01-01 00:00:02', 'WARN', FALSE, TRUE)
	`, ws); err != nil {
		t.Fatalf("insert missing-src row: %v", err)
	}

	// Row with NULL raw_text, source_id, line_id -> "".
	if _, err := a.DB.Conn.Exec(`
		INSERT INTO logs (id, workspace_id, source_id, line_id, raw_text, timestamp, ingest_timestamp, level, has_comment, processed)
		VALUES (101, ?, NULL, NULL, NULL, '2024-01-01 00:00:03', '2024-01-01 00:00:03', 'INFO', FALSE, TRUE)
	`, ws); err != nil {
		t.Fatalf("insert null-src row: %v", err)
	}

	out := filepath.Join(a.ExportDir(), "hydrated.json")
	res, rpcErr := a.ExportLogs(models.ExportLogsRequest{WorkspaceID: ws, Filepath: out, Format: "json"})
	m := logopsAsMap(t, res, rpcErr)
	if m["count"] != 3 {
		t.Fatalf("count = %v, want 3", m["count"])
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(b, &rows); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	// Ordered by id DESC: null-src (0), missing-src (1), fp-src (2).
	if rows[0]["raw_text"] != "" || rows[0]["message"] != "" {
		t.Errorf("null-src row = raw_text:%q message:%q, want empty strings", rows[0]["raw_text"], rows[0]["message"])
	}
	if rows[1]["raw_text"] != "<Missing log content>" || rows[1]["message"] != "<Missing log content>" {
		t.Errorf("missing-src row = raw_text:%q message:%q", rows[1]["raw_text"], rows[1]["message"])
	}
	if rows[2]["raw_text"] != "hydrated from fastpath" || rows[2]["message"] != "hydrated from fastpath" {
		t.Errorf("fp-src row = raw_text:%q message:%q", rows[2]["raw_text"], rows[2]["message"])
	}
}

func TestExportLogs_FacetsEdgeCases(t *testing.T) {
	// Unit-test malformed / non-object / NULL / whitespace facets normalization.
	cases := []struct {
		name string
		in   sql.NullString
		want string
	}{
		{name: "null", in: sql.NullString{Valid: false}, want: "{}"},
		{name: "empty", in: sql.NullString{String: "", Valid: true}, want: "{}"},
		{name: "whitespace", in: sql.NullString{String: "   ", Valid: true}, want: "{}"},
		{name: "malformed", in: sql.NullString{String: "{bad json", Valid: true}, want: "{}"},
		{name: "json_null", in: sql.NullString{String: "null", Valid: true}, want: "{}"},
		{name: "json_array", in: sql.NullString{String: `[1,2]`, Valid: true}, want: "{}"},
		{name: "json_string", in: sql.NullString{String: `"abc"`, Valid: true}, want: "{}"},
		{name: "valid_object", in: sql.NullString{String: `{"k":"v"}`, Valid: true}, want: `{"k":"v"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := string(normalizeExportFacets(tc.in))
			if got != tc.want {
				t.Errorf("normalizeExportFacets(%+v) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	// Integration test via DuckDB for NULL, JSON null, array, and valid object.
	a := newLogOpsTestApp(t)
	ws := "export-facets-ws"
	seedLogRow(t, a, ws, "src", "INFO", "2024-01-01 00:00:01", "null facets", nil, "")
	seedLogRow(t, a, ws, "src", "INFO", "2024-01-01 00:00:02", "json null", nil, "null")
	seedLogRow(t, a, ws, "src", "INFO", "2024-01-01 00:00:03", "json array", nil, `[1,2]`)
	seedLogRow(t, a, ws, "src", "INFO", "2024-01-01 00:00:04", "valid obj", nil, `{"env":"prod"}`)

	jsonOut := filepath.Join(a.ExportDir(), "facets.json")
	res, rpcErr := a.ExportLogs(models.ExportLogsRequest{WorkspaceID: ws, Filepath: jsonOut, Format: "json"})
	_ = logopsAsMap(t, res, rpcErr)
	b, err := os.ReadFile(jsonOut)
	if err != nil {
		t.Fatal(err)
	}
	var jsonRows []map[string]any
	if err := json.Unmarshal(b, &jsonRows); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if len(jsonRows) != 4 {
		t.Fatalf("len = %d, want 4", len(jsonRows))
	}
	if got := jsonRows[0]["facets"].(map[string]any); got["env"] != "prod" {
		t.Errorf("valid obj facets = %+v", got)
	}
	for i := 1; i < 4; i++ {
		got, ok := jsonRows[i]["facets"].(map[string]any)
		if !ok || len(got) != 0 {
			t.Errorf("row %d facets = %#v, want empty object {}", i, jsonRows[i]["facets"])
		}
	}

	csvOut := filepath.Join(a.ExportDir(), "facets.csv")
	res, rpcErr = a.ExportLogs(models.ExportLogsRequest{WorkspaceID: ws, Filepath: csvOut, Format: "csv"})
	_ = logopsAsMap(t, res, rpcErr)
	csvBytes, err := os.ReadFile(csvOut)
	if err != nil {
		t.Fatal(err)
	}
	records, err := csv.NewReader(bytes.NewReader(csvBytes)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if records[1][11] != `{"env":"prod"}` {
		t.Errorf("csv valid facets = %q", records[1][11])
	}
	for i := 2; i <= 4; i++ {
		if records[i][11] != "{}" {
			t.Errorf("csv row %d facets = %q, want {}", i, records[i][11])
		}
	}
}

func TestExportLogs_MidStreamErrorCleansUpTempFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "aborted.json")
	sentinel := errors.New("simulated mid-stream failure")

	err := writeExportFileAtomically(target, false, func(bw *bufio.Writer) error {
		_, _ = bw.WriteString("[\n  {\"partial\": true")
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want %v", err, sentinel)
	}
	if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		t.Errorf("target file should not exist after mid-stream failure")
	}
	entries, readErr := os.ReadDir(dir)
	if readErr != nil {
		t.Fatalf("ReadDir: %v", readErr)
	}
	if len(entries) != 0 {
		t.Errorf("expected temp file to be cleaned up, found: %v", entries)
	}
}

func BenchmarkExportLogs(b *testing.B) {
	for _, rowCount := range []int{10000, 100000} {
		dbPath := filepath.Join(b.TempDir(), fmt.Sprintf("bench-%d.duckdb", rowCount))
		a, err := NewApp(dbPath)
		if err != nil {
			b.Fatalf("NewApp: %v", err)
		}
		ws := "bench-ws"
		if _, err := a.DB.Conn.Exec(`
			INSERT INTO logs (workspace_id, source_id, line_id, raw_text, timestamp, ingest_timestamp, level, cluster_id, has_comment, comment, facets, processed)
			SELECT
				?,
				'src-' || (i % 4),
				i,
				'2024-01-01 00:00:00 INFO service=api req_id=' || i || ' handled request with payload size=' || (i % 1024),
				'2024-01-01 00:00:00',
				'2024-01-01 00:00:00',
				CASE WHEN i % 10 = 0 THEN 'ERROR' ELSE 'INFO' END,
				'c-' || (i % 5),
				FALSE,
				NULL,
				CAST('{"ip":"10.0.0.1","service":"api","status":"200"}' AS JSON),
				TRUE
			FROM range(?) t(i)
		`, ws, rowCount); err != nil {
			_ = a.Close()
			b.Fatalf("seed %d rows: %v", rowCount, err)
		}
		for c := 0; c < 5; c++ {
			if _, err := a.DB.Conn.Exec(
				`INSERT INTO clusters (workspace_id, cluster_id, template, count) VALUES (?, ?, ?, ?)`,
				ws, fmt.Sprintf("c-%d", c), "service=api req_id=<*> handled request", rowCount/5,
			); err != nil {
				_ = a.Close()
				b.Fatalf("seed cluster: %v", err)
			}
		}

		for _, format := range []string{"csv", "json"} {
			name := fmt.Sprintf("rows=%d/format=%s", rowCount, format)
			b.Run(name, func(b *testing.B) {
				outPath := filepath.Join(a.ExportDir(), fmt.Sprintf("bench-%d.%s", rowCount, format))
				b.ReportAllocs()

				runtime.GC()
				var baseMem runtime.MemStats
				runtime.ReadMemStats(&baseMem)
				var peakLive uint64

				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					res, rpcErr := a.ExportLogs(models.ExportLogsRequest{
						WorkspaceID: ws,
						Filepath:    outPath,
						Format:      format,
						Overwrite:   true,
					})
					if rpcErr != nil {
						b.Fatalf("ExportLogs: %+v", rpcErr)
					}
					if m, ok := res.(map[string]any); !ok || m["count"] != rowCount {
						b.Fatalf("unexpected export result: %+v", res)
					}
					var cur runtime.MemStats
					runtime.ReadMemStats(&cur)
					if cur.HeapAlloc > baseMem.HeapAlloc {
						if delta := cur.HeapAlloc - baseMem.HeapAlloc; delta > peakLive {
							peakLive = delta
						}
					}
				}
				b.StopTimer()
				b.ReportMetric(float64(peakLive)/(1024*1024), "heap-MB")
			})
		}
		_ = a.Close()
	}
}

// --- get_sample_lines / update_source_parser ---

func TestGetSampleLines_UsesFastPathAfterIngest(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws, src := "sample-ws", "sample-src"

	ingestRes, rpcErr := a.IngestLogs(models.IngestLogsRequest{Logs: []models.IngestLogEntry{
		{WorkspaceID: ws, SourceID: src, RawText: "first line", Level: "INFO"},
		{WorkspaceID: ws, SourceID: src, RawText: "second line", Level: "INFO"},
	}})
	_ = logopsAsMap(t, ingestRes, rpcErr)

	res, rpcErr := a.GetSampleLines(models.GetSampleLinesRequest{WorkspaceID: ws, SourceID: src, Limit: 10})
	if rpcErr != nil {
		t.Fatalf("GetSampleLines error: %+v", rpcErr)
	}
	lines, ok := res.([]string)
	if !ok {
		t.Fatalf("result type = %T, want []string", res)
	}
	if len(lines) != 2 || lines[0] != "first line" || lines[1] != "second line" {
		t.Fatalf("lines = %v", lines)
	}
}

func TestUpdateSourceParser(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws, src := "parser-ws", "parser-src"

	updRes, rpcErr := a.UpdateFusionConfig(models.UpdateFusionConfigRequest{
		WorkspaceID: ws,
		FusionID:    "default",
		Sources:     []models.FusionSourceConfig{{SourceID: src, Enabled: true}},
	})
	_ = logopsAsMap(t, updRes, rpcErr)

	res, rpcErr := a.UpdateSourceParser(models.UpdateSourceParserRequest{WorkspaceID: ws, SourceID: src, ParserConfig: `{"regex":"foo"}`})
	m := logopsAsMap(t, res, rpcErr)
	if m["status"] != "ok" {
		t.Fatalf("status = %v", m["status"])
	}

	var stored string
	if err := a.DB.Conn.QueryRow(`SELECT parser_config FROM fusion_configs WHERE workspace_id = ? AND source_id = ?`, ws, src).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != `{"regex":"foo"}` {
		t.Errorf("parser_config = %q", stored)
	}
}

// --- fusion config + fused logs ---

func TestFusionConfigRoundTrip(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "fusion-ws"

	res, rpcErr := a.UpdateFusionConfig(models.UpdateFusionConfigRequest{
		WorkspaceID: ws,
		FusionID:    "default",
		Sources: []models.FusionSourceConfig{
			{SourceID: "s1", Enabled: true, TzOffset: 2, CustomFormat: strPtr("custom")},
			{SourceID: "s2", Enabled: false, TzOffset: -1},
		},
	})
	_ = logopsAsMap(t, res, rpcErr)

	getRes, rpcErr := a.GetFusionConfig(models.GetFusionConfigRequest{WorkspaceID: ws, FusionID: "default"})
	m := logopsAsMap(t, getRes, rpcErr)
	sources, ok := m["sources"].([]map[string]any)
	if !ok || len(sources) != 2 {
		t.Fatalf("sources = %+v", m["sources"])
	}
	bySource := map[string]map[string]any{}
	for _, s := range sources {
		bySource[s["source_id"].(string)] = s
	}
	if bySource["s1"]["enabled"] != true || bySource["s1"]["tz_offset"] != int64(2) {
		t.Errorf("s1 = %+v", bySource["s1"])
	}
	if bySource["s1"]["custom_format"] != "custom" {
		t.Errorf("s1.custom_format = %v", bySource["s1"]["custom_format"])
	}
	if bySource["s2"]["enabled"] != false || bySource["s2"]["tz_offset"] != int64(-1) {
		t.Errorf("s2 = %+v", bySource["s2"])
	}
}

func TestGetFusedLogs_TimezoneNormalizationAndSourceRestriction(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "fused-ws"

	res, rpcErr := a.UpdateFusionConfig(models.UpdateFusionConfigRequest{
		WorkspaceID: ws,
		FusionID:    "default",
		Sources: []models.FusionSourceConfig{
			{SourceID: "enabled-src", Enabled: true, TzOffset: 3},
			{SourceID: "disabled-src", Enabled: false, TzOffset: 5},
		},
	})
	_ = logopsAsMap(t, res, rpcErr)

	seedLogRow(t, a, ws, "enabled-src", "INFO", "2024-01-01 10:00:00", "from enabled", nil, "")
	seedLogRow(t, a, ws, "disabled-src", "INFO", "2024-01-01 10:00:00", "from disabled", nil, "")

	fusedRes, rpcErr := a.GetFusedLogs(models.GetFusedLogsRequest{WorkspaceID: ws, FusionID: "default", Limit: 100, SortBy: "id", SortOrder: "ASC"})
	m := logopsAsMap(t, fusedRes, rpcErr)
	logs, ok := m["logs"].([]map[string]any)
	if !ok {
		t.Fatalf("logs = %+v (%T)", m["logs"], m["logs"])
	}
	if len(logs) != 1 {
		t.Fatalf("fused logs count = %d, want 1 (disabled-src must be excluded)", len(logs))
	}
	if logs[0]["source_id"] != "enabled-src" {
		t.Errorf("source_id = %v", logs[0]["source_id"])
	}
	// tz_offset=3 hours: 10:00:00 -> 13:00:00.
	if logs[0]["timestamp"] != "2024-01-01 13:00:00" {
		t.Errorf("timestamp = %v, want 2024-01-01 13:00:00", logs[0]["timestamp"])
	}
}

func TestGetFusedLogs_NoEnabledSourcesReturnsEmpty(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "fused-empty-ws"
	seedLogRow(t, a, ws, "some-src", "INFO", "2024-01-01 00:00:00", "x", nil, "")

	// No fusion_configs rows at all for this workspace/fusion_id.
	res, rpcErr := a.GetFusedLogs(models.GetFusedLogsRequest{WorkspaceID: ws, FusionID: "default", Limit: 100})
	m := logopsAsMap(t, res, rpcErr)
	if m["total"] != 0 {
		t.Errorf("total = %v, want 0", m["total"])
	}
}

// --- get_sample_logs ---

func TestGetSampleLogs(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "samplelogs-ws"
	for i := 0; i < 5; i++ {
		seedLogRow(t, a, ws, "src", "INFO", "2024-01-01 00:00:00", fmt.Sprintf("raw %d", i), nil, "")
	}

	res, rpcErr := a.GetSampleLogs(models.GetSampleLogsRequest{WorkspaceID: ws, Limit: 3})
	m := logopsAsMap(t, res, rpcErr)
	samples, ok := m["samples"].([]string)
	if !ok {
		t.Fatalf("samples = %+v (%T)", m["samples"], m["samples"])
	}
	if len(samples) != 3 {
		t.Fatalf("samples len = %d, want 3", len(samples))
	}
	for _, s := range samples {
		if !strings.HasPrefix(s, "raw ") {
			t.Errorf("unexpected sample %q", s)
		}
	}
}

// --- update_log_comment ---

func TestUpdateLogComment_SetAndClear(t *testing.T) {
	a := newLogOpsTestApp(t)
	id := seedLogRow(t, a, "comment-ws", "src", "INFO", "2024-01-01 00:00:00", "line", nil, "")

	res, rpcErr := a.UpdateLogComment(models.UpdateCommentRequest{LogID: int(id), Comment: "investigate this"})
	_ = logopsAsMap(t, res, rpcErr)

	var comment string
	var hasComment bool
	if err := a.DB.Conn.QueryRow(`SELECT comment, has_comment FROM logs WHERE id = ?`, id).Scan(&comment, &hasComment); err != nil {
		t.Fatal(err)
	}
	if comment != "investigate this" || !hasComment {
		t.Errorf("comment=%q hasComment=%v", comment, hasComment)
	}

	res, rpcErr = a.UpdateLogComment(models.UpdateCommentRequest{LogID: int(id), Comment: ""})
	_ = logopsAsMap(t, res, rpcErr)
	if err := a.DB.Conn.QueryRow(`SELECT comment, has_comment FROM logs WHERE id = ?`, id).Scan(&comment, &hasComment); err != nil {
		t.Fatal(err)
	}
	if hasComment {
		t.Errorf("has_comment still true after clearing")
	}
}

// --- read_file ---

func TestReadFile(t *testing.T) {
	a := newLogOpsTestApp(t)
	path := filepath.Join(t.TempDir(), "sample.txt")
	content := "line one\nline two with unicode: café\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	res, rpcErr := a.ReadFile(models.ReadFileRequest{Filepath: path})
	if rpcErr != nil {
		t.Fatalf("unexpected error: %+v", rpcErr)
	}
	if res != content {
		t.Errorf("content = %q, want %q", res, content)
	}
}

func TestReadFile_NotFound(t *testing.T) {
	a := newLogOpsTestApp(t)
	_, rpcErr := a.ReadFile(models.ReadFileRequest{Filepath: filepath.Join(t.TempDir(), "does-not-exist.txt")})
	if rpcErr == nil {
		t.Fatal("expected an error for a missing file")
	}
}

// --- ingestion jobs ---

func TestGetIngestionJobs_QueuePositionAndCleanup(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "jobs-ws"

	insertJob := func(status string, processed int, createdAt time.Time) int64 {
		var id int64
		err := a.DB.Conn.QueryRow(`
			INSERT INTO ingestion_jobs (workspace_id, source_id, status, total_lines, processed_lines, created_at, updated_at)
			VALUES (?, 'src', ?, 100, ?, ?, ?) RETURNING id
		`, ws, status, processed, createdAt, createdAt).Scan(&id)
		if err != nil {
			t.Fatalf("insertJob: %v", err)
		}
		return id
	}

	// All timestamps are recent (relative to time.Now()), not a fixed past
	// date: cleanup_ingestion_jobs purges zero-progress rows older than 30
	// minutes OR explicitly 'failed' -- using a fixed historical date here
	// would make every zero-progress row "old" regardless of status,
	// defeating the point of distinguishing the two purge criteria.
	base := time.Now().Add(-5 * time.Minute)
	oldestQueued := insertJob("queued", 0, base)
	middleProcessing := insertJob("processing", 10, base.Add(time.Second))
	newestQueued := insertJob("queued", 0, base.Add(2*time.Second))
	insertJob("completed", 100, base.Add(3*time.Second))
	staleFailed := insertJob("failed", 0, base.Add(4*time.Second))
	_ = staleFailed

	res, rpcErr := a.GetIngestionJobs(models.GetIngestionJobsRequest{WorkspaceID: strPtr(ws)})
	if rpcErr != nil {
		t.Fatalf("unexpected error: %+v", rpcErr)
	}
	jobs, ok := res.([]map[string]any)
	if !ok {
		t.Fatalf("result type = %T", res)
	}
	if len(jobs) != 5 {
		t.Fatalf("jobs len = %d, want 5", len(jobs))
	}

	posByID := map[int64]int{}
	for _, j := range jobs {
		id := j["id"].(int64)
		posByID[id] = j["queue_position"].(int)
	}
	if posByID[oldestQueued] != 1 {
		t.Errorf("oldestQueued queue_position = %d, want 1", posByID[oldestQueued])
	}
	if posByID[middleProcessing] != 2 {
		t.Errorf("middleProcessing queue_position = %d, want 2", posByID[middleProcessing])
	}
	if posByID[newestQueued] != 3 {
		t.Errorf("newestQueued queue_position = %d, want 3", posByID[newestQueued])
	}

	// cleanup_ingestion_jobs purges zero-progress jobs that are either
	// 'failed' or older than 30 minutes -- staleFailed qualifies (status
	// failed, processed_lines=0); the still-queued zero-progress job
	// (oldestQueued) is recent, so it must survive.
	cleanupRes, rpcErr := a.CleanupIngestionJobs(models.CleanupIngestionJobsRequest{WorkspaceID: ws})
	m := logopsAsMap(t, cleanupRes, rpcErr)
	if m["purged_count"] != int64(1) {
		t.Fatalf("purged_count = %v, want 1", m["purged_count"])
	}
	var remaining int
	_ = a.DB.Conn.QueryRow(`SELECT COUNT(*) FROM ingestion_jobs WHERE id = ?`, staleFailed).Scan(&remaining)
	if remaining != 0 {
		t.Errorf("staleFailed job still present after cleanup")
	}
	_ = a.DB.Conn.QueryRow(`SELECT COUNT(*) FROM ingestion_jobs WHERE id = ?`, oldestQueued).Scan(&remaining)
	if remaining != 1 {
		t.Errorf("oldestQueued job was incorrectly purged")
	}
}

// --- get_log_distribution ---

func TestGetLogDistribution_ZeroFillsAndPicksSecondBuckets(t *testing.T) {
	a := newLogOpsTestApp(t)
	ws := "dist-ws"

	seedLogRow(t, a, ws, "src", "INFO", "2024-01-01 00:00:00", "l0", nil, "")
	seedLogRow(t, a, ws, "src", "ERROR", "2024-01-01 00:00:00", "l0e", nil, "")
	seedLogRow(t, a, ws, "src", "INFO", "2024-01-01 00:00:03", "l3", nil, "")
	// 00:00:01 and 00:00:02 deliberately left empty to exercise zero-fill.

	req := models.GetLogDistributionRequest{
		WorkspaceID: ws,
		StartTime:   strPtr("2024-01-01 00:00:00"),
		EndTime:     strPtr("2024-01-01 00:00:03"),
	}
	res, rpcErr := a.GetLogDistribution(req)
	m := logopsAsMap(t, res, rpcErr)
	if m["bucket_interval"] != "1 second" {
		t.Fatalf("bucket_interval = %v, want %q (duration=3s <= 10s threshold)", m["bucket_interval"], "1 second")
	}
	buckets, ok := m["buckets"].([]map[string]any)
	if !ok {
		t.Fatalf("buckets type = %T", m["buckets"])
	}
	if len(buckets) != 4 {
		t.Fatalf("buckets len = %d, want 4 (00:00:00..00:00:03 inclusive)", len(buckets))
	}
	if buckets[0]["bucket"] != "2024-01-01 00:00:00" {
		t.Errorf("first bucket = %v", buckets[0]["bucket"])
	}
	if buckets[0]["INFO"] != int64(1) || buckets[0]["ERROR"] != int64(1) {
		t.Errorf("first bucket levels = %+v", buckets[0])
	}
	// Zero-filled bucket must still carry every level key at 0.
	if buckets[1]["bucket"] != "2024-01-01 00:00:01" {
		t.Errorf("second bucket = %v", buckets[1]["bucket"])
	}
	for _, lvl := range []string{"DEBUG", "INFO", "WARN", "ERROR"} {
		if buckets[1][lvl] != int64(0) {
			t.Errorf("empty bucket[%s] = %v, want 0", lvl, buckets[1][lvl])
		}
	}
	if buckets[3]["INFO"] != int64(1) {
		t.Errorf("last bucket INFO = %v", buckets[3]["INFO"])
	}
}

func TestGetLogDistribution_NoLogsReturnsEmptyBuckets(t *testing.T) {
	a := newLogOpsTestApp(t)
	res, rpcErr := a.GetLogDistribution(models.GetLogDistributionRequest{WorkspaceID: "empty-ws"})
	m := logopsAsMap(t, res, rpcErr)
	buckets, ok := m["buckets"].([]any)
	if !ok || len(buckets) != 0 {
		t.Fatalf("buckets = %+v (%T)", m["buckets"], m["buckets"])
	}
	if _, hasInterval := m["bucket_interval"]; hasInterval {
		t.Errorf("bucket_interval should be absent on the empty-result early return, got %v", m["bucket_interval"])
	}
}

// --- log_trace ---

func TestLogTrace_WritesWhenEnvEnabled(t *testing.T) {
	a := newLogOpsTestApp(t)

	t.Setenv("INGESTION_TRACE", "true")
	res, rpcErr := a.LogTrace(models.LogTraceRequest{Message: "hello from frontend"})
	m := logopsAsMap(t, res, rpcErr)
	if m["status"] != "success" {
		t.Fatalf("status = %v", m["status"])
	}

	logPath := filepath.Join(filepath.Dir(a.dataDir), "logs", "ingestion_trace.log")
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("trace log not written: %v", err)
	}
	if !strings.Contains(string(b), "[Backend] [Frontend] hello from frontend") {
		t.Errorf("trace log content = %q", string(b))
	}
}

func TestLogTrace_NoOpWhenEnvDisabled(t *testing.T) {
	a := newLogOpsTestApp(t)
	t.Setenv("INGESTION_TRACE", "false")

	res, rpcErr := a.LogTrace(models.LogTraceRequest{Message: "should not be written"})
	m := logopsAsMap(t, res, rpcErr)
	if m["status"] != "success" {
		t.Fatalf("status = %v", m["status"])
	}
	logPath := filepath.Join(filepath.Dir(a.dataDir), "logs", "ingestion_trace.log")
	if _, err := os.Stat(logPath); err == nil {
		t.Errorf("trace log should not exist when INGESTION_TRACE is not \"true\"")
	}
}

// --- start_ssh_tail ---

// testSSHServer is a minimal in-process SSH server (mirrors
// internal/ingestion/ssh_test.go's testSSHServer) used here as an
// integration smoke test for StartSSHTail's real dial/auth/exec/read path
// plus the FileTailer subscriber that flushes observed lines into `logs`.
type testSSHServer struct {
	addr, username, password string
	hostPubKey               ssh.PublicKey
	passwordHits             *atomic.Int32
}

func startTestSSHServer(t *testing.T, onExec func(ch ssh.Channel, cmd string)) testSSHServer {
	t.Helper()
	const username, password = "sshuser", "sshpass"

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generating host key: %v", err)
	}
	signer, err := ssh.NewSignerFromSigner(priv)
	if err != nil {
		t.Fatalf("building signer: %v", err)
	}

	var passwordHits atomic.Int32
	config := &ssh.ServerConfig{
		PasswordCallback: func(conn ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			passwordHits.Add(1)
			if conn.User() == username && string(pass) == password {
				return nil, nil
			}
			return nil, fmt.Errorf("denied")
		},
	}
	config.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				sshConn, chans, reqs, err := ssh.NewServerConn(conn, config)
				if err != nil {
					return
				}
				defer sshConn.Close()
				go ssh.DiscardRequests(reqs)
				for newCh := range chans {
					if newCh.ChannelType() != "session" {
						_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					channel, requests, err := newCh.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer channel.Close()
						for req := range requests {
							if req.Type == "exec" {
								var payload struct{ Command string }
								_ = ssh.Unmarshal(req.Payload, &payload)
								_ = req.Reply(true, nil)
								onExec(channel, payload.Command)
							} else if req.WantReply {
								_ = req.Reply(false, nil)
							}
						}
					}()
				}
			}()
		}
	}()

	return testSSHServer{
		addr:         ln.Addr().String(),
		username:     username,
		password:     password,
		hostPubKey:   signer.PublicKey(),
		passwordHits: &passwordHits,
	}
}

func writeTestKnownHostsFile(t *testing.T, addr string, pubKey ssh.PublicKey) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{knownhosts.Normalize(addr)}, pubKey) + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatalf("writing known_hosts: %v", err)
	}
	return path
}

func TestStartSSHTail_EndToEnd(t *testing.T) {
	var mu sync.Mutex
	var gotCmd string
	srv := startTestSSHServer(t, func(ch ssh.Channel, cmd string) {
		mu.Lock()
		gotCmd = cmd
		mu.Unlock()
		fmt.Fprint(ch, "remote line one\n")
		fmt.Fprint(ch, "remote line two\n")
		// Left open deliberately, like a real `tail -f`.
	})
	host, portStr, err := net.SplitHostPort(srv.addr)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	knownHostsPath := writeTestKnownHostsFile(t, srv.addr, srv.hostPubKey)

	a := newLogOpsTestApp(t)
	ws := "ssh-ws"

	res, rpcErr := a.StartSSHTail(models.StartSSHTailRequest{
		Host: host, Port: port, Username: srv.username, Password: strPtr(srv.password),
		Filepath: "/var/log/remote.log", WorkspaceID: ws, KnownHostsPath: strPtr(knownHostsPath),
	})
	m := logopsAsMap(t, res, rpcErr)
	if m["status"] != "started" {
		t.Fatalf("status = %v", m["status"])
	}
	sourceID, _ := m["source_id"].(string)
	wantSourceID := "ssh:" + ws + ":" + host + ":/var/log/remote.log"
	if sourceID != wantSourceID {
		t.Errorf("source_id = %q, want %q", sourceID, wantSourceID)
	}

	// Calling again with the same resolved source_id must be a no-op,
	// mirroring api.py's `if key in self.tailers: return already tailing`.
	res2, rpcErr2 := a.StartSSHTail(models.StartSSHTailRequest{
		Host: host, Port: port, Username: srv.username, Password: strPtr(srv.password),
		Filepath: "/var/log/remote.log", WorkspaceID: ws, KnownHostsPath: strPtr(knownHostsPath),
	})
	m2 := logopsAsMap(t, res2, rpcErr2)
	if m2["status"] != "already tailing" {
		t.Errorf("second call status = %v, want %q", m2["status"], "already tailing")
	}

	deadline := time.Now().Add(5 * time.Second)
	var rowCount int
	for time.Now().Before(deadline) {
		_ = a.DB.Conn.QueryRow(`SELECT COUNT(*) FROM logs WHERE workspace_id = ? AND source_id = ?`, ws, sourceID).Scan(&rowCount)
		if rowCount >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if rowCount < 2 {
		t.Fatalf("logs rows for %s/%s = %d, want >= 2 within 5s", ws, sourceID, rowCount)
	}

	mu.Lock()
	cmd := gotCmd
	mu.Unlock()
	if cmd != "tail -n 0 -f /var/log/remote.log" {
		t.Errorf("remote command = %q", cmd)
	}
}

func TestStartSSHTail_RejectsUnknownHostKeyBeforeSendingCredentials(t *testing.T) {
	srv := startTestSSHServer(t, func(ch ssh.Channel, cmd string) {
		t.Errorf("onExec should not be called when host key is rejected")
	})
	host, portStr, err := net.SplitHostPort(srv.addr)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}

	emptyKnownHosts := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(emptyKnownHosts, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	a := newLogOpsTestApp(t)
	res, rpcErr := a.StartSSHTail(models.StartSSHTailRequest{
		Host: host, Port: port, Username: srv.username, Password: strPtr(srv.password),
		Filepath: "/var/log/remote.log", WorkspaceID: "ssh-reject-ws",
		KnownHostsPath: strPtr(emptyKnownHosts),
	})
	if rpcErr == nil {
		t.Fatalf("expected RPC error for unknown host key, got result: %+v", res)
	}
	if !strings.Contains(strings.ToLower(rpcErr.Message), "host key") {
		t.Errorf("RPC error message = %q, want mention of host key", rpcErr.Message)
	}
	if hits := srv.passwordHits.Load(); hits != 0 {
		t.Fatalf("server PasswordCallback called %d times, want 0", hits)
	}
}

func TestStartSSHTail_PinnedHostKey(t *testing.T) {
	srv := startTestSSHServer(t, func(ch ssh.Channel, cmd string) {
		fmt.Fprint(ch, "pinned line\n")
	})
	host, portStr, err := net.SplitHostPort(srv.addr)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}

	a := newLogOpsTestApp(t)
	ws := "ssh-pinned-ws"
	fp := ssh.FingerprintSHA256(srv.hostPubKey)

	res, rpcErr := a.StartSSHTail(models.StartSSHTailRequest{
		Host: host, Port: port, Username: srv.username, Password: strPtr(srv.password),
		Filepath: "/var/log/pinned.log", WorkspaceID: ws, HostKey: strPtr(fp),
	})
	m := logopsAsMap(t, res, rpcErr)
	if m["status"] != "started" {
		t.Fatalf("status = %v, want started", m["status"])
	}
}

func strPtr(s string) *string { return &s }
