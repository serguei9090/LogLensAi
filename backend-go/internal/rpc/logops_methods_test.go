package rpc

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"loglensai/backend-go/internal/app"
	"loglensai/backend-go/internal/models"
)

// newLogOpsRPCTestApp mirrors newTestApp (ai_methods_test.go, same package)
// but uses a temp-file DB rather than db.MemoryDB, since log_trace exercises
// a.DataDir()-relative file writes that would otherwise land under a
// relative "data/" directory next to the test binary.
func newLogOpsRPCTestApp(t *testing.T) *app.App {
	t.Helper()
	a, err := app.NewApp(filepath.Join(t.TempDir(), "test.duckdb"))
	if err != nil {
		t.Fatalf("app.NewApp: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

// TestRegisterLogOpsMethods_DispatchEndToEnd verifies RegisterLogOpsMethods
// actually wires every method it claims to through the real Registry/Dispatch
// path (JSON param decode + optional paramModels validation gate), not just
// that the underlying *app.App methods work in isolation -- internal/app's
// own tests call those directly and never exercise this registration
// function or the JSON-RPC envelope at all.
func TestRegisterLogOpsMethods_DispatchEndToEnd(t *testing.T) {
	a := newLogOpsRPCTestApp(t)

	reg := NewRegistry()
	RegisterStubs(reg)
	RegisterLogOpsMethods(reg, a)

	for _, method := range []string{
		"delete_logs", "export_logs", "get_sample_lines", "update_source_parser",
		"get_fusion_config", "update_fusion_config", "get_fused_logs", "get_sample_logs",
		"update_log_comment", "read_file", "start_ssh_tail", "log_trace",
		"cleanup_ingestion_jobs", "get_ingestion_jobs", "get_log_distribution",
	} {
		if !reg.Has(method) {
			t.Errorf("method %q was not registered", method)
		}
	}

	// delete_logs: validated via paramModels["delete_logs"] (DeleteLogsRequest).
	params, _ := json.Marshal(models.DeleteLogsRequest{WorkspaceID: "ws-dispatch-test"})
	resp := reg.Dispatch(models.JSONRPCRequest{JSONRPC: "2.0", ID: 1, Method: "delete_logs", Params: params})
	if resp.Error != nil {
		t.Fatalf("delete_logs dispatch error: %+v", resp.Error)
	}
	m, ok := resp.Result.(map[string]any)
	if !ok || m["status"] != "success" {
		t.Fatalf("delete_logs result = %+v", resp.Result)
	}

	// get_sample_logs: no paramModels entry (matches Python having no
	// RPC_MODELS entry either) -- still must decode via Register + appHandler.
	params, _ = json.Marshal(models.GetSampleLogsRequest{WorkspaceID: "ws-dispatch-test", Limit: 5})
	resp = reg.Dispatch(models.JSONRPCRequest{JSONRPC: "2.0", ID: 2, Method: "get_sample_logs", Params: params})
	if resp.Error != nil {
		t.Fatalf("get_sample_logs dispatch error: %+v", resp.Error)
	}
	m, ok = resp.Result.(map[string]any)
	if !ok {
		t.Fatalf("get_sample_logs result type = %T", resp.Result)
	}
	if _, hasSamples := m["samples"]; !hasSamples {
		t.Errorf("get_sample_logs result missing 'samples' key: %+v", m)
	}

	// A malformed params payload on a paramModels-validated method must be
	// rejected with -32602 before the handler ever runs, exactly like every
	// other RegisterWithModel-wired method (see app_methods.go's doc
	// comment) -- confirms this registration reused the shared paramModels
	// map rather than skipping validation.
	resp = reg.Dispatch(models.JSONRPCRequest{JSONRPC: "2.0", ID: 3, Method: "delete_logs", Params: json.RawMessage(`{"workspace_id": 123}`)})
	if resp.Error == nil || resp.Error.Code != CodeInvalidParams {
		t.Fatalf("expected invalid-params error, got %+v", resp.Error)
	}
}

func TestExportLogs_DisabledOverHTTPTransport(t *testing.T) {
	a := newLogOpsRPCTestApp(t)

	// 1. Registry built with allowDiskExport=false rejects export_logs directly.
	httpReg := NewRegistry()
	RegisterStubs(httpReg)
	RegisterLogOpsMethodsForTransport(httpReg, a, false)

	canary := filepath.Join(a.ExportDir(), "http-direct.json")
	params, _ := json.Marshal(models.ExportLogsRequest{
		WorkspaceID: "ws-http",
		Filepath:    canary,
		Format:      "json",
	})
	resp := httpReg.Dispatch(models.JSONRPCRequest{JSONRPC: "2.0", ID: 10, Method: "export_logs", Params: params})
	if resp.Error == nil || resp.Error.Code != CodeMethodNotFound {
		t.Fatalf("expected CodeMethodNotFound for HTTP registry export_logs, got %+v", resp.Error)
	}
	if !strings.Contains(resp.Error.Message, "HTTP") {
		t.Errorf("error message = %q, want mention of HTTP", resp.Error.Message)
	}
	if _, err := os.Stat(canary); !os.IsNotExist(err) {
		t.Fatalf("canary file %q should not have been created", canary)
	}

	// 2. NewHTTPHandler blocks export_logs even if passed a stdio registry where
	// export_logs is registered, preventing both new file creation and truncation.
	stdioReg := NewRegistry()
	RegisterStubs(stdioReg)
	RegisterLogOpsMethods(stdioReg, a)
	srv := newSecuredTestServer(t, stdioReg, nil)

	createCanary := filepath.Join(t.TempDir(), "canary-create.json")
	reqBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      11,
		"method":  "export_logs",
		"params": map[string]any{
			"workspace_id": "default",
			"filepath":     createCanary,
			"format":       "json",
		},
	})
	httpResp := doAuthedPOST(t, srv.URL+"/rpc", reqBody, "http://localhost:5173")
	defer httpResp.Body.Close()

	if httpResp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", httpResp.StatusCode)
	}
	var decoded models.JSONRPCResponse
	if err := json.NewDecoder(httpResp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if decoded.Error == nil || decoded.Error.Code != CodeMethodNotFound {
		t.Fatalf("expected JSON-RPC MethodNotFound error over HTTP, got %+v", decoded.Error)
	}
	if _, err := os.Stat(createCanary); !os.IsNotExist(err) {
		t.Fatalf("createCanary %q must not be created over HTTP", createCanary)
	}

	// Also confirm an existing file inside ExportDir is not truncated over HTTP.
	if err := os.MkdirAll(a.ExportDir(), 0o750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	existingCanary := filepath.Join(a.ExportDir(), "canary-existing.csv")
	if err := os.WriteFile(existingCanary, []byte("precious-data"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	truncBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      12,
		"method":  "export_logs",
		"params": map[string]any{
			"workspace_id": "default",
			"filepath":     existingCanary,
			"format":       "csv",
			"overwrite":    true,
		},
	})
	truncResp := doAuthedPOST(t, srv.URL+"/rpc", truncBody, "")
	defer truncResp.Body.Close()

	var truncDecoded models.JSONRPCResponse
	if err := json.NewDecoder(truncResp.Body).Decode(&truncDecoded); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if truncDecoded.Error == nil || truncDecoded.Error.Code != CodeMethodNotFound {
		t.Fatalf("expected JSON-RPC MethodNotFound error over HTTP, got %+v", truncDecoded.Error)
	}
	got, err := os.ReadFile(existingCanary)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "precious-data" {
		t.Fatalf("existingCanary was modified over HTTP: %q", string(got))
	}
}

func TestExportLogs_AllowedOverStdioInExportDir(t *testing.T) {
	a := newLogOpsRPCTestApp(t)
	stdioReg := NewRegistry()
	RegisterStubs(stdioReg)
	RegisterLogOpsMethodsForTransport(stdioReg, a, true)

	outPath := filepath.Join(a.ExportDir(), "stdio-export.json")
	reqLine, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      20,
		"method":  "export_logs",
		"params": map[string]any{
			"workspace_id": "ws-stdio",
			"filepath":     outPath,
			"format":       "json",
		},
	})
	var out bytes.Buffer
	RunStdio(bytes.NewReader(append(reqLine, '\n')), &out, stdioReg)

	var resp models.JSONRPCResponse
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &resp); err != nil {
		t.Fatalf("unmarshal stdio response: %v (raw: %s)", err, out.String())
	}
	if resp.Error != nil {
		t.Fatalf("unexpected stdio error: %+v", resp.Error)
	}
	if _, err := os.Stat(outPath); err != nil {
		t.Fatalf("expected stdio export file to exist: %v", err)
	}
}
