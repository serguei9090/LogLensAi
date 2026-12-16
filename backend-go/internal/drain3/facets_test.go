package drain3

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// referenceExtractFacets is the exact pre-optimization per-line implementation
// of extractFacets, used as an oracle to guarantee byte-for-byte output
// equivalence across all edge cases.
func referenceExtractFacets(template, logLine string, cfg Config) map[string]string {
	facets := map[string]string{}
	if template == "" {
		return facets
	}

	for _, d := range cfg.ExtraDelimiters {
		if re, err := regexp.Compile(d); err == nil {
			logLine = re.ReplaceAllString(logLine, " ")
		}
	}

	var pattern strings.Builder
	pattern.WriteString("^")

	var labels []string
	lastEnd := 0
	for _, m := range maskToken.FindAllStringIndex(template, -1) {
		pattern.WriteString(escapeLiteral(template[lastEnd:m[0]]))

		label := strings.Trim(template[m[0]:m[1]], "<>")
		labels = append(labels, label)
		pattern.WriteString(`(.+?)`)

		lastEnd = m[1]
	}
	pattern.WriteString(escapeLiteral(template[lastEnd:]))
	pattern.WriteString("$")

	re, err := regexp.Compile(pattern.String())
	if err != nil {
		return facets
	}

	m := re.FindStringSubmatch(logLine)
	if m == nil {
		return facets
	}

	for i, label := range labels {
		if label == "*" {
			continue
		}
		facets[strings.ToLower(label)] = m[i+1]
	}
	return facets
}

func defaultMaskRulesForTest() []MaskRule {
	return []MaskRule{
		{Pattern: `\b(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})\b`, Label: "IP", Enabled: true},
		{Pattern: `[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`, Label: "UUID", Enabled: true},
		{Pattern: `\b([1-5][0-9]{2})\b`, Label: "HTTP_STATUS", Enabled: true},
		{Pattern: `\b(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS|TRACE)\b`, Label: "HTTP_METHOD", Enabled: true},
		{Pattern: `\b(0x[0-9a-fA-F]+|[0-9a-fA-F]{16,64})\b`, Label: "HEX", Enabled: true},
		{Pattern: `\b\d+(?:\.\d+)?(?:ms|s|ns|µs|m)\b`, Label: "DURATION", Enabled: true},
		{Pattern: `\b[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}\b`, Label: "EMAIL", Enabled: true},
		{Pattern: `\b(?:[0-9a-fA-F]{2}[:-]){5}[0-9a-fA-F]{2}\b`, Label: "MAC", Enabled: true},
		{Pattern: `\b\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?\b`, Label: "DATETIME", Enabled: true},
	}
}

func TestExtractFacets_EquivalenceWithReference(t *testing.T) {
	t.Run("wildcard-only and literal-only templates", func(t *testing.T) {
		cfg := DefaultConfig()
		m := mustMiner(t, cfg)

		lines := []string{
			"Disk space low on volume var",
			"User 123 logged in from 10.0.0.5",
			"User 456 logged in from 10.0.0.9",
			"User 789 logged in from 10.0.0.1",
		}
		for _, line := range lines {
			_, tmpl, got := m.Train(line)
			want := referenceExtractFacets(tmpl, line, cfg)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("Train(%q) facets = %#v, want %#v (template=%q)", line, got, want, tmpl)
			}
		}

		matchLine := "User 999 logged in from 10.0.0.42"
		_, tmpl, got, ok := m.Match(matchLine)
		if !ok {
			t.Fatalf("Match(%q) failed", matchLine)
		}
		want := referenceExtractFacets(tmpl, matchLine, cfg)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Match(%q) facets = %#v, want %#v (template=%q)", matchLine, got, want, tmpl)
		}
	})

	t.Run("single and multi-label masks including DATETIME, embedded masks, repeated labels, and irregular whitespace", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.MaskingInstructions = BuildMaskingInstructions(defaultMaskRulesForTest())
		m := mustMiner(t, cfg)

		lines := []string{
			// Multi-word DATETIME + multiple named labels
			"2026-10-13 14:00:25 POST /api/orders from 10.0.0.5 status 201 in 42.5ms req=abc12345-1234-5678-9abc-1234567890ab user=alice@example.com mac=aa:bb:cc:dd:ee:ff trace=0xdeadbeef",
			"2026-10-13 14:00:26 GET /api/orders from 10.0.0.9 status 200 in 12ms req=def98765-4321-8765-cba9-0987654321fe user=bob@example.com mac=11:22:33:44:55:66 trace=0xcafebabe",
			// Irregular whitespace
			"2026-10-13 14:00:27   GET   /api/orders   from   192.168.1.10   status   500   in   1.2s   req=11111111-2222-3333-4444-555555555555   user=ops@example.com   mac=00:11:22:33:44:55   trace=0x1234",
			// Embedded sub-token masks
			"peer=[10.1.2.3]:8080 id=[abc12345-1234-5678-9abc-1234567890ab]",
			"peer=[10.1.2.4]:8080 id=[def98765-4321-8765-cba9-0987654321fe]",
			// Repeated labels in same template (last wins)
			"Proxy forwarded from 10.0.0.1 to 10.0.0.2 successfully",
			"Proxy forwarded from 10.0.0.3 to 10.0.0.4 successfully",
		}

		for _, line := range lines {
			_, tmpl, got := m.Train(line)
			want := referenceExtractFacets(tmpl, line, cfg)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("Train(%q) facets = %#v, want %#v (template=%q)", line, got, want, tmpl)
			}
		}

		for _, line := range lines {
			_, tmpl, got, ok := m.Match(line)
			if !ok {
				t.Fatalf("Match(%q) expected match", line)
			}
			want := referenceExtractFacets(tmpl, line, cfg)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("Match(%q) facets = %#v, want %#v (template=%q)", line, got, want, tmpl)
			}
		}
	})

	t.Run("templates widened during Train", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.MaskingInstructions = BuildMaskingInstructions([]MaskRule{
			{Pattern: `\b(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})\b`, Label: "IP", Enabled: true},
		})
		m := mustMiner(t, cfg)

		// First line has <IP> and literal "alice"
		id1, tmpl1, got1 := m.Train("Login succeeded for alice from 10.0.0.5 on node1")
		if want1 := referenceExtractFacets(tmpl1, "Login succeeded for alice from 10.0.0.5 on node1", cfg); !reflect.DeepEqual(got1, want1) {
			t.Fatalf("line1 facets = %#v, want %#v", got1, want1)
		}

		// Second line widens "alice" and "node1" to <*> while keeping <IP>
		line2 := "Login succeeded for bob from 10.0.0.9 on node2"
		id2, tmpl2, got2 := m.Train(line2)
		if id1 != id2 {
			t.Fatalf("expected same cluster, got %d and %d", id1, id2)
		}
		if want2 := referenceExtractFacets(tmpl2, line2, cfg); !reflect.DeepEqual(got2, want2) {
			t.Fatalf("line2 facets = %#v, want %#v (tmpl=%q)", got2, want2, tmpl2)
		}
		if got2["ip"] != "10.0.0.9" {
			t.Fatalf("line2 facets[ip] = %q, want 10.0.0.9", got2["ip"])
		}

		// Third line replaces the IP position with a non-IP token, widening <IP> to <*>
		line3 := "Login succeeded for charlie from localhost on node3"
		id3, tmpl3, got3 := m.Train(line3)
		if id1 != id3 {
			t.Fatalf("expected same cluster, got %d and %d", id1, id3)
		}
		if want3 := referenceExtractFacets(tmpl3, line3, cfg); !reflect.DeepEqual(got3, want3) {
			t.Fatalf("line3 facets = %#v, want %#v (tmpl=%q)", got3, want3, tmpl3)
		}
		if len(got3) != 0 {
			t.Fatalf("expected empty facets after <IP> widened to <*>, got %#v", got3)
		}
	})

	t.Run("ExtraDelimiters including regexes and invalid patterns", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.ExtraDelimiters = []string{"=", "[unclosed-regex", `[,;]+`}
		cfg.MaskingInstructions = BuildMaskingInstructions([]MaskRule{
			{Pattern: `\b(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})\b`, Label: "IP", Enabled: true},
			{Pattern: `\b\d+(?:\.\d+)?(?:ms|s)\b`, Label: "DURATION", Enabled: true},
		})
		m := mustMiner(t, cfg)

		// Invalid regex must have been silently skipped.
		if len(m.extraDelimiters) != 2 {
			t.Fatalf("compiled extraDelimiters = %d, want 2", len(m.extraDelimiters))
		}

		lines := []string{
			"client=10.0.0.5,latency=15ms;status=ok",
			"client=10.0.0.9,latency=22.5ms;status=ok",
		}
		for _, line := range lines {
			_, tmpl, got := m.Train(line)
			want := referenceExtractFacets(tmpl, line, cfg)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("Train(%q) facets = %#v, want %#v (template=%q)", line, got, want, tmpl)
			}
		}

		matchLine := "client=192.168.0.1,latency=3.5s;status=ok"
		_, tmpl, got, ok := m.Match(matchLine)
		if !ok {
			t.Fatalf("Match(%q) expected match", matchLine)
		}
		want := referenceExtractFacets(tmpl, matchLine, cfg)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Match(%q) facets = %#v, want %#v (template=%q)", matchLine, got, want, tmpl)
		}
	})

	t.Run("SaveToFile and LoadFromFile round-trip preserves facets and JSON schema", func(t *testing.T) {
		dir := t.TempDir()
		path := dir + "/snapshot.json"

		cfg := DefaultConfig()
		cfg.ExtraDelimiters = []string{"="}
		cfg.MaskingInstructions = BuildMaskingInstructions(defaultMaskRulesForTest())

		m1 := mustMiner(t, cfg)
		trainLines := []string{
			"2026-10-13 14:00:25 GET /health ip=10.0.0.5 status=200 latency=5ms",
			"2026-10-13 14:00:26 POST /health ip=10.0.0.6 status=201 latency=8ms",
			"Worker 1 started cleanly",
			"Worker 2 started cleanly",
		}
		for _, l := range trainLines {
			m1.Train(l)
		}

		if err := m1.SaveToFile(path); err != nil {
			t.Fatalf("SaveToFile: %v", err)
		}

		// Verify on-disk JSON schema contains only expected fields.
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("Unmarshal snapshot: %v", err)
		}
		clusters, ok := doc["clusters"].([]any)
		if !ok || len(clusters) == 0 {
			t.Fatalf("expected non-empty clusters in snapshot, got %#v", doc)
		}
		firstCluster := clusters[0].(map[string]any)
		if len(firstCluster) != 3 {
			t.Fatalf("cluster snapshot has %d keys (%#v), want exactly 3 (id, tokens, size)", len(firstCluster), firstCluster)
		}

		m2 := mustMiner(t, cfg)
		if err := m2.LoadFromFile(path); err != nil {
			t.Fatalf("LoadFromFile: %v", err)
		}

		probe := "2026-10-13 14:05:00 GET /health ip=172.16.0.4 status=200 latency=1.5ms"
		_, tmpl1, facets1, ok1 := m1.Match(probe)
		_, tmpl2, facets2, ok2 := m2.Match(probe)
		if !ok1 || !ok2 {
			t.Fatalf("Match failed: ok1=%v ok2=%v", ok1, ok2)
		}
		if tmpl1 != tmpl2 || !reflect.DeepEqual(facets1, facets2) {
			t.Fatalf("post-load mismatch: tmpl=(%q vs %q) facets=(%#v vs %#v)", tmpl1, tmpl2, facets1, facets2)
		}
		want := referenceExtractFacets(tmpl2, probe, cfg)
		if !reflect.DeepEqual(facets2, want) {
			t.Fatalf("post-load facets = %#v, want %#v", facets2, want)
		}

		// Wildcard-only cluster loaded from disk should use the fast path (re == nil).
		wildcardProbe := "Worker 99 started cleanly"
		wcID, _, wcFacets, wcOK := m2.Match(wildcardProbe)
		if !wcOK {
			t.Fatalf("expected wildcard cluster match after load")
		}
		if len(wcFacets) != 0 {
			t.Fatalf("expected empty facets for wildcard cluster, got %#v", wcFacets)
		}
		wcCluster := m2.tree.clusters.Get(wcID)
		if wcCluster == nil || wcCluster.facets == nil {
			t.Fatalf("expected loaded wildcard cluster to have non-nil facetExtractor")
		}
		if wcCluster.facets.hasNamedLabels || wcCluster.facets.re != nil {
			t.Fatalf("expected loaded wildcard cluster to skip regex compilation, got %#v", wcCluster.facets)
		}
	})
}

func TestFacetExtractor_CachingAndWildcardFastPath(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaskingInstructions = BuildMaskingInstructions([]MaskRule{
		{Pattern: `\b(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})\b`, Label: "IP", Enabled: true},
	})
	m := mustMiner(t, cfg)

	// 1. Wildcard-only cluster skips regex compilation entirely.
	wcID, _, _ := m.Train("Worker 1 finished task alpha")
	m.Train("Worker 2 finished task beta")
	wcCluster := m.tree.clusters.Get(wcID)
	if wcCluster.facets == nil {
		t.Fatalf("expected non-nil facetExtractor on wildcard cluster")
	}
	if wcCluster.facets.hasNamedLabels {
		t.Fatalf("expected hasNamedLabels=false on wildcard cluster")
	}
	if wcCluster.facets.re != nil {
		t.Fatalf("expected nil regexp on wildcard cluster, got %v", wcCluster.facets.re)
	}

	// 2. Named-label cluster compiles once and reuses the exact same extractor on unchanged Train/Match.
	id, _, _ := m.Train("Connection from 10.0.0.1 accepted")
	cluster := m.tree.clusters.Get(id)
	initialExtractor := cluster.facets
	if initialExtractor == nil || !initialExtractor.hasNamedLabels || initialExtractor.re == nil {
		t.Fatalf("expected compiled facetExtractor for named-label cluster, got %#v", initialExtractor)
	}

	// Repeated Train with identical masked template must reuse initialExtractor.
	for i := 0; i < 5; i++ {
		_, _, facets := m.Train(fmt.Sprintf("Connection from 10.0.0.%d accepted", i+2))
		if facets["ip"] != fmt.Sprintf("10.0.0.%d", i+2) {
			t.Fatalf("unexpected ip facet: %#v", facets)
		}
		if cluster.facets != initialExtractor {
			t.Fatalf("Train on unchanged cluster replaced cached facetExtractor")
		}
	}

	// Repeated Match must reuse initialExtractor.
	for i := 0; i < 5; i++ {
		_, _, facets, ok := m.Match(fmt.Sprintf("Connection from 192.168.1.%d accepted", i+1))
		if !ok || facets["ip"] != fmt.Sprintf("192.168.1.%d", i+1) {
			t.Fatalf("Match failed or returned wrong facets: ok=%v facets=%#v", ok, facets)
		}
		if cluster.facets != initialExtractor {
			t.Fatalf("Match replaced cached facetExtractor")
		}
	}

	// Widening the template must rebuild cluster.facets.
	m.Train("Connection from 10.0.0.99 rejected")
	if cluster.facets == initialExtractor {
		t.Fatalf("expected widening cluster template to rebuild facetExtractor")
	}
	if cluster.facets == nil || !cluster.facets.hasNamedLabels || cluster.facets.re == nil {
		t.Fatalf("expected rebuilt facetExtractor to retain <IP> label, got %#v", cluster.facets)
	}
}

func TestMiner_ConcurrentMatchTrainAndLoad(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/concurrent_snapshot.json"

	cfg := DefaultConfig()
	cfg.ExtraDelimiters = []string{"="}
	cfg.MaskingInstructions = BuildMaskingInstructions(defaultMaskRulesForTest())

	m := mustMiner(t, cfg)
	seedLines := []string{
		"2026-10-13 14:00:01 GET /items ip=10.0.0.1 status=200 latency=5ms",
		"2026-10-13 14:00:02 POST /items ip=10.0.0.2 status=201 latency=9ms",
		"Worker 10 processed job 100",
		"Worker 20 processed job 200",
	}
	for _, l := range seedLines {
		m.Train(l)
	}
	if err := m.SaveToFile(path); err != nil {
		t.Fatalf("SaveToFile: %v", err)
	}

	var wg sync.WaitGroup
	// Parallel Match readers
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				line := fmt.Sprintf("2026-10-13 14:00:%02d GET /items ip=10.0.%d.%d status=200 latency=%dms", i%60, id, i%250+1, i+1)
				_, _, facets, ok := m.Match(line)
				if ok && facets["ip"] != fmt.Sprintf("10.0.%d.%d", id, i%250+1) {
					t.Errorf("goroutine %d: got ip=%q", id, facets["ip"])
				}
				_, _, _, _ = m.Match(fmt.Sprintf("Worker %d processed job %d", id, i))
			}
		}(g)
	}

	// Concurrent Train writer
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			line := fmt.Sprintf("2026-10-13 14:01:%02d PUT /items ip=10.1.0.%d status=200 latency=%dms", i%60, i%250+1, i+1)
			m.Train(line)
		}
	}()

	// Concurrent LoadFromFile writer
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			if err := m.LoadFromFile(path); err != nil {
				t.Errorf("LoadFromFile: %v", err)
			}
		}
	}()

	wg.Wait()
}
