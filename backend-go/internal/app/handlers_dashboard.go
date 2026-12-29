package app

import (
	"database/sql"
	"log"
	"regexp"
	"sort"
	"strings"
	"time"

	"loglensai/backend-go/internal/models"
)

type dashboardBucket struct {
	delta     time.Duration
	format    string
	truncUnit string
}

var dashboardIntervals = map[string]dashboardBucket{
	"1 second":   {time.Second, "%Y-%m-%d %H:%M:%S", "second"},
	"5 seconds":  {5 * time.Second, "%Y-%m-%d %H:%M:%S", "second"},
	"15 seconds": {15 * time.Second, "%Y-%m-%d %H:%M:%S", "second"},
	"1 minute":   {time.Minute, "%Y-%m-%d %H:%M", "minute"},
	"5 minutes":  {5 * time.Minute, "%Y-%m-%d %H:%M", "minute"},
	"15 minutes": {15 * time.Minute, "%Y-%m-%d %H:%M", "minute"},
	"1 hour":     {time.Hour, "%Y-%m-%d %H:00", "hour"},
	"4 hours":    {4 * time.Hour, "%Y-%m-%d %H:00", "hour"},
	"12 hours":   {12 * time.Hour, "%Y-%m-%d %H:00", "hour"},
	"1 day":      {24 * time.Hour, "%Y-%m-%d", "day"},
	"30 days":    {30 * 24 * time.Hour, "%Y-%m", "month"},
}

func determineBucketInterval(durationSec float64) string {
	switch {
	case durationSec <= 10:
		return "1 second"
	case durationSec <= 60:
		return "5 seconds"
	case durationSec <= 600:
		return "15 seconds"
	case durationSec <= 3600:
		return "1 minute"
	case durationSec <= 14400:
		return "5 minutes"
	case durationSec <= 86400:
		return "15 minutes"
	case durationSec <= 259200:
		return "1 hour"
	case durationSec <= 604800:
		return "4 hours"
	case durationSec <= 2592000:
		return "12 hours"
	case durationSec <= 15552000:
		return "1 day"
	default:
		return "30 days"
	}
}

// GetDashboardStats implements the get_dashboard_stats RPC method.
func (a *App) GetDashboardStats(req models.GetDashboardStatsRequest) (any, *models.RPCError) {
	workspaceID := derefStr(req.WorkspaceID)
	sourceID := derefStr(req.SourceID)
	startTime := derefStr(req.StartTime)
	endTime := derefStr(req.EndTime)

	a.triggerAnomalyDetectionAsync(workspaceID)

	whereSQL, params, normStart := a.prepareDashboardWhere(workspaceID, sourceID, startTime, endTime, req.ActiveWorkspaceIDs)
	summary := a.fetchDashboardSummary(workspaceID, sourceID, startTime, endTime, req.ActiveWorkspaceIDs, whereSQL, params)

	var topClusters, topErrorClusters, timeSeries, sourceHeatmap []map[string]any
	if summary.totalLogs > 0 {
		topClusters, topErrorClusters = a.fetchDashboardClusters(whereSQL, params)
		timeSeries, sourceHeatmap = a.fetchTimeSeriesAndHeatmap(
			summary.bucketIntervalStr, summary.bucketFormat,
			whereSQL, params,
			startTime, endTime,
			summary.tsMinTime, summary.tsMaxTime,
		)
	} else {
		topClusters = []map[string]any{}
		topErrorClusters = []map[string]any{}
		sourceHeatmap = []map[string]any{}
		timeSeries = a.buildDashboardTimeSeries(
			nil, startTime, endTime,
			summary.tsMinTime, summary.tsMaxTime,
			summary.bucketIntervalStr, summary.bucketFormat,
		)
	}

	newPatternsCount := a.fetchPatternDrift(startTime, normStart)
	latestInsight := a.fetchLatestInsight(workspaceID)

	a.tailersMu.Lock()
	activeTailers := 0
	for _, t := range a.tailers {
		if t.Running() {
			activeTailers++
		}
	}
	a.tailersMu.Unlock()

	return map[string]any{
		"total_logs":         summary.totalLogs,
		"total_clusters":     summary.totalClusters,
		"level_counts":       summary.levelCounts,
		"top_clusters":       topClusters,
		"top_error_clusters": topErrorClusters,
		"time_series":        timeSeries,
		"source_heatmap":     sourceHeatmap,
		"latest_insight":     latestInsight,
		"new_patterns_count": newPatternsCount,
		"workspace_count":    summary.workspaceCount,
		"active_tailers":     activeTailers,
		"bucket_interval":    summary.bucketIntervalStr,
		"time_bounds": map[string]any{
			"min": summary.tsMinTime,
			"max": summary.tsMaxTime,
		},
	}, nil
}

func (a *App) prepareDashboardWhere(workspaceID, sourceID, startTime, endTime string, activeWorkspaceIDs []string) (string, []any, string) {
	var clauses []string
	var params []any
	normStart := ""

	if workspaceID != "" {
		clauses = append(clauses, "l.workspace_id = ?")
		params = append(params, workspaceID)
	} else if len(activeWorkspaceIDs) > 0 {
		placeholders := make([]string, len(activeWorkspaceIDs))
		for i, id := range activeWorkspaceIDs {
			placeholders[i] = "?"
			params = append(params, id)
		}
		clauses = append(clauses, "l.workspace_id IN ("+strings.Join(placeholders, ", ")+")")
	}
	if sourceID != "" {
		clauses = append(clauses, "l.source_id = ?")
		params = append(params, sourceID)
	}
	if startTime != "" {
		normStart = normalizeQueryTimestamp(startTime)
		clauses = append(clauses, "l.timestamp >= ?")
		params = append(params, normStart)
	}
	if endTime != "" {
		normEnd := normalizeQueryTimestamp(endTime)
		clauses = append(clauses, "l.timestamp <= ?")
		params = append(params, normEnd)
	}

	whereSQL := ""
	if len(clauses) > 0 {
		whereSQL = " WHERE " + strings.Join(clauses, " AND ")
	}
	return whereSQL, params, normStart
}

type dashboardSummary struct {
	bucketIntervalStr string
	bucketFormat      string
	tsMinTime         string
	tsMaxTime         string
	totalLogs         int64
	totalClusters     int64
	workspaceCount    int64
	levelCounts       map[string]int64
}

func resolveDashboardBucketParams(minRaw, maxRaw sql.NullString) (bucketIntervalStr, bucketFormat, tsMin, tsMax string) {
	bucketIntervalStr = "1 hour"
	bucketFormat = "%Y-%m-%d %H:00"
	if !minRaw.Valid || !maxRaw.Valid || minRaw.String == "" || maxRaw.String == "" {
		return
	}
	tsMin, tsMax = minRaw.String, maxRaw.String

	minDT, okMin := parseDashboardTimestamp(tsMin)
	maxDT, okMax := parseDashboardTimestamp(tsMax)
	if !okMin || !okMax {
		return
	}
	seconds := maxDT.Sub(minDT).Seconds()
	if seconds < 1 {
		seconds = 1
	}
	interval := determineBucketInterval(seconds)
	if cfg, ok := dashboardIntervals[interval]; ok {
		bucketIntervalStr = interval
		bucketFormat = cfg.format
	}
	return
}

const maxDashboardWorkspaceExistsTerms = 64

func buildDashboardSummaryQuery(filtered bool, whereSQL string) string {
	wsCountExpr := "COUNT(DISTINCT l.workspace_id)"
	if filtered {
		wsCountExpr = "CAST(0 AS BIGINT)"
	}
	return `
		SELECT
			GROUPING(l.level) AS is_total,
			l.level,
			COUNT(*) AS cnt,
			MIN(l.timestamp) AS min_ts,
			MAX(l.timestamp) AS max_ts,
			COUNT(DISTINCT l.cluster_id) AS total_clusters,
			` + wsCountExpr + ` AS workspace_count
		FROM logs l` + whereSQL + `
		GROUP BY GROUPING SETS ((), (l.level))`
}

func (a *App) fetchDashboardWorkspaceCount(activeWorkspaceIDs []string) int64 {
	if a.DB == nil || a.DB.Conn == nil {
		return 0
	}

	var query string
	var args []any

	if len(activeWorkspaceIDs) > 0 {
		uniqueIDs := make([]string, 0, len(activeWorkspaceIDs))
		seen := make(map[string]struct{}, len(activeWorkspaceIDs))
		for _, id := range activeWorkspaceIDs {
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			uniqueIDs = append(uniqueIDs, id)
		}

		if len(uniqueIDs) <= maxDashboardWorkspaceExistsTerms {
			terms := make([]string, len(uniqueIDs))
			args = make([]any, len(uniqueIDs))
			for i, id := range uniqueIDs {
				terms[i] = "CAST(EXISTS (SELECT 1 FROM logs WHERE workspace_id = ?) AS BIGINT)"
				args[i] = id
			}
			query = "SELECT " + strings.Join(terms, " + ")
		} else {
			placeholders := make([]string, len(uniqueIDs))
			args = make([]any, len(uniqueIDs))
			for i, id := range uniqueIDs {
				placeholders[i] = "?"
				args[i] = id
			}
			query = "SELECT COUNT(DISTINCT workspace_id) FROM logs WHERE workspace_id IN (" + strings.Join(placeholders, ", ") + ")"
		}
	} else {
		query = "SELECT COUNT(DISTINCT workspace_id) FROM logs"
	}

	var count int64
	if err := a.DB.Conn.QueryRow(query, args...).Scan(&count); err != nil {
		log.Printf("[Dashboard] Failed to fetch dashboard workspace count: %v", err)
		return 0
	}
	return count
}

// fetchDashboardSummary consolidates bucket time bounds, total logs, level
// counts, and distinct cluster count into a single scoped pass over logs using
// GROUPING SETS. When filters are active, workspace_count is fetched in a
// separate lightweight query so DuckDB can push WHERE predicates into the logs
// scan.
func (a *App) fetchDashboardSummary(workspaceID, sourceID, startTime, endTime string, activeWorkspaceIDs []string, whereSQL string, params []any) dashboardSummary {
	out := dashboardSummary{
		bucketIntervalStr: "1 hour",
		bucketFormat:      "%Y-%m-%d %H:00",
		levelCounts:       map[string]int64{},
	}

	filtered := workspaceID != "" || sourceID != "" || startTime != "" || endTime != ""
	query := buildDashboardSummaryQuery(filtered, whereSQL)

	rows, err := a.DB.Conn.Query(query, params...)
	if err != nil {
		log.Printf("[Dashboard] Failed to fetch dashboard summary: %v", err)
		return out
	}

	for rows.Next() {
		var isTotal int
		var level, minRaw, maxRaw sql.NullString
		var cnt, totalClusters, workspaceCount int64
		if err := rows.Scan(&isTotal, &level, &cnt, &minRaw, &maxRaw, &totalClusters, &workspaceCount); err != nil {
			continue
		}
		if isTotal == 1 {
			out.totalLogs = cnt
			out.totalClusters = totalClusters
			out.workspaceCount = workspaceCount
			out.bucketIntervalStr, out.bucketFormat, out.tsMinTime, out.tsMaxTime = resolveDashboardBucketParams(minRaw, maxRaw)
		} else if cnt > 0 {
			out.levelCounts[level.String] = cnt
		}
	}
	_ = rows.Close()

	if filtered {
		out.workspaceCount = a.fetchDashboardWorkspaceCount(activeWorkspaceIDs)
	}
	return out
}

func parseDashboardTimestamp(ts string) (time.Time, bool) {
	s := strings.ReplaceAll(strings.ReplaceAll(ts, "T", " "), "Z", "")
	if len(s) > 19 {
		s = s[:19]
	}
	t, err := time.Parse("2006-01-02 15:04:05", s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func formatBucketLayout(t time.Time, pattern string) string {
	layout := strings.NewReplacer(
		"%Y", "2006",
		"%m", "01",
		"%d", "02",
		"%H", "15",
		"%M", "04",
		"%S", "05",
	).Replace(pattern)
	return t.Format(layout)
}

func appendClusterWhere(whereSQL, extra string) string {
	if whereSQL == "" {
		return " WHERE " + extra
	}
	return whereSQL + " AND " + extra
}

type clusterTriageFields struct {
	category   string
	severity   float64
	isOutage   bool
	confidence float64
}

func (a *App) fetchClusterTriageBatch(clusterIDs []string) map[string]clusterTriageFields {
	out := make(map[string]clusterTriageFields, len(clusterIDs))
	if a.DB == nil || len(clusterIDs) == 0 {
		return out
	}

	placeholders := make([]string, len(clusterIDs))
	args := make([]any, len(clusterIDs))
	for i, id := range clusterIDs {
		placeholders[i] = "?"
		args[i] = id
	}

	rows, err := a.DB.Conn.Query(`
		SELECT cluster_id, category, severity, is_outage, confidence
		FROM cluster_triage
		WHERE cluster_id IN (`+strings.Join(placeholders, ", ")+`)
	`, args...)
	if err != nil {
		return out
	}
	defer rows.Close()

	for rows.Next() {
		var cid, cat string
		var sev, conf float64
		var isOutage bool
		if rows.Scan(&cid, &cat, &sev, &isOutage, &conf) == nil {
			if _, exists := out[cid]; !exists {
				out[cid] = clusterTriageFields{
					category:   cat,
					severity:   sev,
					isOutage:   isOutage,
					confidence: conf,
				}
			}
		}
	}
	return out
}

// fetchDashboardClusters computes both top clusters (LIMIT 10) and top error
// clusters (LIMIT 5) in a single pass over logs, joining clusters after
// aggregation and hydrating cluster_triage metadata in at most one batched query.
func (a *App) fetchDashboardClusters(whereSQL string, params []any) ([]map[string]any, []map[string]any) {
	topOut := []map[string]any{}
	errOut := []map[string]any{}

	query := `
		WITH agg AS (
			SELECT
				l.workspace_id,
				l.cluster_id,
				COUNT(*) AS total_count,
				COUNT(*) FILTER (WHERE l.level IN ('ERROR', 'FATAL', 'CRITICAL')) AS error_count
			FROM logs l` + appendClusterWhere(whereSQL, "l.cluster_id IS NOT NULL") + `
			GROUP BY l.workspace_id, l.cluster_id
		),
		named AS (
			SELECT
				COALESCE(c.template, 'Pattern ' || a.cluster_id) AS template,
				a.cluster_id,
				SUM(a.total_count) AS total_count,
				SUM(a.error_count) AS error_count
			FROM agg a
			LEFT JOIN clusters c ON a.workspace_id = c.workspace_id AND a.cluster_id = c.cluster_id
			GROUP BY template, a.cluster_id
		),
		ranked AS (
			SELECT
				template,
				cluster_id,
				total_count,
				error_count,
				ROW_NUMBER() OVER (ORDER BY total_count DESC) AS rn_total,
				CASE WHEN error_count > 0 THEN ROW_NUMBER() OVER (ORDER BY error_count DESC) ELSE 0 END AS rn_error
			FROM named
		)
		SELECT template, cluster_id, total_count, error_count, rn_total, rn_error
		FROM ranked
		WHERE rn_total <= 10 OR (error_count > 0 AND rn_error <= 5)`

	rows, err := a.DB.Conn.Query(query, params...)
	if err != nil {
		return topOut, errOut
	}
	defer rows.Close()

	type rankedEntry struct {
		rank      int64
		template  string
		clusterID string
		count     int64
	}
	var topRanked, errRanked []rankedEntry
	seenIDs := map[string]struct{}{}
	var uniqueIDs []string

	for rows.Next() {
		var template, clusterID sql.NullString
		var totalCount, errorCount, rnTotal, rnError int64
		if rows.Scan(&template, &clusterID, &totalCount, &errorCount, &rnTotal, &rnError) != nil {
			continue
		}
		if clusterID.Valid && clusterID.String != "" {
			if _, ok := seenIDs[clusterID.String]; !ok {
				seenIDs[clusterID.String] = struct{}{}
				uniqueIDs = append(uniqueIDs, clusterID.String)
			}
		}
		if rnTotal <= 10 {
			topRanked = append(topRanked, rankedEntry{
				rank:      rnTotal,
				template:  template.String,
				clusterID: clusterID.String,
				count:     totalCount,
			})
		}
		if errorCount > 0 && rnError <= 5 {
			errRanked = append(errRanked, rankedEntry{
				rank:      rnError,
				template:  template.String,
				clusterID: clusterID.String,
				count:     errorCount,
			})
		}
	}

	sort.Slice(topRanked, func(i, j int) bool { return topRanked[i].rank < topRanked[j].rank })
	sort.Slice(errRanked, func(i, j int) bool { return errRanked[i].rank < errRanked[j].rank })

	triageByCluster := a.fetchClusterTriageBatch(uniqueIDs)

	buildEntries := func(items []rankedEntry) []map[string]any {
		res := make([]map[string]any, 0, len(items))
		for _, item := range items {
			entry := map[string]any{
				"template":   item.template,
				"count":      item.count,
				"cluster_id": item.clusterID,
			}
			if tr, ok := triageByCluster[item.clusterID]; ok {
				entry["category"] = tr.category
				entry["severity"] = tr.severity
				entry["is_outage"] = tr.isOutage
				entry["confidence"] = tr.confidence
			}
			res = append(res, entry)
		}
		return res
	}

	return buildEntries(topRanked), buildEntries(errRanked)
}

func (a *App) hasClustersCreatedAtColumn() bool {
	a.clustersCreatedAtOnce.Do(func() {
		a.clustersCreatedAtProbes.Add(1)
		var hasCol int
		if err := a.DB.Conn.QueryRow(
			`SELECT count(*) FROM information_schema.columns WHERE table_name = 'clusters' AND column_name = 'created_at'`,
		).Scan(&hasCol); err == nil && hasCol > 0 {
			a.hasClustersCreatedAt = true
		}
	})
	return a.hasClustersCreatedAt
}

func (a *App) fetchPatternDrift(startTime, normStart string) int64 {
	if !a.hasClustersCreatedAtColumn() {
		return 0
	}
	var n int64
	if startTime != "" {
		_ = a.DB.Conn.QueryRow(`SELECT COUNT(*) FROM clusters WHERE created_at >= ?`, normStart).Scan(&n)
	} else {
		_ = a.DB.Conn.QueryRow(`SELECT COUNT(*) FROM clusters`).Scan(&n)
	}
	return n
}

var thinkTagRE = regexp.MustCompile(`(?s)<think>.*?</think>`)

func (a *App) fetchLatestInsight(workspaceID string) any {
	query := `SELECT m.content FROM ai_messages m JOIN ai_sessions s ON m.session_id = s.session_id WHERE m.role = 'assistant'`
	var args []any
	if workspaceID != "" {
		query += ` AND s.workspace_id = ?`
		args = append(args, workspaceID)
	}
	query += ` ORDER BY m.timestamp DESC LIMIT 1`

	var content sql.NullString
	if err := a.DB.Conn.QueryRow(query, args...).Scan(&content); err != nil || !content.Valid {
		return nil
	}
	clean := strings.TrimSpace(thinkTagRE.ReplaceAllString(content.String, ""))
	runes := []rune(clean)
	if len(runes) > 150 {
		return string(runes[:150]) + "..."
	}
	return clean
}

type dashboardTSRow struct {
	bucket string
	level  string
	count  int64
}

// fetchTimeSeriesAndHeatmap consolidates the time series (time_bucket with
// non-NULL timestamps) and source heatmap (strftime with TRY_CAST, joined to
// log_sources after aggregation) into a single filtered pass over logs.
// Grouping is performed on 8-byte TIMESTAMP values (time_bucket / date_trunc)
// so strftime only formats the aggregated bucket rows instead of every log row.
func (a *App) fetchTimeSeriesAndHeatmap(bucketIntervalStr, bucketFormat, whereSQL string, params []any, startTime, endTime, tsMinTime, tsMaxTime string) ([]map[string]any, []map[string]any) {
	heatmap := []map[string]any{}

	truncUnit := "hour"
	if cfg, ok := dashboardIntervals[bucketIntervalStr]; ok && cfg.truncUnit != "" {
		truncUnit = cfg.truncUnit
	}

	query := `
		WITH base AS (
			SELECT
				TRY_CAST(l.timestamp AS TIMESTAMP) AS parsed_ts,
				l.level,
				l.source_id
			FROM logs l` + whereSQL + `
		),
		bucketed AS (
			SELECT
				parsed_ts IS NOT NULL AS has_ts,
				time_bucket(INTERVAL '` + bucketIntervalStr + `', parsed_ts) AS ts_bucket,
				date_trunc('` + truncUnit + `', parsed_ts) AS hm_bucket,
				level,
				source_id
			FROM base
		),
		grouped AS (
			SELECT
				GROUPING(has_ts, ts_bucket, level) AS g_ts,
				has_ts,
				ts_bucket,
				level,
				hm_bucket,
				source_id,
				COUNT(*) AS cnt
			FROM bucketed
			GROUP BY GROUPING SETS (
				(has_ts, ts_bucket, level),
				(hm_bucket, source_id)
			)
		)
		SELECT
			g.g_ts,
			g.has_ts,
			strftime(g.ts_bucket, '` + bucketFormat + `') AS ts_bucket_str,
			g.level,
			strftime('` + bucketFormat + `', g.hm_bucket) AS hm_bucket_str,
			g.source_id,
			s.name AS source_name,
			g.cnt
		FROM grouped g
		LEFT JOIN log_sources s ON g.g_ts != 0 AND g.source_id = s.id
		ORDER BY g.g_ts ASC, hm_bucket_str ASC`

	rows, err := a.DB.Conn.Query(query, params...)
	if err != nil {
		return []map[string]any{}, heatmap
	}
	defer rows.Close()

	var rawTS []dashboardTSRow
	for rows.Next() {
		var gTS int
		var hasTS sql.NullBool
		var tsBucket, level, hmBucket, sourceID, sourceName sql.NullString
		var cnt int64
		if rows.Scan(&gTS, &hasTS, &tsBucket, &level, &hmBucket, &sourceID, &sourceName, &cnt) != nil {
			continue
		}
		if gTS == 0 {
			if hasTS.Valid && hasTS.Bool {
				rawTS = append(rawTS, dashboardTSRow{
					bucket: tsBucket.String,
					level:  level.String,
					count:  cnt,
				})
			}
		} else {
			heatmap = append(heatmap, map[string]any{
				"timestamp":   hmBucket.String,
				"source_id":   sourceID.String,
				"source_name": sourceName.String,
				"count":       cnt,
			})
		}
	}

	timeSeries := a.buildDashboardTimeSeries(rawTS, startTime, endTime, tsMinTime, tsMaxTime, bucketIntervalStr, bucketFormat)
	return timeSeries, heatmap
}

func (a *App) buildDashboardFilledSlots(startTime, endTime, tsMinTime, tsMaxTime, bucketIntervalStr, bucketFormat string) []string {
	delta := time.Hour
	format := bucketFormat
	if cfg, ok := dashboardIntervals[bucketIntervalStr]; ok {
		delta = cfg.delta
		format = cfg.format
	}

	tsMin := startTime
	if tsMin == "" {
		tsMin = tsMinTime
	}
	tsMax := endTime
	if tsMax == "" {
		tsMax = tsMaxTime
	}
	if tsMin == "" || tsMax == "" {
		return nil
	}

	curDT, okS := parseDashboardTimestamp(tsMin)
	endDT, okE := parseDashboardTimestamp(tsMax)
	if !okS || !okE {
		return nil
	}

	if delta > 0 {
		epoch := time.Unix(0, 0).UTC()
		elapsed := curDT.Sub(epoch)
		floored := (elapsed / delta) * delta
		curDT = epoch.Add(floored)
	}

	var slots []string
	for !curDT.After(endDT) && len(slots) < 500 {
		slot := formatBucketLayout(curDT, format)
		if len(slot) == 13 {
			slot += ":00"
		}
		slots = append(slots, slot)
		curDT = curDT.Add(delta)
	}
	return slots
}

func (a *App) buildDashboardTimeSeries(raw []dashboardTSRow, startTime, endTime, tsMinTime, tsMaxTime, bucketIntervalStr, bucketFormat string) []map[string]any {
	pivot := map[string]map[string]any{}
	for _, r := range raw {
		key := r.bucket
		if len(key) == 13 {
			key += ":00"
		}
		entry, ok := pivot[key]
		if !ok {
			entry = map[string]any{"timestamp": key}
			pivot[key] = entry
		}
		level := r.level
		if level == "" {
			level = "UNKNOWN"
		}
		entry[level] = r.count
	}

	emptyLevels := []string{"DEBUG", "INFO", "WARN", "ERROR"}
	slots := a.buildDashboardFilledSlots(startTime, endTime, tsMinTime, tsMaxTime, bucketIntervalStr, bucketFormat)

	full := map[string]map[string]any{}
	if len(slots) > 0 {
		for _, slot := range slots {
			entry := map[string]any{"timestamp": slot}
			for _, l := range emptyLevels {
				entry[l] = int64(0)
			}
			full[slot] = entry
		}
		for key, data := range pivot {
			if existing, ok := full[key]; ok {
				for k, v := range data {
					existing[k] = v
				}
			} else {
				entry := map[string]any{"timestamp": key}
				for _, l := range emptyLevels {
					entry[l] = int64(0)
				}
				for k, v := range data {
					entry[k] = v
				}
				full[key] = entry
			}
		}
	} else {
		full = pivot
	}

	keys := make([]string, 0, len(full))
	for k := range full {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	result := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		result = append(result, full[k])
	}
	return result
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
