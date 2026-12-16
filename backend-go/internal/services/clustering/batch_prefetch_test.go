package clustering

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"loglensai/backend-go/internal/db"
	"loglensai/backend-go/internal/drain3"
	"loglensai/backend-go/internal/metadata"
)

type countingResolver struct {
	mu           sync.Mutex
	rulesByWs    map[string][]metadata.Rule
	parserBySrc  map[sourceKey]resolvedParserConfig
	rulesCalls   atomic.Int64
	parserCalls  atomic.Int64
	rulesPerWs   map[string]int
	parserPerSrc map[sourceKey]int
}

func newCountingResolver() *countingResolver {
	return &countingResolver{
		rulesByWs:    make(map[string][]metadata.Rule),
		parserBySrc:  make(map[sourceKey]resolvedParserConfig),
		rulesPerWs:   make(map[string]int),
		parserPerSrc: make(map[sourceKey]int),
	}
}

func (c *countingResolver) RulesFor(workspaceID string) []metadata.Rule {
	c.rulesCalls.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rulesPerWs[workspaceID]++
	return c.rulesByWs[workspaceID]
}

func (c *countingResolver) ParserConfigFor(workspaceID, sourceID string) (*metadata.ParserConfig, float64) {
	c.parserCalls.Add(1)
	sk := sourceKey{workspace: workspaceID, source: sourceID}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.parserPerSrc[sk]++
	pc := c.parserBySrc[sk]
	return pc.config, pc.tzOffset
}

func insertLogWithFacets(t *testing.T, d *db.DB, workspaceID, sourceID, rawText, facetsJSON string) int64 {
	t.Helper()
	var id int64
	err := d.Conn.QueryRow(
		`INSERT INTO logs (workspace_id, source_id, raw_text, facets, processed)
		 VALUES (?, ?, ?, ?, FALSE) RETURNING id`,
		workspaceID, sourceID, rawText, facetsJSON,
	).Scan(&id)
	if err != nil {
		t.Fatalf("inserting log row with facets: %v", err)
	}
	return id
}

// TestProcessBatch_PrefetchesConfigsOnceSingleWorkspaceSource verifies that
// processing a multi-row batch spanning both train and tag phases for a single
// workspace and source invokes the miner provider, RulesFor, and
// ParserConfigFor exactly once each.
func TestProcessBatch_PrefetchesConfigsOnceSingleWorkspaceSource(t *testing.T) {
	d := openTestDB(t)
	miner, err := drain3.NewMiner(drain3.DefaultConfig())
	if err != nil {
		t.Fatalf("NewMiner: %v", err)
	}

	const ws, src = "ws-single", "src-single"
	total := TrainSampleSize + 100

	tx, err := d.Conn.Begin()
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	stmt, err := tx.Prepare(`INSERT INTO logs (workspace_id, source_id, raw_text, processed) VALUES (?, ?, ?, FALSE)`)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	for i := 0; i < total; i++ {
		line := fmt.Sprintf("2026-08-14 10:00:00 INFO Request served req=r%d", i)
		if _, err := stmt.Exec(ws, src, line); err != nil {
			t.Fatalf("insert row %d: %v", i, err)
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	enabled := true
	resolver := newCountingResolver()
	resolver.rulesByWs[ws] = []metadata.Rule{
		{Name: "req", Regex: `req=(?P<req>r\d+)`, Enabled: &enabled},
	}

	var minerCalls atomic.Int64
	minerProvider := func(workspaceID string) (*drain3.Miner, error) {
		minerCalls.Add(1)
		return miner, nil
	}

	w := NewWorker(d, nil, NewMetadataAdapter(resolver), minerProvider, total, time.Second, 4)

	processed, err := w.processBatch(total)
	if err != nil {
		t.Fatalf("processBatch: %v", err)
	}
	if processed != total {
		t.Fatalf("processed = %d, want %d", processed, total)
	}

	if got := minerCalls.Load(); got != 1 {
		t.Errorf("miner provider called %d times, want 1", got)
	}
	if got := resolver.rulesCalls.Load(); got != 1 {
		t.Errorf("RulesFor called %d times, want 1", got)
	}
	if got := resolver.parserCalls.Load(); got != 1 {
		t.Errorf("ParserConfigFor called %d times, want 1", got)
	}

	var unprocessed int
	if err := d.Conn.QueryRow(`SELECT COUNT(*) FROM logs WHERE processed = FALSE`).Scan(&unprocessed); err != nil {
		t.Fatalf("counting unprocessed: %v", err)
	}
	if unprocessed != 0 {
		t.Errorf("unprocessed = %d, want 0", unprocessed)
	}
}

// TestProcessBatch_PrefetchesConfigsMultiWorkspaceMultiSource verifies that a
// batch with W unique workspaces and S unique (workspace, source) pairs calls
// w.miners and RulesFor W times and ParserConfigFor S times.
func TestProcessBatch_PrefetchesConfigsMultiWorkspaceMultiSource(t *testing.T) {
	d := openTestDB(t)

	pairs := []sourceKey{
		{workspace: "ws1", source: "srcA"},
		{workspace: "ws1", source: "srcB"},
		{workspace: "ws2", source: "srcA"},
		{workspace: "ws2", source: "srcC"},
		{workspace: "ws3", source: "srcD"},
	}
	const wantWorkspaces = 3
	wantSources := len(pairs)

	miners := map[string]*drain3.Miner{}
	for _, ws := range []string{"ws1", "ws2", "ws3"} {
		m, err := drain3.NewMiner(drain3.DefaultConfig())
		if err != nil {
			t.Fatalf("NewMiner(%s): %v", ws, err)
		}
		miners[ws] = m
	}

	// Insert enough rows across all pairs so both train and tag phases see every pair.
	total := TrainSampleSize + 100
	tx, err := d.Conn.Begin()
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	stmt, err := tx.Prepare(`INSERT INTO logs (workspace_id, source_id, raw_text, processed) VALUES (?, ?, ?, FALSE)`)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	for i := 0; i < total; i++ {
		p := pairs[i%len(pairs)]
		line := fmt.Sprintf("2026-08-14 10:00:00 INFO Worker event %d from %s", i, p.source)
		if _, err := stmt.Exec(p.workspace, p.source, line); err != nil {
			t.Fatalf("insert row %d: %v", i, err)
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	resolver := newCountingResolver()
	var minerCalls atomic.Int64
	var minerMu sync.Mutex
	minerPerWs := map[string]int{}
	minerProvider := func(workspaceID string) (*drain3.Miner, error) {
		minerCalls.Add(1)
		minerMu.Lock()
		minerPerWs[workspaceID]++
		minerMu.Unlock()
		return miners[workspaceID], nil
	}

	w := NewWorker(d, nil, NewMetadataAdapter(resolver), minerProvider, total, time.Second, 4)

	processed, err := w.processBatch(total)
	if err != nil {
		t.Fatalf("processBatch: %v", err)
	}
	if processed != total {
		t.Fatalf("processed = %d, want %d", processed, total)
	}

	if got := minerCalls.Load(); got != wantWorkspaces {
		t.Errorf("miner provider called %d times, want %d (per-ws: %v)", got, wantWorkspaces, minerPerWs)
	}
	if got := resolver.rulesCalls.Load(); got != wantWorkspaces {
		t.Errorf("RulesFor called %d times, want %d (per-ws: %v)", got, wantWorkspaces, resolver.rulesPerWs)
	}
	if got := resolver.parserCalls.Load(); got != int64(wantSources) {
		t.Errorf("ParserConfigFor called %d times, want %d (per-src: %v)", got, wantSources, resolver.parserPerSrc)
	}
}

// TestProcessBatch_MinerLookupErrorIsolatedPerWorkspace verifies that a miner
// lookup error (or nil miner) for one workspace marks only that workspace's
// rows with errorUpdate (preserving existing facets) while other workspaces
// cluster normally across both train and tag phases.
func TestProcessBatch_MinerLookupErrorIsolatedPerWorkspace(t *testing.T) {
	d := openTestDB(t)
	okMiner, err := drain3.NewMiner(drain3.DefaultConfig())
	if err != nil {
		t.Fatalf("NewMiner: %v", err)
	}

	// Interleave rows across 3 workspaces so all 3 appear in both train and tag phases.
	total := TrainSampleSize + 60
	var okIDs, errIDs, nilIDs []int64
	for i := 0; i < total; i++ {
		switch i % 3 {
		case 0:
			id := insertLogWithFacets(t, d, "ws-ok", "src1", "2026-08-14 10:00:00 INFO Healthy event "+strconv.Itoa(i), `{"env":"prod"}`)
			okIDs = append(okIDs, id)
		case 1:
			id := insertLogWithFacets(t, d, "ws-err", "src1", "2026-08-14 10:00:00 INFO Failing event "+strconv.Itoa(i), `{"keep":"err-ws"}`)
			errIDs = append(errIDs, id)
		case 2:
			id := insertLogWithFacets(t, d, "ws-nil", "src1", "2026-08-14 10:00:00 INFO Nil miner event "+strconv.Itoa(i), `{"keep":"nil-ws"}`)
			nilIDs = append(nilIDs, id)
		}
	}

	var minerCalls atomic.Int64
	minerProvider := func(workspaceID string) (*drain3.Miner, error) {
		minerCalls.Add(1)
		switch workspaceID {
		case "ws-ok":
			return okMiner, nil
		case "ws-err":
			return nil, errors.New("boom: drain state corrupted")
		case "ws-nil":
			return nil, nil
		default:
			return nil, fmt.Errorf("unexpected workspace %q", workspaceID)
		}
	}

	resolver := newCountingResolver()
	w := NewWorker(d, nil, NewMetadataAdapter(resolver), minerProvider, total, time.Second, 4)

	processed, err := w.processBatch(total)
	if err != nil {
		t.Fatalf("processBatch: %v", err)
	}
	if processed != total {
		t.Fatalf("processed = %d, want %d", processed, total)
	}
	if got := minerCalls.Load(); got != 3 {
		t.Errorf("miner provider called %d times, want 3", got)
	}

	for _, id := range okIDs {
		var level, clusterID sql.NullString
		var processedFlag bool
		if err := d.Conn.QueryRow(`SELECT level, cluster_id, processed FROM logs WHERE id = ?`, id).
			Scan(&level, &clusterID, &processedFlag); err != nil {
			t.Fatalf("querying ok row %d: %v", id, err)
		}
		if !processedFlag || !clusterID.Valid || level.String != "INFO" {
			t.Errorf("ok row %d = (processed=%v, level=%v, cluster=%v), want processed=true level=INFO cluster!=nil", id, processedFlag, level, clusterID)
		}
	}

	checkErrorRows := func(label string, ids []int64, wantFacets string) {
		for _, id := range ids {
			var level, clusterID, facets sql.NullString
			var processedFlag bool
			if err := d.Conn.QueryRow(`SELECT level, cluster_id, CAST(facets AS VARCHAR), processed FROM logs WHERE id = ?`, id).
				Scan(&level, &clusterID, &facets, &processedFlag); err != nil {
				t.Fatalf("querying %s row %d: %v", label, id, err)
			}
			if !processedFlag || level.String != "ERROR" || clusterID.Valid {
				t.Errorf("%s row %d = (processed=%v, level=%v, cluster=%v), want processed=true level=ERROR cluster=NULL", label, id, processedFlag, level, clusterID)
			}
			if facets.String != wantFacets {
				t.Errorf("%s row %d facets = %q, want %q", label, id, facets.String, wantFacets)
			}
		}
	}
	checkErrorRows("ws-err", errIDs, `{"keep":"err-ws"}`)
	checkErrorRows("ws-nil", nilIDs, `{"keep":"nil-ws"}`)
}

// TestProcessBatch_ConfigUpdatesTakeEffectOnNextBatch verifies that per-batch
// prefetched configs are discarded when processBatch returns, so updating facet
// rules or parser config between two batches takes effect immediately on the
// next batch.
func TestProcessBatch_ConfigUpdatesTakeEffectOnNextBatch(t *testing.T) {
	d := openTestDB(t)
	miner, err := drain3.NewMiner(drain3.DefaultConfig())
	if err != nil {
		t.Fatalf("NewMiner: %v", err)
	}

	const ws, src = "ws-update", "src-update"
	enabled := true
	resolver := newCountingResolver()
	resolver.rulesByWs[ws] = []metadata.Rule{
		{Name: "tag_v1", Regex: `val=(?P<tag_v1>\w+)`, Enabled: &enabled},
	}
	resolver.parserBySrc[sourceKey{workspace: ws, source: src}] = resolvedParserConfig{
		config:   &metadata.ParserConfig{},
		tzOffset: 0,
	}

	w := NewWorker(d, nil, NewMetadataAdapter(resolver), singleMinerProvider(miner), 500, time.Second, 2)

	// Batch 1 with initial config.
	id1 := insertLog(t, d, ws, src, nil, strPtr("2026-08-14 10:00:00 INFO First batch val=alpha"))
	if _, err := w.processBatch(500); err != nil {
		t.Fatalf("batch 1: %v", err)
	}

	var ts1, facets1 string
	if err := d.Conn.QueryRow(`SELECT CAST(timestamp AS VARCHAR), CAST(facets AS VARCHAR) FROM logs WHERE id = ?`, id1).
		Scan(&ts1, &facets1); err != nil {
		t.Fatalf("querying batch 1 row: %v", err)
	}
	var f1 map[string]string
	if err := json.Unmarshal([]byte(facets1), &f1); err != nil {
		t.Fatalf("unmarshal batch 1 facets: %v", err)
	}
	if f1["tag_v1"] != "alpha" {
		t.Fatalf("batch 1 facets = %v, want tag_v1=alpha", f1)
	}
	if ts1 != "2026-08-14 10:00:00.000" {
		t.Fatalf("batch 1 timestamp = %q, want 2026-08-14 10:00:00.000", ts1)
	}

	// Update facet rules and parser config tzOffset between batches.
	resolver.mu.Lock()
	resolver.rulesByWs[ws] = []metadata.Rule{
		{Name: "tag_v2", Regex: `val=(?P<tag_v2>\w+)`, Enabled: &enabled},
	}
	resolver.parserBySrc[sourceKey{workspace: ws, source: src}] = resolvedParserConfig{
		config:   &metadata.ParserConfig{},
		tzOffset: 2.0,
	}
	resolver.mu.Unlock()

	// Batch 2 should immediately pick up the updated rules and tzOffset.
	id2 := insertLog(t, d, ws, src, nil, strPtr("2026-08-14 10:00:00 INFO Second batch val=beta"))
	if _, err := w.processBatch(500); err != nil {
		t.Fatalf("batch 2: %v", err)
	}

	var ts2, facets2 string
	if err := d.Conn.QueryRow(`SELECT CAST(timestamp AS VARCHAR), CAST(facets AS VARCHAR) FROM logs WHERE id = ?`, id2).
		Scan(&ts2, &facets2); err != nil {
		t.Fatalf("querying batch 2 row: %v", err)
	}
	var f2 map[string]string
	if err := json.Unmarshal([]byte(facets2), &f2); err != nil {
		t.Fatalf("unmarshal batch 2 facets: %v", err)
	}
	if f2["tag_v2"] != "beta" {
		t.Fatalf("batch 2 facets = %v, want tag_v2=beta", f2)
	}
	if _, hasOld := f2["tag_v1"]; hasOld {
		t.Fatalf("batch 2 facets unexpectedly contained stale tag_v1: %v", f2)
	}
	if ts2 != "2026-08-14 12:00:00.000" {
		t.Fatalf("batch 2 timestamp = %q, want 2026-08-14 12:00:00.000 (+2h tzOffset)", ts2)
	}

	if got := resolver.rulesCalls.Load(); got != 2 {
		t.Errorf("RulesFor called %d times across 2 batches, want 2", got)
	}
	if got := resolver.parserCalls.Load(); got != 2 {
		t.Errorf("ParserConfigFor called %d times across 2 batches, want 2", got)
	}
}

// TestProcessBatch_ExistingFacetsWinOnCollisionAcrossTrainAndTag verifies that
// batch-scoped metadata extraction preserves existing-facet precedence on key
// collisions in both the sequential train phase and the parallel tag phase.
func TestProcessBatch_ExistingFacetsWinOnCollisionAcrossTrainAndTag(t *testing.T) {
	d := openTestDB(t)
	miner, err := drain3.NewMiner(drain3.DefaultConfig())
	if err != nil {
		t.Fatalf("NewMiner: %v", err)
	}

	const ws, src = "ws-facets", "src-facets"
	enabled := true
	resolver := newCountingResolver()
	resolver.rulesByWs[ws] = []metadata.Rule{
		{Name: "code", Regex: `code=(?P<code>\d+)`, Enabled: &enabled},
		{Name: "region", Regex: `region=(?P<region>\w+)`, Enabled: &enabled},
	}

	total := TrainSampleSize + 20
	var ids []int64
	for i := 0; i < total; i++ {
		id := insertLogWithFacets(t, d, ws, src, "2026-08-14 10:00:00 ERROR request failed code=500 region=us", `{"code":"PRESERVED"}`)
		ids = append(ids, id)
	}

	w := NewWorker(d, nil, NewMetadataAdapter(resolver), singleMinerProvider(miner), total, time.Second, 4)
	if _, err := w.processBatch(total); err != nil {
		t.Fatalf("processBatch: %v", err)
	}

	// Spot-check first (train phase) and last (tag phase) rows.
	for _, idx := range []int{0, total - 1} {
		var raw string
		if err := d.Conn.QueryRow(`SELECT CAST(facets AS VARCHAR) FROM logs WHERE id = ?`, ids[idx]).Scan(&raw); err != nil {
			t.Fatalf("querying row %d: %v", ids[idx], err)
		}
		var got map[string]string
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatalf("unmarshal facets for row %d: %v", ids[idx], err)
		}
		if got["code"] != "PRESERVED" {
			t.Errorf("row index %d facets[code] = %q, want PRESERVED", idx, got["code"])
		}
		if got["region"] != "us" {
			t.Errorf("row index %d facets[region] = %q, want us", idx, got["region"])
		}
	}
}
