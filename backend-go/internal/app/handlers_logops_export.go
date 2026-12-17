package app

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"loglensai/backend-go/internal/models"
)

const envAllowedExportDirs = "LOGLENS_EXPORT_DIRS"

// --- delete_logs ---

// DeleteLogs implements the delete_logs RPC method, mirroring db.py's
// LogDatabase.delete_logs (called directly by api.py's method_delete_logs,
// which takes no filter parameters despite what a first glance at "delete
// logs with an optional filter" might suggest -- Python's actual signature
// is `(workspace_id: str, source_id: str | None = None)`, no LLQL/structured
// filters at all). When source_id is given, the workspace's whole cluster
// cache is rebuilt from the surviving rows using a placeholder "Pattern
// <id>" template (losing the real Drain3 template text) -- a pre-existing
// simplification in the Python original, reproduced verbatim rather than
// "fixed" here.
func (a *App) DeleteLogs(req models.DeleteLogsRequest) (any, *models.RPCError) {
	sourceID := ""
	if req.SourceID != nil {
		sourceID = *req.SourceID
	}

	if sourceID != "" {
		if _, err := a.DB.Conn.Exec(`DELETE FROM logs WHERE workspace_id = ? AND source_id = ?`, req.WorkspaceID, sourceID); err != nil {
			return nil, &models.RPCError{Code: errInternal, Message: err.Error()}
		}
		if _, err := a.DB.Conn.Exec(`DELETE FROM clusters WHERE workspace_id = ?`, req.WorkspaceID); err != nil {
			return nil, &models.RPCError{Code: errInternal, Message: err.Error()}
		}
		if _, err := a.DB.Conn.Exec(`
			INSERT INTO clusters (workspace_id, cluster_id, template, count)
			SELECT workspace_id, cluster_id, 'Pattern ' || cluster_id, count(*)
			FROM logs WHERE workspace_id = ? AND cluster_id IS NOT NULL GROUP BY workspace_id, cluster_id
		`, req.WorkspaceID); err != nil {
			return nil, &models.RPCError{Code: errInternal, Message: err.Error()}
		}
	} else {
		if _, err := a.DB.Conn.Exec(`DELETE FROM logs WHERE workspace_id = ?`, req.WorkspaceID); err != nil {
			return nil, &models.RPCError{Code: errInternal, Message: err.Error()}
		}
		if _, err := a.DB.Conn.Exec(`DELETE FROM clusters WHERE workspace_id = ?`, req.WorkspaceID); err != nil {
			return nil, &models.RPCError{Code: errInternal, Message: err.Error()}
		}
	}

	return map[string]any{"status": "success"}, nil
}

// --- export_logs ---

// exportColumnOrder is the CSV header order export_logs writes, reconstructed
// from api.py's SQL SELECT clause behind _get_logs_internal/get_fused_logs
// (`l.*, c.count as _cluster_count, c.template as cluster_template,
// cluster_percent`, then `message` appended last by _hydrate_log) minus
// `_cluster_count` (api.py's CSV writer drops every key starting with "_").
// Python's dict preserves this exact insertion order naturally; Go's
// map[string]any (what getLogsInternal returns per row) does not, so this
// fixed list reconstructs the same visible column order deterministically
// rather than depending on Go map iteration order.
var exportColumnOrder = []string{
	"id", "workspace_id", "source_id", "line_id", "raw_text", "timestamp", "ingest_timestamp",
	"level", "cluster_id", "has_comment", "comment", "facets", "processed",
	"cluster_template", "cluster_percent", "message",
}

// ExportLogs implements the export_logs RPC method, mirroring api.py's
// App.method_export_logs while confining destination paths to the allowed
// exports directory and preventing symlink/traversal/overwrite abuse.
func (a *App) ExportLogs(req models.ExportLogsRequest) (any, *models.RPCError) {
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "json" {
		return nil, &models.RPCError{
			Code:    errInvalidParams,
			Message: fmt.Sprintf("unsupported export format %q: must be csv or json", req.Format),
		}
	}

	canonicalPath, rpcErr := a.validateExportPath(req.Filepath, format, req.Overwrite)
	if rpcErr != nil {
		return nil, rpcErr
	}

	var logs []map[string]any
	if req.FusionID != nil && *req.FusionID != "" {
		fusedReq := models.GetFusedLogsRequest{
			WorkspaceID: req.WorkspaceID,
			FusionID:    *req.FusionID,
			Offset:      0,
			Limit:       1000000,
			Filters:     req.Filters,
			Query:       req.Query,
			SortBy:      "id",
			SortOrder:   "DESC",
			StartTime:   req.StartTime,
			EndTime:     req.EndTime,
		}
		res, rpcErr := a.GetFusedLogs(fusedReq)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if m, ok := res.(map[string]any); ok {
			logs, _ = m["logs"].([]map[string]any)
		}
	} else {
		result := a.getLogsInternal(req.WorkspaceID, 0, 1000000, req.Filters, req.Query, "id", "DESC", nil, req.StartTime, req.EndTime)
		logs, _ = result["logs"].([]map[string]any)
	}

	var count int
	var err error
	if format == "csv" {
		count, err = writeLogsCSV(canonicalPath, logs, req.Overwrite)
	} else {
		count, err = writeLogsJSON(canonicalPath, logs, req.Overwrite)
	}
	if err != nil {
		return nil, &models.RPCError{Code: errInternal, Message: err.Error()}
	}

	return map[string]any{"status": "ok", "count": count}, nil
}

// validateExportPath canonicalizes and confines rawPath to the configured
// exports directory (or explicitly allowlisted export roots), rejecting empty
// paths, NUL bytes, ".." traversal segments, disallowed extensions, missing
// parent directories, symlinks, and unexpected overwrites.
func (a *App) validateExportPath(rawPath, format string, overwrite bool) (string, *models.RPCError) {
	if strings.TrimSpace(rawPath) == "" {
		return "", &models.RPCError{Code: errInvalidParams, Message: "export filepath is required"}
	}
	if strings.ContainsRune(rawPath, '\x00') {
		return "", &models.RPCError{Code: errInvalidParams, Message: "export filepath contains invalid NUL byte"}
	}
	if strings.HasSuffix(rawPath, "/") || strings.HasSuffix(rawPath, `\`) {
		return "", &models.RPCError{Code: errInvalidParams, Message: "export filepath must reference a file, not a directory"}
	}
	if hasParentTraversalSegment(rawPath) {
		return "", &models.RPCError{Code: errInvalidParams, Message: "export filepath must not contain '..' segments"}
	}

	cleaned := filepath.Clean(rawPath)
	if cleaned == "." || cleaned == string(filepath.Separator) {
		return "", &models.RPCError{Code: errInvalidParams, Message: "export filepath must reference a file"}
	}

	wantExt := "." + format
	if !strings.EqualFold(filepath.Ext(cleaned), wantExt) {
		return "", &models.RPCError{
			Code:    errInvalidParams,
			Message: fmt.Sprintf("export filepath must have %s extension for format %q", wantExt, format),
		}
	}

	defaultRoot, err := filepath.Abs(a.exportDir)
	if err != nil {
		return "", &models.RPCError{Code: errInternal, Message: fmt.Sprintf("resolving export directory: %v", err)}
	}
	if err := os.MkdirAll(defaultRoot, 0o750); err != nil {
		return "", &models.RPCError{Code: errInternal, Message: fmt.Sprintf("creating export directory: %v", err)}
	}

	candidate := cleaned
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(defaultRoot, candidate)
	}

	parentDir := filepath.Dir(candidate)
	baseName := filepath.Base(candidate)
	if baseName == "" || baseName == "." || baseName == ".." {
		return "", &models.RPCError{Code: errInvalidParams, Message: "export filepath has invalid filename"}
	}

	realParent, err := filepath.EvalSymlinks(parentDir)
	if err != nil {
		return "", &models.RPCError{
			Code:    errInvalidParams,
			Message: "export parent directory does not exist or cannot be resolved",
		}
	}
	realParent, err = filepath.Abs(realParent)
	if err != nil {
		return "", &models.RPCError{Code: errInternal, Message: fmt.Sprintf("resolving parent directory: %v", err)}
	}
	parentInfo, err := os.Stat(realParent)
	if err != nil || !parentInfo.IsDir() {
		return "", &models.RPCError{Code: errInvalidParams, Message: "export parent path is not a directory"}
	}

	allowedRoots := a.resolveAllowedExportRoots(defaultRoot)
	confined := false
	for _, root := range allowedRoots {
		if isPathWithinDir(root, realParent) {
			confined = true
			break
		}
	}
	if !confined {
		return "", &models.RPCError{
			Code:    errInvalidParams,
			Message: "export filepath must be inside the allowed exports directory",
		}
	}

	canonicalPath := filepath.Join(realParent, baseName)
	if info, err := os.Lstat(canonicalPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", &models.RPCError{Code: errInvalidParams, Message: "export filepath must not be a symlink"}
		}
		if info.IsDir() {
			return "", &models.RPCError{Code: errInvalidParams, Message: "export filepath must not be a directory"}
		}
		if !overwrite {
			return "", &models.RPCError{Code: errInvalidParams, Message: "export destination already exists"}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", &models.RPCError{Code: errInvalidParams, Message: fmt.Sprintf("cannot inspect export destination: %v", err)}
	}

	return canonicalPath, nil
}

func (a *App) resolveAllowedExportRoots(defaultRoot string) []string {
	candidates := make([]string, 0, 1+len(a.allowedExportDirs))
	candidates = append(candidates, defaultRoot)
	candidates = append(candidates, a.allowedExportDirs...)
	if envDirs := strings.TrimSpace(os.Getenv(envAllowedExportDirs)); envDirs != "" {
		for _, d := range filepath.SplitList(envDirs) {
			if trimmed := strings.TrimSpace(d); trimmed != "" {
				candidates = append(candidates, trimmed)
			}
		}
	}

	roots := make([]string, 0, len(candidates))
	for _, dir := range candidates {
		absDir, err := filepath.Abs(dir)
		if err != nil {
			continue
		}
		realDir, err := filepath.EvalSymlinks(absDir)
		if err != nil {
			continue
		}
		roots = append(roots, realDir)
	}
	return roots
}

func hasParentTraversalSegment(raw string) bool {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '/' || r == '\\'
	})
	for _, part := range parts {
		if part == ".." {
			return true
		}
	}
	return false
}

func isPathWithinDir(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// writeExportFileAtomically writes exported content to a temporary file in the
// validated parent directory and commits it to canonicalPath without following
// symlinks or silently truncating existing files unless overwrite is true.
func writeExportFileAtomically(canonicalPath string, overwrite bool, writeFn func(f *os.File) error) error {
	parentDir := filepath.Dir(canonicalPath)
	tmpFile, err := os.CreateTemp(parentDir, ".loglens-export-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := writeFn(tmpFile); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}

	if !overwrite {
		if err := os.Link(tmpPath, canonicalPath); err != nil {
			return err
		}
		_ = os.Remove(tmpPath)
		committed = true
		return nil
	}

	if info, err := os.Lstat(canonicalPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("export filepath must not be a symlink")
		}
		if info.IsDir() {
			return errors.New("export filepath must not be a directory")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if err := os.Rename(tmpPath, canonicalPath); err != nil {
		return err
	}
	committed = true
	return nil
}

// writeLogsCSV mirrors api.py's export_logs write_to_file CSV branch.
func writeLogsCSV(path string, logs []map[string]any, overwrite bool) (int, error) {
	err := writeExportFileAtomically(path, overwrite, func(f *os.File) error {
		if len(logs) == 0 {
			return nil
		}

		var header []string
		for _, col := range exportColumnOrder {
			if _, ok := logs[0][col]; ok {
				header = append(header, col)
			}
		}

		w := csv.NewWriter(f)
		w.UseCRLF = true
		if err := w.Write(header); err != nil {
			return err
		}
		for _, row := range logs {
			rec := make([]string, len(header))
			for i, col := range header {
				rec[i] = csvFieldValue(row[col])
			}
			if err := w.Write(rec); err != nil {
				return err
			}
		}
		w.Flush()
		return w.Error()
	})
	if err != nil {
		return 0, err
	}
	return len(logs), nil
}

// csvFieldValue formats one cell, mirroring the effective behavior of
// Python's csv module writing a raw value.
func csvFieldValue(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case bool:
		if t {
			return "True"
		}
		return "False"
	case map[string]any:
		b, _ := json.Marshal(t)
		return string(b)
	default:
		return fmt.Sprintf("%v", t)
	}
}

// writeLogsJSON mirrors api.py's export_logs JSON branch.
func writeLogsJSON(path string, logs []map[string]any, overwrite bool) (int, error) {
	if logs == nil {
		logs = []map[string]any{}
	}
	b, err := json.MarshalIndent(logs, "", "  ")
	if err != nil {
		return 0, err
	}
	err = writeExportFileAtomically(path, overwrite, func(f *os.File) error {
		_, writeErr := f.Write(b)
		return writeErr
	})
	if err != nil {
		return 0, err
	}
	return len(logs), nil
}
