package metadata

import (
	"bytes"
	"log"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// Sample lines pulled directly from apache_logs.log (Apache/NCSA Combined
// Log Format) covering the 2xx/3xx/4xx/5xx level-classification boundaries.
const (
	apacheLine200 = `83.149.9.216 - - [17/May/2015:10:05:03 +0000] "GET /presentations/logstash-monitorama-2013/images/kibana-search.png HTTP/1.1" 200 203023 "http://semicomplete.com/presentations/logstash-monitorama-2013/" "Mozilla/5.0"`
	apacheLine304 = `218.30.103.62 - - [17/May/2015:11:05:17 +0000] "GET /projects/xdotool/xdotool.xhtml HTTP/1.1" 304 - "-" "Sogou web spider/4.0"`
	apacheLine404 = `66.249.73.185 - - [17/May/2015:10:05:22 +0000] "GET /doc/index.html HTTP/1.1" 404 294 "-" "Mozilla/5.0 (compatible; Googlebot/2.1)"`
	apacheLine500 = `66.249.73.135 - - [18/May/2015:03:05:34 +0000] "GET /misc/Title.php.txt HTTP/1.1" 500 - "-" "Mozilla/5.0 (compatible; Googlebot/2.1)"`
)

func TestExtractLogMetadata_ApacheStatusLevels(t *testing.T) {
	cases := []struct {
		name      string
		line      string
		wantLevel string
		wantTS    string // YYYY-MM-DD HH:MM:SS prefix, ignoring .mmm
	}{
		{"2xx->INFO", apacheLine200, "INFO", "2015-05-17 10:05:03"},
		{"3xx->DEBUG", apacheLine304, "DEBUG", "2015-05-17 11:05:17"},
		{"4xx->WARN", apacheLine404, "WARN", "2015-05-17 10:05:22"},
		{"5xx->ERROR", apacheLine500, "ERROR", "2015-05-18 03:05:34"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			md := ExtractLogMetadata(tc.line, nil, nil, 0)
			if md.Level != tc.wantLevel {
				t.Errorf("Level = %q, want %q", md.Level, tc.wantLevel)
			}
			if !strings.HasPrefix(md.Timestamp, tc.wantTS) {
				t.Errorf("Timestamp = %q, want prefix %q", md.Timestamp, tc.wantTS)
			}
			if md.Facets["http_status"] == "" {
				t.Errorf("expected http_status facet to be set, got facets=%v", md.Facets)
			}
			if md.Facets["http_method"] != "GET" {
				t.Errorf("expected http_method=GET, got %q", md.Facets["http_method"])
			}
			if md.Message == "" {
				t.Errorf("expected non-empty message")
			}
			if md.IngestTimestamp == "" {
				t.Errorf("expected non-empty ingest timestamp")
			}
		})
	}
}

func TestExtractLogMetadata_LevelKeywordOverridesHTTPStatus(t *testing.T) {
	// Explicit level keyword should win over the HTTP-status-derived level.
	line := `1.2.3.4 - - [17/May/2015:10:05:03 +0000] "GET /x HTTP/1.1" 200 100 FATAL "-" "-"`
	md := ExtractLogMetadata(line, nil, nil, 0)
	if md.Level != "FATAL" {
		t.Fatalf("Level = %q, want FATAL", md.Level)
	}
}

func TestExtractLogMetadata_WarningNormalizedToWarn(t *testing.T) {
	md := ExtractLogMetadata("2024-01-02 03:04:05 WARNING disk almost full", nil, nil, 0)
	if md.Level != "WARN" {
		t.Fatalf("Level = %q, want WARN (normalized from WARNING)", md.Level)
	}
	if !strings.HasPrefix(md.Timestamp, "2024-01-02 03:04:05") {
		t.Fatalf("Timestamp = %q, want prefix 2024-01-02 03:04:05", md.Timestamp)
	}
}

func TestExtractLogMetadata_ISOWithMillis(t *testing.T) {
	// Note: the millisecond-fraction regex ported from
	// metadata_extractor.py (`[:\d]([.,]\d{1,6})\b`) requires a
	// non-word-character boundary right after the fraction. A trailing "Z"
	// (as in strict ISO-8601 UTC) is itself a word character, so no
	// boundary exists there and the fraction is silently dropped by both
	// the Python original and this port — this is a faithfully-reproduced
	// upstream quirk, not a Go-specific bug. See the "Z" case below.
	md := ExtractLogMetadata("2026-06-02T13:59:46.123 INFO service started", nil, nil, 0)
	if md.Level != "INFO" {
		t.Fatalf("Level = %q, want INFO", md.Level)
	}
	if !strings.HasPrefix(md.Timestamp, "2026-06-02 13:59:46.123") {
		t.Fatalf("Timestamp = %q, want prefix 2026-06-02 13:59:46.123", md.Timestamp)
	}
}

func TestExtractLogMetadata_ISOWithMillisAndZSuffixDropsFraction(t *testing.T) {
	// Ports the same upstream regex-boundary quirk documented above: a
	// trailing "Z" prevents the fraction-second regex from matching, so
	// milliseconds are lost even though the timestamp itself still parses.
	md := ExtractLogMetadata("2026-06-02T13:59:46.123Z INFO service started", nil, nil, 0)
	if !strings.HasPrefix(md.Timestamp, "2026-06-02 13:59:46.000") {
		t.Fatalf("Timestamp = %q, want prefix 2026-06-02 13:59:46.000 (fraction dropped)", md.Timestamp)
	}
}

func TestExtractLogMetadata_SyslogNoYearDefaultsCurrentYear(t *testing.T) {
	md := ExtractLogMetadata("Jun  1 12:34:56 myhost sshd[123]: ERROR auth failure", nil, nil, 0)
	if md.Level != "ERROR" {
		t.Fatalf("Level = %q, want ERROR", md.Level)
	}
	if !strings.Contains(md.Timestamp, "-06-01 12:34:56") {
		t.Fatalf("Timestamp = %q, want to contain -06-01 12:34:56", md.Timestamp)
	}
}

func TestExtractLogMetadata_TZOffsetApplied(t *testing.T) {
	mdNoOffset := ExtractLogMetadata("2024-01-02 03:04:05 INFO x", nil, nil, 0)
	mdOffset := ExtractLogMetadata("2024-01-02 03:04:05 INFO x", nil, nil, 2)
	if !strings.HasPrefix(mdNoOffset.Timestamp, "2024-01-02 03:04:05") {
		t.Fatalf("baseline timestamp wrong: %q", mdNoOffset.Timestamp)
	}
	if !strings.HasPrefix(mdOffset.Timestamp, "2024-01-02 05:04:05") {
		t.Fatalf("tz-shifted timestamp wrong: %q, want 2024-01-02 05:04:05 prefix", mdOffset.Timestamp)
	}
}

func TestExtractLogMetadata_NoTimestampFallsBackToNow(t *testing.T) {
	md := ExtractLogMetadata("just a plain line with no timestamp at all", nil, nil, 0)
	if md.Timestamp == "" {
		t.Fatalf("expected fallback timestamp, got empty string")
	}
}

func TestExtractLogMetadata_CustomRuleExtractsNamedGroup(t *testing.T) {
	rules := []Rule{
		{Name: "user_id", Regex: `user=(?P<user_id>\d+)`},
	}
	md := ExtractLogMetadata("2024-01-02 03:04:05 INFO login user=42 ok", rules, nil, 0)
	if md.Facets["user_id"] != "42" {
		t.Fatalf("facets = %v, want user_id=42", md.Facets)
	}
}

func TestExtractLogMetadata_CustomRulePositionalGroup(t *testing.T) {
	rules := []Rule{
		{Name: "req_id", Regex: `req=(\S+)`, Group: 1},
	}
	md := ExtractLogMetadata("2024-01-02 03:04:05 INFO req=abc-123 done", rules, nil, 0)
	if md.Facets["req_id"] != "abc-123" {
		t.Fatalf("facets = %v, want req_id=abc-123", md.Facets)
	}
}

func TestExtractLogMetadata_CustomRuleDisabledSkipped(t *testing.T) {
	disabled := false
	rules := []Rule{
		{Name: "user_id", Regex: `user=(?P<user_id>\d+)`, Enabled: &disabled},
	}
	md := ExtractLogMetadata("2024-01-02 03:04:05 INFO user=42", rules, nil, 0)
	if _, ok := md.Facets["user_id"]; ok {
		t.Fatalf("expected disabled rule to be skipped, got facets=%v", md.Facets)
	}
}

func TestExtractLogMetadata_CustomRuleBadRegexDoesNotPanic(t *testing.T) {
	rules := []Rule{
		{Name: "bad", Regex: `(unclosed`},
	}
	md := ExtractLogMetadata("2024-01-02 03:04:05 INFO whatever", rules, nil, 0)
	if _, ok := md.Facets["bad"]; ok {
		t.Fatalf("expected no facet from invalid regex, got %v", md.Facets)
	}
}

func TestExtractLogMetadata_CustomTimestampRegexAndFormat(t *testing.T) {
	cfg := &ParserConfig{
		TimestampRegex:  `ts=(?P<timestamp>[\d/]+ [\d:]+)`,
		TimestampFormat: "%d/%m/%Y %H:%M:%S",
	}
	md := ExtractLogMetadata("event ts=25/12/2024 08:30:00 payload", nil, cfg, 0)
	if !strings.HasPrefix(md.Timestamp, "2024-12-25 08:30:00") {
		t.Fatalf("Timestamp = %q, want prefix 2024-12-25 08:30:00", md.Timestamp)
	}
}

func TestExtractLogMetadata_SourceRegexOverridesLevelAndMessage(t *testing.T) {
	cfg := &ParserConfig{
		Regex: `^(?P<timestamp>\S+ \S+) \[(?P<level>\w+)\] (?P<message>.*)$`,
	}
	md := ExtractLogMetadata("2024-01-02 03:04:05 [warn] disk getting full", nil, cfg, 0)
	if md.Level != "WARN" {
		t.Fatalf("Level = %q, want WARN", md.Level)
	}
	if md.Message != "disk getting full" {
		t.Fatalf("Message = %q, want 'disk getting full'", md.Message)
	}
	if !strings.HasPrefix(md.Timestamp, "2024-01-02 03:04:05") {
		t.Fatalf("Timestamp = %q, want prefix 2024-01-02 03:04:05", md.Timestamp)
	}
}

func TestExtractLogMetadata_AutoDetectDisabled(t *testing.T) {
	autoDetect := false
	cfg := &ParserConfig{TimestampAutoDetect: &autoDetect}
	line := "2024-01-02 03:04:05 INFO would-be-detected"
	md := ExtractLogMetadata(line, nil, cfg, 0)
	// With auto-detect off and no other timestamp source, we fall back to "now".
	if strings.HasPrefix(md.Timestamp, "2024-01-02 03:04:05") {
		t.Fatalf("expected auto-detect to be disabled, but timestamp was parsed from the line: %q", md.Timestamp)
	}
}

func TestExtractLogMetadata_MultilineOnlyFirstLineParsed(t *testing.T) {
	raw := "2024-01-02 03:04:05 ERROR boom\n  at foo.bar()\n  at baz.qux()"
	md := ExtractLogMetadata(raw, nil, nil, 0)
	if md.Level != "ERROR" {
		t.Fatalf("Level = %q, want ERROR", md.Level)
	}
	if !strings.Contains(md.Message, "at foo.bar()") || !strings.Contains(md.Message, "at baz.qux()") {
		t.Fatalf("Message = %q, want continuation lines reattached", md.Message)
	}
}

func TestIsNewLogHeader(t *testing.T) {
	cases := []struct {
		line string
		want bool
	}{
		{"2024-01-02 ERROR boom", true},
		{"  at foo.bar()", false},
		{"\tat foo.bar()", false},
		{"", false},
		{"x", true},
	}
	for _, tc := range cases {
		if got := IsNewLogHeader(tc.line); got != tc.want {
			t.Errorf("IsNewLogHeader(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

func TestExtractor_MatchesExtractLogMetadata(t *testing.T) {
	enabledTrue := true
	enabledFalse := false
	autoDetectFalse := false

	cases := []struct {
		name  string
		line  string
		rules []Rule
		cfg   *ParserConfig
		tz    float64
	}{
		{
			name: "custom named and positional rules with group defaults and out-of-range",
			line: "2024-01-02 03:04:05 INFO login user=42 req=abc-123 pair=foo:bar",
			rules: []Rule{
				{Name: "user_id", Regex: `user=(?P<user_id>\d+)`, Enabled: &enabledTrue},
				{Name: "req_id", Regex: `req=(\S+)`, Group: 0}, // 0 defaults to 1
				{Name: "second", Regex: `pair=(\w+):(\w+)`, Group: 2},
				{Name: "oob", Regex: `req=(\S+)`, Group: 5},  // out-of-range ignored
				{Name: "neg", Regex: `req=(\S+)`, Group: -1}, // negative caught by recover()
				{Name: "disabled", Regex: `user=(\d+)`, Enabled: &enabledFalse},
				{Name: "", Regex: `user=(\d+)`},          // empty name skipped
				{Name: "empty_re", Regex: ""},            // empty regex skipped
				{Name: "invalid_re", Regex: `(unclosed`}, // invalid regex skipped
			},
			cfg: nil,
			tz:  0,
		},
		{
			name: "parser TimestampRegex and TimestampFormat with tz offset",
			line: "event ts=25/12/2024 08:30:00 WARN payload service=auth",
			rules: []Rule{
				{Name: "service", Regex: `service=(?P<service>\w+)`},
			},
			cfg: &ParserConfig{
				TimestampRegex:  `ts=(?P<timestamp>[\d/]+ [\d:]+)`,
				TimestampFormat: "%d/%m/%Y %H:%M:%S",
			},
			tz: 2.0,
		},
		{
			name: "parser source Regex overrides timestamp level and message",
			line: "2024-01-02 03:04:05 [warn] disk getting full host=web-01",
			rules: []Rule{
				{Name: "host", Regex: `host=(\S+)`},
			},
			cfg: &ParserConfig{
				Regex: `^(?P<timestamp>\S+ \S+) \[(?P<level>\w+)\] (?P<message>.*)$`,
			},
			tz: -1.5,
		},
		{
			name: "invalid parser regexes silently fall through to auto-detect",
			line: "2024-05-06 07:08:09 ERROR connection reset peer=10.0.0.1",
			rules: []Rule{
				{Name: "peer", Regex: `peer=([\d.]+)`},
			},
			cfg: &ParserConfig{
				TimestampRegex: `([invalid`,
				Regex:          `([also-invalid`,
			},
			tz: 0,
		},
		{
			name: "CLF facets overridden by custom rule",
			line: apacheLine404,
			rules: []Rule{
				{Name: "http_status", Regex: `"(?:GET|POST)\s[^"]*"\s+(\d{3})`, Group: 1},
				{Name: "custom_override", Regex: `Googlebot/([\d.]+)`},
			},
			cfg: nil,
			tz:  0,
		},
		{
			name: "multiline log parses first line and reattaches rest while rules scan full block",
			line: "2024-01-02 03:04:05 [error] panic in handler\n  at foo.bar(trace_id=xyz999)\n  at baz.qux()",
			rules: []Rule{
				{Name: "trace_id", Regex: `trace_id=(?P<trace_id>\w+)`},
			},
			cfg: &ParserConfig{
				Regex: `^(?P<timestamp>\S+ \S+) \[(?P<level>\w+)\] (?P<message>.*)$`,
			},
			tz: 0,
		},
		{
			name: "auto-detect disabled without custom timestamp uses fallback",
			line: "2024-01-02 03:04:05 INFO should-not-parse-ts key=val",
			rules: []Rule{
				{Name: "key", Regex: `key=(\w+)`},
			},
			cfg: &ParserConfig{
				TimestampAutoDetect: &autoDetectFalse,
			},
			tz: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ext := NewExtractor(tc.rules, tc.cfg, tc.tz)
			got := ext.Extract(tc.line)
			want := ExtractLogMetadata(tc.line, tc.rules, tc.cfg, tc.tz)

			// When auto-detect is disabled and no parser regex matches, Timestamp
			// falls back to time.Now(); compare non-empty instead of exact second
			// boundary. Otherwise Timestamp must match identically.
			if tc.cfg != nil && tc.cfg.TimestampAutoDetect != nil && !*tc.cfg.TimestampAutoDetect {
				if got.Timestamp == "" || want.Timestamp == "" {
					t.Fatalf("expected non-empty fallback timestamps, got=%q want=%q", got.Timestamp, want.Timestamp)
				}
			} else if got.Timestamp != want.Timestamp {
				t.Errorf("Timestamp = %q, want %q", got.Timestamp, want.Timestamp)
			}
			if got.IngestTimestamp == "" {
				t.Errorf("expected non-empty IngestTimestamp")
			}
			if got.Level != want.Level {
				t.Errorf("Level = %q, want %q", got.Level, want.Level)
			}
			if got.Message != want.Message {
				t.Errorf("Message = %q, want %q", got.Message, want.Message)
			}
			if !reflect.DeepEqual(got.Facets, want.Facets) {
				t.Errorf("Facets = %v, want %v", got.Facets, want.Facets)
			}
		})
	}
}

func TestNewExtractor_LogsInvalidRuleRegexOnce(t *testing.T) {
	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	rules := []Rule{
		{Name: "bad_rule", Regex: `(unclosed`},
		{Name: "good_rule", Regex: `user=(\d+)`},
	}

	ext := NewExtractor(rules, nil, 0)
	for i := 0; i < 10; i++ {
		md := ext.Extract("2024-01-02 03:04:05 INFO user=42")
		if md.Facets["good_rule"] != "42" {
			t.Fatalf("iteration %d: facets[good_rule] = %q, want 42", i, md.Facets["good_rule"])
		}
		if _, exists := md.Facets["bad_rule"]; exists {
			t.Fatalf("iteration %d: unexpected facet from bad_rule", i)
		}
	}

	logged := buf.String()
	if count := strings.Count(logged, `custom extraction rule "bad_rule" failed to compile`); count != 1 {
		t.Fatalf("expected compile error to be logged once, got %d times in:\n%s", count, logged)
	}
}

func TestExtractor_ConcurrentExtract(t *testing.T) {
	cfg := &ParserConfig{
		Regex: `^(?P<timestamp>\S+ \S+) \[(?P<level>\w+)\] (?P<message>.*)$`,
	}
	rules := []Rule{
		{Name: "user_id", Regex: `user=(?P<user_id>\d+)`},
		{Name: "req_id", Regex: `req=(\S+)`},
		{Name: "region", Regex: `region=(\w+)`},
	}
	ext := NewExtractor(rules, cfg, 1.0)

	const goroutines = 16
	const iters = 200
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func(id int) {
			defer wg.Done()
			line := "2024-01-02 03:04:05 [error] request failed user=99 req=r-abc region=us"
			for i := 0; i < iters; i++ {
				md := ext.Extract(line)
				if md.Level != "ERROR" {
					t.Errorf("Level = %q, want ERROR", md.Level)
					return
				}
				if md.Timestamp != "2024-01-02 04:04:05.000" {
					t.Errorf("Timestamp = %q, want 2024-01-02 04:04:05.000", md.Timestamp)
					return
				}
				if md.Message != "request failed user=99 req=r-abc region=us" {
					t.Errorf("Message = %q", md.Message)
					return
				}
				if md.Facets["user_id"] != "99" || md.Facets["req_id"] != "r-abc" || md.Facets["region"] != "us" {
					t.Errorf("unexpected facets: %v", md.Facets)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

var (
	benchSampleLine = "2026-06-02 13:59:46 [error] payment failed user=4219 req=req-99812 region=us-east-1 service=billing latency_ms=245 status=502 host=app-07 env=prod trace=tr-774123 shard=s04"
	bench5Rules     = []Rule{
		{Name: "user", Regex: `user=(?P<user>\d+)`},
		{Name: "req", Regex: `req=(?P<req>\S+)`},
		{Name: "region", Regex: `region=(?P<region>[\w-]+)`},
		{Name: "service", Regex: `service=(?P<service>\w+)`},
		{Name: "latency_ms", Regex: `latency_ms=(?P<latency_ms>\d+)`},
	}
	bench10Rules = append(append([]Rule(nil), bench5Rules...),
		Rule{Name: "status", Regex: `status=(?P<status>\d+)`},
		Rule{Name: "host", Regex: `host=(?P<host>[\w-]+)`},
		Rule{Name: "env", Regex: `env=(?P<env>\w+)`},
		Rule{Name: "trace", Regex: `trace=(?P<trace>[\w-]+)`},
		Rule{Name: "shard", Regex: `shard=(?P<shard>\w+)`},
	)
	benchParserRegex = &ParserConfig{
		Regex: `^(?P<timestamp>\S+ \S+) \[(?P<level>\w+)\] (?P<message>.*)$`,
	}
	benchTSRegex = &ParserConfig{
		TimestampRegex:  `^(?P<timestamp>\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2})`,
		TimestampFormat: "%Y-%m-%d %H:%M:%S",
	}
	benchSink Metadata
)

func BenchmarkExtractLogMetadata(b *testing.B) {
	b.Run("5Rules_ParserRegex", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			benchSink = ExtractLogMetadata(benchSampleLine, bench5Rules, benchParserRegex, 0)
		}
	})
	b.Run("10Rules_TimestampRegex", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			benchSink = ExtractLogMetadata(benchSampleLine, bench10Rules, benchTSRegex, 0)
		}
	})
}

func BenchmarkExtractorExtract(b *testing.B) {
	b.Run("5Rules_ParserRegex", func(b *testing.B) {
		ext := NewExtractor(bench5Rules, benchParserRegex, 0)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			benchSink = ext.Extract(benchSampleLine)
		}
	})
	b.Run("10Rules_TimestampRegex", func(b *testing.B) {
		ext := NewExtractor(bench10Rules, benchTSRegex, 0)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			benchSink = ext.Extract(benchSampleLine)
		}
	})
}
