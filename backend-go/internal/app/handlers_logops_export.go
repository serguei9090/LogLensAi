package app

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"loglensai/backend-go/internal/models"
)

const (
	envAllowedExportDirs = "LOGLENS_EXPORT_DIRS"
	exportRowLimit       = 1000000
	exportBufferSize     = 64 * 1024
)

var emptyFacetsJSON = json.RawMessage("{}")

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

// exportLogRow is the typed export projection matching the 17-key JSON schema
// produced by getLogsInternal/GetFusedLogs (fields ordered alphabetically to
// match Go's map[string]any JSON marshaling). Nullable columns use pointer
// types without omitempty so SQL NULL serializes as JSON null.
type exportLogRow struct {
	ClusterCount    *int64          `json:"_cluster_count"`
	ClusterID       *string         `json:"cluster_id"`
	ClusterPercent  *float64        `json:"cluster_percent"`
	ClusterTemplate *string         `json:"cluster_template"`
	Comment         *string         `json:"comment"`
	Facets          json.RawMessage `json:"facets"`
	HasComment      *bool           `json:"has_comment"`
	ID              int64           `json:"id"`
	IngestTimestamp *string         `json:"ingest_timestamp"`
	Level           *string         `json:"level"`
	LineID          *int64          `json:"line_id"`
	Message         string          `json:"message"`
	Processed       *bool           `json:"processed"`
	RawText         string          `json:"raw_text"`
	SourceID        *string         `json:"source_id"`
	Timestamp       *string         `json:"timestamp"`
	WorkspaceID     *string         `json:"workspace_id"`
}

// exportRowContext holds preloaded per-export metadata so each streamed row can
// be hydrated, shifted, and formatted in O(1) memory.
type exportRowContext struct {
	workspaceTotal  int64
	temporalOffsets map[string]int64
	fusionOffsets   map[string]int64
}

// ExportLogs implements the export_logs RPC method, mirroring api.py's
// App.method_export_logs while confining destination paths to the allowed
// exports directory, preventing symlink/traversal/overwrite abuse, and
// streaming matching rows directly from DuckDB into buffered CSV/JSON writers.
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

	var sourceIDs []string
	var fusionOffsets map[string]int64
	if req.FusionID != nil && *req.FusionID != "" {
		var err error
		sourceIDs, fusionOffsets, err = a.loadExportFusionConfig(req.WorkspaceID, *req.FusionID)
		if err != nil {
			return nil, &models.RPCError{Code: errInternal, Message: err.Error()}
		}
	}

	whereSQL, params, ok := a.buildLogsWhereClause(req.WorkspaceID, sourceIDs, req.Filters, req.Query, req.StartTime, req.EndTime)

	var rows *sql.Rows
	var rowCtx exportRowContext
	if ok {
		temporalOffsets, err := a.loadTemporalOffsets(req.WorkspaceID)
		if err != nil {
			return nil, &models.RPCError{Code: errInternal, Message: err.Error()}
		}
		workspaceTotal, err := a.queryWorkspaceLogCount(req.WorkspaceID)
		if err != nil {
			return nil, &models.RPCError{Code: errInternal, Message: err.Error()}
		}
		rowCtx = exportRowContext{
			workspaceTotal:  workspaceTotal,
			temporalOffsets: temporalOffsets,
			fusionOffsets:   fusionOffsets,
		}

		querySQL, queryParams := buildExportLogsQuery(whereSQL, params)
		rows, err = a.DB.Conn.Query(querySQL, queryParams...)
		if err != nil {
			return nil, &models.RPCError{Code: errInternal, Message: err.Error()}
		}
		defer rows.Close()
	}

	var count int
	err := writeExportFileAtomically(canonicalPath, req.Overwrite, func(bw *bufio.Writer) error {
		var streamErr error
		if format == "csv" {
			count, streamErr = a.streamExportCSV(bw, rows, rowCtx)
		} else {
			count, streamErr = a.streamExportJSON(bw, rows, rowCtx)
		}
		return streamErr
	})
	if err != nil {
		return nil, &models.RPCError{Code: errInternal, Message: err.Error()}
	}

	return map[string]any{"status": "ok", "count": count}, nil
}

func (a *App) loadExportFusionConfig(workspaceID, fusionID string) ([]string, map[string]int64, error) {
	fid := defaultFusionID(fusionID)
	rows, err := a.DB.Conn.Query(
		`SELECT source_id, tz_offset FROM fusion_configs WHERE workspace_id = ? AND fusion_id = ? AND enabled = TRUE`,
		workspaceID, fid,
	)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	enabledIDs := []string{}
	tzOffsets := map[string]int64{}
	for rows.Next() {
		var id string
		var tz int64
		if err := rows.Scan(&id, &tz); err != nil {
			return nil, nil, err
		}
		enabledIDs = append(enabledIDs, id)
		tzOffsets[id] = tz
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return enabledIDs, tzOffsets, nil
}

func (a *App) loadTemporalOffsets(workspaceID string) (map[string]int64, error) {
	rows, err := a.DB.Conn.Query(
		`SELECT source_id, offset_seconds FROM temporal_offsets WHERE workspace_id = ?`,
		workspaceID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	offsets := make(map[string]int64)
	for rows.Next() {
		var src string
		var off int64
		if err := rows.Scan(&src, &off); err != nil {
			return nil, err
		}
		offsets[src] = off
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return offsets, nil
}

func (a *App) queryWorkspaceLogCount(workspaceID string) (int64, error) {
	var total int64
	if err := a.DB.Conn.QueryRow(`SELECT count(*) FROM logs WHERE workspace_id = ?`, workspaceID).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

func buildExportLogsQuery(whereSQL string, params []any) (string, []any) {
	querySQL := fmt.Sprintf(`
		SELECT
			l.id,
			l.workspace_id,
			l.source_id,
			l.line_id,
			l.raw_text,
			l.timestamp,
			l.ingest_timestamp,
			l.level,
			l.cluster_id,
			l.has_comment,
			l.comment,
			CAST(l.facets AS VARCHAR) AS facets,
			l.processed,
			c.count AS _cluster_count,
			c.template AS cluster_template
		FROM logs l
		LEFT JOIN clusters c ON l.workspace_id = c.workspace_id AND l.cluster_id = c.cluster_id
		WHERE %s
		ORDER BY l.id DESC
		LIMIT ?`, whereSQL)

	queryParams := make([]any, 0, len(params)+1)
	queryParams = append(queryParams, params...)
	queryParams = append(queryParams, exportRowLimit)
	return querySQL, queryParams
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

// writeExportFileAtomically writes exported content through a 64 KiB buffered
// writer to a temporary file in the validated parent directory and commits it
// to canonicalPath without following symlinks or silently truncating existing
// files unless overwrite is true.
func writeExportFileAtomically(canonicalPath string, overwrite bool, writeFn func(bw *bufio.Writer) error) error {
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

	bw := bufio.NewWriterSize(tmpFile, exportBufferSize)
	if err := writeFn(bw); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := bw.Flush(); err != nil {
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

// exportRowScanner holds reusable sql.Null* scan targets and scratch buffers
// for O(1) streaming without per-row heap allocations for nullable fields.
type exportRowScanner struct {
	id              int64
	workspaceID     sql.NullString
	sourceID        sql.NullString
	lineID          sql.NullInt64
	rawText         sql.NullString
	timestamp       sql.NullString
	ingestTimestamp sql.NullString
	level           sql.NullString
	clusterID       sql.NullString
	hasComment      sql.NullBool
	comment         sql.NullString
	facets          sql.NullString
	processed       sql.NullBool
	clusterCount    sql.NullInt64
	clusterTemplate sql.NullString
	clusterPercent  float64
	shiftedTS       string
	facetsBuf       []byte
}

func (s *exportRowScanner) scanRow(a *App, rows *sql.Rows, ctx exportRowContext) (exportLogRow, error) {
	if err := rows.Scan(
		&s.id,
		&s.workspaceID,
		&s.sourceID,
		&s.lineID,
		&s.rawText,
		&s.timestamp,
		&s.ingestTimestamp,
		&s.level,
		&s.clusterID,
		&s.hasComment,
		&s.comment,
		&s.facets,
		&s.processed,
		&s.clusterCount,
		&s.clusterTemplate,
	); err != nil {
		return exportLogRow{}, err
	}

	row := exportLogRow{
		ID:     s.id,
		Facets: s.normalizeFacets(),
	}
	if s.workspaceID.Valid {
		row.WorkspaceID = &s.workspaceID.String
	}
	if s.sourceID.Valid {
		row.SourceID = &s.sourceID.String
	}
	if s.lineID.Valid {
		row.LineID = &s.lineID.Int64
	}
	if s.timestamp.Valid {
		row.Timestamp = &s.timestamp.String
	}
	if s.ingestTimestamp.Valid {
		row.IngestTimestamp = &s.ingestTimestamp.String
	}
	if s.level.Valid {
		row.Level = &s.level.String
	}
	if s.clusterID.Valid {
		row.ClusterID = &s.clusterID.String
	}
	if s.hasComment.Valid {
		row.HasComment = &s.hasComment.Bool
	}
	if s.comment.Valid {
		row.Comment = &s.comment.String
	}
	if s.processed.Valid {
		row.Processed = &s.processed.Bool
	}
	if s.clusterCount.Valid {
		row.ClusterCount = &s.clusterCount.Int64
		if ctx.workspaceTotal > 0 {
			s.clusterPercent = float64(s.clusterCount.Int64) * 100.0 / float64(ctx.workspaceTotal)
			row.ClusterPercent = &s.clusterPercent
		}
	}
	if s.clusterTemplate.Valid {
		row.ClusterTemplate = &s.clusterTemplate.String
	}

	// Fast-path hydration (mirrors hydrateLog in handlers_query.go).
	if s.rawText.Valid && s.rawText.String != "" {
		row.RawText = s.rawText.String
		row.Message = s.rawText.String
	} else if s.sourceID.Valid && s.sourceID.String != "" && s.lineID.Valid {
		if content, err := a.FastPath.GetLine(s.sourceID.String, s.lineID.Int64); err == nil {
			row.RawText = content
			row.Message = content
		} else {
			row.RawText = "<Missing log content>"
			row.Message = "<Missing log content>"
		}
	}

	// Apply temporal offsets, then fusion timezone offsets (matching
	// getLogsInternal -> applyTemporalOffsets followed by GetFusedLogs).
	if row.SourceID != nil && row.Timestamp != nil && *row.Timestamp != "" {
		if len(ctx.temporalOffsets) > 0 {
			if shift := ctx.temporalOffsets[*row.SourceID]; shift != 0 {
				if shifted, ok := shiftTimestamp(*row.Timestamp, shift); ok {
					s.shiftedTS = shifted
					row.Timestamp = &s.shiftedTS
				}
			}
		}
		if len(ctx.fusionOffsets) > 0 {
			if offset := ctx.fusionOffsets[*row.SourceID]; offset != 0 {
				if shifted, ok := shiftFusionTimestamp(*row.Timestamp, offset); ok {
					s.shiftedTS = shifted
					row.Timestamp = &s.shiftedTS
				}
			}
		}
	}

	return row, nil
}

func (s *exportRowScanner) normalizeFacets() json.RawMessage {
	if !s.facets.Valid {
		return emptyFacetsJSON
	}
	trimmed := strings.TrimSpace(s.facets.String)
	if trimmed == "" || trimmed[0] != '{' {
		return emptyFacetsJSON
	}
	s.facetsBuf = append(s.facetsBuf[:0], trimmed...)
	if !json.Valid(s.facetsBuf) {
		return emptyFacetsJSON
	}
	return s.facetsBuf
}

func normalizeExportFacets(raw sql.NullString) json.RawMessage {
	s := exportRowScanner{facets: raw}
	return s.normalizeFacets()
}

func formatCSVString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func formatCSVInt64(p *int64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatInt(*p, 10)
}

func formatCSVFloat64(p *float64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatFloat(*p, 'g', -1, 64)
}

func formatCSVBool(p *bool) string {
	if p == nil {
		return ""
	}
	if *p {
		return "True"
	}
	return "False"
}

// streamExportCSV streams rows directly into a CRLF CSV writer, writing the
// header on the first row (leaving empty exports at 0 bytes) and reusing a
// single record slice across all rows.
func (a *App) streamExportCSV(bw *bufio.Writer, rows *sql.Rows, ctx exportRowContext) (int, error) {
	if rows == nil {
		return 0, nil
	}

	cw := csv.NewWriter(bw)
	cw.UseCRLF = true

	var scanner exportRowScanner
	rec := make([]string, len(exportColumnOrder))
	count := 0

	for rows.Next() {
		row, err := scanner.scanRow(a, rows, ctx)
		if err != nil {
			return 0, err
		}
		if count == 0 {
			if err := cw.Write(exportColumnOrder); err != nil {
				return 0, err
			}
		}

		rec[0] = strconv.FormatInt(row.ID, 10)
		rec[1] = formatCSVString(row.WorkspaceID)
		rec[2] = formatCSVString(row.SourceID)
		rec[3] = formatCSVInt64(row.LineID)
		rec[4] = row.RawText
		rec[5] = formatCSVString(row.Timestamp)
		rec[6] = formatCSVString(row.IngestTimestamp)
		rec[7] = formatCSVString(row.Level)
		rec[8] = formatCSVString(row.ClusterID)
		rec[9] = formatCSVBool(row.HasComment)
		rec[10] = formatCSVString(row.Comment)
		rec[11] = string(row.Facets)
		rec[12] = formatCSVBool(row.Processed)
		rec[13] = formatCSVString(row.ClusterTemplate)
		rec[14] = formatCSVFloat64(row.ClusterPercent)
		rec[15] = row.Message

		if err := cw.Write(rec); err != nil {
			return 0, err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if count > 0 {
		cw.Flush()
		if err := cw.Error(); err != nil {
			return 0, err
		}
	}
	return count, nil
}

// streamExportJSON streams rows directly as a two-space-indented JSON array
// matching json.MarshalIndent([]exportLogRow, "", "  ") without buffering the
// full result set in memory.
func (a *App) streamExportJSON(bw *bufio.Writer, rows *sql.Rows, ctx exportRowContext) (int, error) {
	if rows == nil {
		if _, err := bw.WriteString("[]"); err != nil {
			return 0, err
		}
		return 0, nil
	}

	var scanner exportRowScanner
	var rawBuf, indentedBuf bytes.Buffer
	enc := json.NewEncoder(&rawBuf)
	count := 0

	for rows.Next() {
		row, err := scanner.scanRow(a, rows, ctx)
		if err != nil {
			return 0, err
		}

		rawBuf.Reset()
		if err := enc.Encode(&row); err != nil {
			return 0, err
		}
		rawBytes := bytes.TrimSuffix(rawBuf.Bytes(), []byte{'\n'})

		indentedBuf.Reset()
		if err := json.Indent(&indentedBuf, rawBytes, "  ", "  "); err != nil {
			return 0, err
		}

		if count == 0 {
			if _, err := bw.WriteString("[\n  "); err != nil {
				return 0, err
			}
		} else {
			if _, err := bw.WriteString(",\n  "); err != nil {
				return 0, err
			}
		}
		if _, err := bw.Write(indentedBuf.Bytes()); err != nil {
			return 0, err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	if count == 0 {
		if _, err := bw.WriteString("[]"); err != nil {
			return 0, err
		}
	} else {
		if _, err := bw.WriteString("\n]"); err != nil {
			return 0, err
		}
	}
	return count, nil
}
