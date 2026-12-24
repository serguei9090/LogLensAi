package app

import (
	"database/sql"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"loglensai/backend-go/internal/models"
)

// GetAnomalies implements the get_anomalies RPC method.
func (a *App) GetAnomalies(req models.GetAnomaliesRequest) (any, *models.RPCError) {
	query := `SELECT cluster_id, timestamp, z_score, current_rate FROM anomalies WHERE workspace_id = ?`
	args := []any{req.WorkspaceID}
	if req.TimeRange != nil && *req.TimeRange != "" {
		query += ` AND timestamp >= ?`
		args = append(args, *req.TimeRange)
	}
	query += ` ORDER BY timestamp DESC LIMIT 50`

	rows, err := a.DB.Conn.Query(query, args...)
	if err != nil {
		return nil, &models.RPCError{Code: errInternal, Message: err.Error()}
	}
	defer rows.Close()

	anomalies := []map[string]any{}
	for rows.Next() {
		var clusterID sql.NullString
		var ts any
		var zScore, currentRate sql.NullFloat64
		if scanErr := rows.Scan(&clusterID, &ts, &zScore, &currentRate); scanErr != nil {
			continue
		}
		anomalies = append(anomalies, map[string]any{
			"cluster_id":   clusterID.String,
			"timestamp":    formatAnyTimestamp(ts),
			"z_score":      zScore.Float64,
			"current_rate": currentRate.Float64,
		})
	}
	return map[string]any{"anomalies": anomalies}, nil
}

var (
	anomalyThrottleMu sync.Mutex
	anomalyLastRun    = map[string]time.Time{}
)

func anomalyThrottleKey(a *App, workspaceID string) string {
	return fmt.Sprintf("%p|%s", a, workspaceID)
}

// triggerAnomalyDetectionAsync launches anomaly detection in a throttled,
// non-overlapping background goroutine per workspace so dashboard reads never
// block on anomaly scans.
func (a *App) triggerAnomalyDetectionAsync(workspaceID string) {
	if a == nil || a.DB == nil {
		return
	}

	key := anomalyThrottleKey(a, workspaceID)
	anomalyThrottleMu.Lock()
	if last, ok := anomalyLastRun[key]; ok && time.Since(last) < 10*time.Second {
		anomalyThrottleMu.Unlock()
		return
	}
	anomalyThrottleMu.Unlock()

	a.anomalyMu.Lock()
	if a.anomalyClosed {
		a.anomalyMu.Unlock()
		return
	}
	if a.anomalyInFlight == nil {
		a.anomalyInFlight = make(map[string]bool)
	}
	if a.anomalyInFlight[workspaceID] {
		a.anomalyMu.Unlock()
		return
	}
	a.anomalyInFlight[workspaceID] = true
	stopCh := a.anomalyStopCh
	detectFn := a.anomalyDetectFn
	a.anomalyWg.Add(1)
	a.anomalyMu.Unlock()

	if detectFn == nil {
		detectFn = a.detectAnomalies
	}

	go func() {
		defer func() {
			a.anomalyMu.Lock()
			delete(a.anomalyInFlight, workspaceID)
			a.anomalyMu.Unlock()
			a.anomalyWg.Done()
		}()

		if stopCh != nil {
			select {
			case <-stopCh:
				return
			default:
			}
		}

		if err := detectFn(workspaceID); err != nil {
			log.Printf("[Anomalies] Failed to run async anomaly detection for workspace %q: %v", workspaceID, err)
		}
	}()
}

// stopAnomalyDetection prevents new background anomaly goroutines from starting
// and waits for all in-flight goroutines to finish before DB teardown.
func (a *App) stopAnomalyDetection() {
	if a == nil {
		return
	}
	a.anomalyMu.Lock()
	if !a.anomalyClosed {
		a.anomalyClosed = true
		if a.anomalyStopCh != nil {
			close(a.anomalyStopCh)
		}
	}
	a.anomalyMu.Unlock()

	a.anomalyWg.Wait()
}

func (a *App) anomalyStopping() bool {
	if a == nil {
		return false
	}
	a.anomalyMu.Lock()
	closed := a.anomalyClosed
	a.anomalyMu.Unlock()
	return closed
}

func (a *App) detectAnomalies(workspaceID string) error {
	key := anomalyThrottleKey(a, workspaceID)
	anomalyThrottleMu.Lock()
	if last, ok := anomalyLastRun[key]; ok && time.Since(last) < 10*time.Second {
		anomalyThrottleMu.Unlock()
		return nil
	}
	anomalyLastRun[key] = time.Now()
	anomalyThrottleMu.Unlock()

	if a.anomalyStopping() {
		return nil
	}

	conn := a.DB.Conn

	var refTimeRaw sql.NullString
	if workspaceID != "" {
		_ = conn.QueryRow(`SELECT max(timestamp) FROM logs WHERE workspace_id = ?`, workspaceID).Scan(&refTimeRaw)
	} else {
		_ = conn.QueryRow(`SELECT max(timestamp) FROM logs`).Scan(&refTimeRaw)
	}

	refTime := time.Now().UTC()
	if refTimeRaw.Valid && refTimeRaw.String != "" {
		if parsed, ok := parseAnomalyRefTime(refTimeRaw.String); ok {
			refTime = parsed
		}
	}

	tenMinsAgo := refTime.Add(-10 * time.Minute)
	dayAgo := refTime.Add(-24 * time.Hour)
	nowStr := refTime.Format("2006-01-02 15:04:05")
	tenMinsAgoStr := tenMinsAgo.Format("2006-01-02 15:04:05")
	dayAgoStr := dayAgo.Format("2006-01-02 15:04:05")
	dayAgoBucket := dayAgoStr[:13]
	tenMinsAgoBucket := tenMinsAgoStr[:13]

	if a.anomalyStopping() {
		return nil
	}

	// Compute 24h hourly bucket counts outside DB.WriteMu so the columnar
	// logs scan never stalls concurrent ApplyClusteringBatch commits.
	healQuery := `
		SELECT workspace_id, cluster_id, SUBSTRING(REPLACE(timestamp, 'T', ' '), 1, 13) as hr, count(*)
		FROM logs
		WHERE timestamp >= ? AND cluster_id IS NOT NULL`
	healArgs := []any{dayAgoStr}
	if workspaceID != "" {
		healQuery += ` AND workspace_id = ?`
		healArgs = append(healArgs, workspaceID)
	}
	healQuery += ` GROUP BY workspace_id, cluster_id, hr`

	hrows, err := conn.Query(healQuery, healArgs...)
	if err != nil {
		return fmt.Errorf("app: querying hourly_cluster_counts: %w", err)
	}

	var healedBuckets []hourlyBucketCount
	for hrows.Next() {
		var ws, cid, hr sql.NullString
		var cnt int64
		if scanErr := hrows.Scan(&ws, &cid, &hr, &cnt); scanErr != nil {
			hrows.Close()
			return fmt.Errorf("app: scanning hourly_cluster_counts: %w", scanErr)
		}
		if !ws.Valid || !cid.Valid || !hr.Valid || hr.String == "" {
			continue
		}
		healedBuckets = append(healedBuckets, hourlyBucketCount{
			workspaceID: ws.String,
			clusterID:   cid.String,
			hourBucket:  hr.String,
			count:       cnt,
		})
	}
	if err := hrows.Err(); err != nil {
		hrows.Close()
		return fmt.Errorf("app: iterating hourly_cluster_counts: %w", err)
	}
	hrows.Close()

	if a.anomalyStopping() {
		return nil
	}

	if len(healedBuckets) > 0 {
		if healErr := a.upsertHourlyClusterCounts(healedBuckets); healErr != nil {
			return fmt.Errorf("app: healing hourly_cluster_counts: %w", healErr)
		}
	}

	if a.anomalyStopping() {
		return nil
	}

	baselineQuery := `
		WITH hourly_counts AS (
			SELECT workspace_id, cluster_id, hour_bucket, count as cnt
			FROM hourly_cluster_counts
			WHERE hour_bucket >= ? AND hour_bucket < ? AND cluster_id IS NOT NULL`
	baselineArgs := []any{dayAgoBucket, tenMinsAgoBucket}
	if workspaceID != "" {
		baselineQuery += ` AND workspace_id = ?`
		baselineArgs = append(baselineArgs, workspaceID)
	}
	baselineQuery += `
		)
		SELECT workspace_id, cluster_id, avg(cnt) as mean, stddev_pop(cnt) as stddev
		FROM hourly_counts
		GROUP BY workspace_id, cluster_id
	`

	type baselineStat struct{ mean, stddev float64 }
	baselines := map[[2]string]baselineStat{}
	brows, err := conn.Query(baselineQuery, baselineArgs...)
	if err != nil {
		return fmt.Errorf("app: querying anomaly baseline: %w", err)
	}
	for brows.Next() {
		var ws, cid sql.NullString
		var mean, stddev sql.NullFloat64
		if scanErr := brows.Scan(&ws, &cid, &mean, &stddev); scanErr != nil {
			continue
		}
		sd := stddev.Float64
		if sd < 0.1 {
			sd = 0.1
		}
		baselines[[2]string{ws.String, cid.String}] = baselineStat{mean: mean.Float64, stddev: sd}
	}
	brows.Close()

	if a.anomalyStopping() {
		return nil
	}

	currentQuery := `
		SELECT workspace_id, cluster_id, CAST(count(*) AS FLOAT) * 6.0 as current_rate
		FROM logs
		WHERE timestamp >= ? AND cluster_id IS NOT NULL`
	currentArgs := []any{tenMinsAgoStr}
	if workspaceID != "" {
		currentQuery += ` AND workspace_id = ?`
		currentArgs = append(currentArgs, workspaceID)
	}
	currentQuery += ` GROUP BY workspace_id, cluster_id`

	crows, err := conn.Query(currentQuery, currentArgs...)
	if err != nil {
		return fmt.Errorf("app: querying current cluster rates: %w", err)
	}
	defer crows.Close()

	type detectedAnomaly struct {
		ws, cid string
		z, r, m float64
	}
	var toPersist []detectedAnomaly
	for crows.Next() {
		var ws, cid sql.NullString
		var rate sql.NullFloat64
		if scanErr := crows.Scan(&ws, &cid, &rate); scanErr != nil {
			continue
		}
		r := rate.Float64
		baseline, ok := baselines[[2]string{ws.String, cid.String}]
		if !ok {
			continue
		}

		z := (r - baseline.mean) / baseline.stddev
		if z > 3.0 && r > 5.0 {
			log.Printf("[Anomalies] workspace=%s cluster=%s z=%.2f rate=%.1f mean=%.1f", ws.String, cid.String, z, r, baseline.mean)
			toPersist = append(toPersist, detectedAnomaly{
				ws: ws.String, cid: cid.String, z: z, r: r, m: baseline.mean,
			})
		}
	}

	if len(toPersist) > 0 && !a.anomalyStopping() {
		a.DB.WriteMu.Lock()
		for _, item := range toPersist {
			if _, err := conn.Exec(
				`INSERT INTO anomalies (workspace_id, cluster_id, timestamp, z_score, current_rate, mean_rate) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
				item.ws, item.cid, nowStr, item.z, item.r, item.m,
			); err != nil {
				log.Printf("[Anomalies] failed to persist anomaly: %v", err)
			}
		}
		a.DB.WriteMu.Unlock()
	}

	return nil
}

type hourlyBucketCount struct {
	workspaceID string
	clusterID   string
	hourBucket  string
	count       int64
}

// upsertHourlyClusterCounts writes precomputed 24-hour bucket counts under
// DB.WriteMu in a single transaction, using GREATEST so a stale unlocked read
// never regresses a newer concurrent ApplyClusteringBatch increment.
func (a *App) upsertHourlyClusterCounts(buckets []hourlyBucketCount) error {
	if len(buckets) == 0 || a.anomalyStopping() {
		return nil
	}

	const batchSize = 500

	a.DB.WriteMu.Lock()
	defer a.DB.WriteMu.Unlock()

	tx, err := a.DB.Conn.Begin()
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op once committed

	for start := 0; start < len(buckets); start += batchSize {
		end := start + batchSize
		if end > len(buckets) {
			end = len(buckets)
		}
		chunk := buckets[start:end]

		var sb strings.Builder
		sb.WriteString(`INSERT INTO hourly_cluster_counts (workspace_id, cluster_id, hour_bucket, count) VALUES `)
		args := make([]any, 0, len(chunk)*4)
		for i, b := range chunk {
			if i > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(`(?, ?, ?, ?)`)
			args = append(args, b.workspaceID, b.clusterID, b.hourBucket, b.count)
		}
		sb.WriteString(` ON CONFLICT (workspace_id, cluster_id, hour_bucket) DO UPDATE SET count = GREATEST(hourly_cluster_counts.count, excluded.count)`)

		if _, err := tx.Exec(sb.String(), args...); err != nil {
			return fmt.Errorf("upsert batch [%d:%d]: %w", start, end, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

func parseAnomalyRefTime(raw string) (time.Time, bool) {
	normalized := strings.ReplaceAll(raw, "T", " ")
	normalized = strings.SplitN(normalized, "+", 2)[0]
	normalized = strings.SplitN(normalized, "Z", 2)[0]
	normalized = strings.TrimSpace(normalized)

	if strings.Contains(normalized, ".") {
		base := strings.SplitN(normalized, ".", 2)[0]
		if t, err := time.Parse("2006-01-02 15:04:05", base); err == nil {
			return t, true
		}
		return time.Time{}, false
	}
	if len(normalized) == 10 {
		if t, err := time.Parse("2006-01-02", normalized); err == nil {
			return t, true
		}
		return time.Time{}, false
	}
	if t, err := time.Parse("2006-01-02 15:04:05", normalized); err == nil {
		return t, true
	}
	return time.Time{}, false
}
