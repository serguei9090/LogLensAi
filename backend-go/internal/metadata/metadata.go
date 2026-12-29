// Package metadata ports sidecar/src/metadata_extractor.py: deriving a
// structured Timestamp/Level/Message/Facets record from one raw log line
// (optionally the first line of a multiline block), using HTTP-status /
// level-keyword heuristics, a priority chain of timestamp sources, and
// user-defined regex facet-extraction rules.
package metadata

import (
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// --- Pre-compiled patterns (metadata_extractor.py:9-16) ---

var reLevel = regexp.MustCompile(`(?i)\b(FATAL|ERROR|WARN(?:ING)?|DEBUG|TRACE|INFO)\b`)

// reHTTPCLF matches Apache/Nginx Combined Log Format request+status in one
// pass: `"METHOD /path HTTP/x" STATUS bytes ...`.
var reHTTPCLF = regexp.MustCompile(`"(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS|CONNECT|TRACE)\s[^"]*"\s+(\d{3})\s`)

// --- Date/time format constants (strptime-style, metadata_extractor.py:19-25) ---

const (
	fmtISO    = "%Y-%m-%d %H:%M:%S"
	fmtISOT   = "%Y-%m-%dT%H:%M:%S"
	fmtApache = "%d/%b/%Y:%H:%M:%S"
	fmtSyslog = "%b %d %H:%M:%S"
	fmtEurope = "%d/%m/%Y %H:%M:%S"
	fmtUS     = "%m/%d/%Y %H:%M:%S"
	fmtAltISO = "%Y/%m/%d %H:%M:%S"
)

// builtinFormats is tried in this order both when resolving a match with no
// explicit format override, and when auto-detecting (per pattern below).
var builtinFormats = []string{fmtISO, fmtISOT, fmtApache, fmtSyslog, fmtEurope, fmtUS, fmtAltISO}

var compiledBuiltinFormats = func() []compiledFormat {
	out := make([]compiledFormat, len(builtinFormats))
	for i, f := range builtinFormats {
		out[i] = compileFormat(f)
	}
	return out
}()

type autoPattern struct {
	re *regexp.Regexp
	cf compiledFormat
}

// autoTimestampPatterns mirrors AUTO_TIMESTAMP_PATTERNS (metadata_extractor.py:43-62).
var autoTimestampPatterns = []autoPattern{
	{regexp.MustCompile(`\b(\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:[+-][\d:]+|Z)?)\b`), compileFormat(fmtISO)},
	{regexp.MustCompile(`(\d{2}/[A-Za-z]{3}/\d{4}:\d{2}:\d{2}:\d{2}(?:\s+[+-]\d{4})?)`), compileFormat(fmtApache)},
	{regexp.MustCompile(`\b([A-Za-z]{3}\s+\d{1,2}\s+\d{2}:\d{2}:\d{2})\b`), compileFormat(fmtSyslog)},
	{regexp.MustCompile(`\b(\d{2}[/\-]\d{2}[/\-]\d{4}\s+\d{2}:\d{2}:\d{2})\b`), compileFormat(fmtEurope)},
	{regexp.MustCompile(`\b(\d{2}/\d{2}/\d{4}\s+\d{2}:\d{2}:\d{2})\b`), compileFormat(fmtUS)},
	{regexp.MustCompile(`\b(\d{4}/\d{2}/\d{2}\s+\d{2}:\d{2}:\d{2})\b`), compileFormat(fmtAltISO)},
}

var fracPow10Nsec = [7]time.Duration{
	0,
	100_000_000, // 1 digit
	10_000_000,  // 2 digits
	1_000_000,   // 3 digits
	100_000,     // 4 digits
	10_000,      // 5 digits
	1_000,       // 6 digits
}

func isASCIIDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

// isWordChar matches RE2's \w character class ([0-9A-Za-z_]).
func isWordChar(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
}

// isRegexSpace matches RE2's \s character class ([\t\n\f\r ]).
func isRegexSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r'
}

// stripTrailingTZ trims surrounding whitespace and removes a trailing
// `\s[+-]\d{4}$` offset without regex overhead or allocation.
func stripTrailingTZ(s string) string {
	s = strings.TrimSpace(s)
	n := len(s)
	if n >= 6 &&
		isRegexSpace(s[n-6]) &&
		(s[n-5] == '+' || s[n-5] == '-') &&
		isASCIIDigit(s[n-4]) && isASCIIDigit(s[n-3]) && isASCIIDigit(s[n-2]) && isASCIIDigit(s[n-1]) {
		return s[:n-6]
	}
	return s
}

// extractFraction scans for the leftmost `[:\d]([.,]\d{1,6})\b` match,
// returning the cleaned string (only allocating when text follows the
// fraction) and the fractional second duration.
func extractFraction(s string) (string, time.Duration) {
	n := len(s)
	for i := 0; i+2 < n; i++ {
		c := s[i]
		if c != ':' && !isASCIIDigit(c) {
			continue
		}
		sep := s[i+1]
		if sep != '.' && sep != ',' {
			continue
		}
		if !isASCIIDigit(s[i+2]) {
			continue
		}
		j := i + 2
		val := 0
		for j < n && isASCIIDigit(s[j]) {
			if j-(i+2) < 6 {
				val = val*10 + int(s[j]-'0')
			}
			j++
		}
		digits := j - (i + 2)
		if digits <= 6 && (j == n || !isWordChar(s[j])) {
			dur := time.Duration(val) * fracPow10Nsec[digits]
			if j == n {
				return s[:i+1], dur
			}
			return s[:i+1] + s[j:], dur
		}
		i = j - 1
	}
	return s, 0
}

// normalizeWhitespace collapses runs of whitespace to a single space. Go's
// time.Parse matches literal layout spaces exactly (unlike Python's
// strptime, which is lenient about repeated whitespace) — this keeps
// irregularly-spaced captures like syslog's "Jun  1" (double space before a
// single-digit day) parseable against a single-space format string.
// Returns s unchanged without allocating when no normalization is needed.
func normalizeWhitespace(s string) string {
	n := len(s)
	needsNorm := false
	for i := 0; i < n; i++ {
		c := s[i]
		if c == ' ' {
			if i+1 < n && isRegexSpace(s[i+1]) {
				needsNorm = true
				break
			}
		} else if isRegexSpace(c) {
			needsNorm = true
			break
		}
	}
	if !needsNorm {
		return s
	}

	var b strings.Builder
	b.Grow(n)
	inSpace := false
	for i := 0; i < n; i++ {
		c := s[i]
		if isRegexSpace(c) {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
		} else {
			b.WriteByte(c)
			inSpace = false
		}
	}
	return b.String()
}

// parseTimestamp ports _parse_timestamp (metadata_extractor.py:65-100).
func parseTimestamp(extractedTS string, cf compiledFormat, tzOffsetHours float64) (string, bool) {
	tsClean := stripTrailingTZ(extractedTS)
	if cf.fmtStr == fmtISO {
		if idx := strings.IndexByte(tsClean, 'T'); idx != -1 {
			tsClean = tsClean[:idx] + " " + tsClean[idx+1:]
		}
	}

	var fractionDur time.Duration
	if !cf.hasFrac {
		tsClean, fractionDur = extractFraction(tsClean)
	}
	tsClean = normalizeWhitespace(tsClean)

	var t time.Time
	var err error
	if !cf.hasYear {
		// Syslog-style: no year in the format, default to the current year.
		currentYear := time.Now().Year()
		var buf [64]byte
		b := strconv.AppendInt(buf[:0], int64(currentYear), 10)
		b = append(b, ' ')
		b = append(b, tsClean...)
		t, err = time.Parse(cf.yearLayout, string(b))
	} else {
		s := tsClean
		if cf.sliceLen < len(s) {
			s = s[:cf.sliceLen]
		}
		t, err = time.Parse(cf.goLayout, s)
	}
	if err != nil {
		return "", false
	}

	if fractionDur > 0 {
		t = t.Add(fractionDur)
	}
	if tzOffsetHours != 0 {
		t = t.Add(time.Duration(tzOffsetHours * float64(time.Hour)))
	}
	return t.Format("2006-01-02 15:04:05.000"), true
}

func indexOfName(names []string, name string) int {
	for i, n := range names {
		if n == name {
			return i
		}
	}
	return -1
}

// timestampFromMatchIdx ports _get_timestamp_from_match
// (metadata_extractor.py:103-131) using precomputed subexpression metadata.
// loc is the FindStringSubmatchIndex result for the match against src;
// formatOverride, if non-nil, forces a single format instead of trying
// compiledBuiltinFormats in order.
func timestampFromMatchIdx(src string, tsIdx int, hasSubexp bool, loc []int, tzOffsetHours float64, formatOverride *compiledFormat) (string, bool) {
	var extracted string
	if tsIdx != -1 && loc[2*tsIdx] != -1 {
		extracted = src[loc[2*tsIdx]:loc[2*tsIdx+1]]
	} else if hasSubexp && loc[2] != -1 {
		extracted = src[loc[2]:loc[3]]
	} else {
		extracted = src[loc[0]:loc[1]]
	}
	if extracted == "" {
		return "", false
	}

	if formatOverride != nil {
		return parseTimestamp(extracted, *formatOverride, tzOffsetHours)
	}
	for _, cf := range compiledBuiltinFormats {
		if ts, ok := parseTimestamp(extracted, cf, tzOffsetHours); ok {
			return ts, true
		}
	}
	// Last resort: return the raw extracted text, matching Python.
	return extracted, true
}

func daysInMonth(year, month int) int {
	switch month {
	case 1, 3, 5, 7, 8, 10, 12:
		return 31
	case 4, 6, 9, 11:
		return 30
	case 2:
		if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
			return 29
		}
		return 28
	default:
		return 0
	}
}

func formatTimestampMillis(year, month, day, hour, min, sec, millis int) string {
	var buf [23]byte
	buf[0] = byte('0' + (year/1000)%10)
	buf[1] = byte('0' + (year/100)%10)
	buf[2] = byte('0' + (year/10)%10)
	buf[3] = byte('0' + year%10)
	buf[4] = '-'
	buf[5] = byte('0' + month/10)
	buf[6] = byte('0' + month%10)
	buf[7] = '-'
	buf[8] = byte('0' + day/10)
	buf[9] = byte('0' + day%10)
	buf[10] = ' '
	buf[11] = byte('0' + hour/10)
	buf[12] = byte('0' + hour%10)
	buf[13] = ':'
	buf[14] = byte('0' + min/10)
	buf[15] = byte('0' + min%10)
	buf[16] = ':'
	buf[17] = byte('0' + sec/10)
	buf[18] = byte('0' + sec%10)
	buf[19] = '.'
	buf[20] = byte('0' + (millis/100)%10)
	buf[21] = byte('0' + (millis/10)%10)
	buf[22] = byte('0' + millis%10)
	return string(buf[:])
}

// tryParseISOPrefix is a byte-level fast path for pattern 0 of
// autoTimestampPatterns when the line starts with YYYY-MM-DD[T ]HH:MM:SS at
// offset 0. It preserves exact regex word-boundary semantics (including
// trailing-Z fraction dropping) and returns ("", false) to fall back to the
// regex loop on any ambiguous boundary or invalid calendar date.
func tryParseISOPrefix(rawLine string, tzOffsetHours float64) (string, bool) {
	n := len(rawLine)
	if n < 19 {
		return "", false
	}
	if rawLine[4] != '-' || rawLine[7] != '-' ||
		(rawLine[10] != ' ' && rawLine[10] != 'T') ||
		rawLine[13] != ':' || rawLine[16] != ':' {
		return "", false
	}
	if !isASCIIDigit(rawLine[0]) || !isASCIIDigit(rawLine[1]) || !isASCIIDigit(rawLine[2]) || !isASCIIDigit(rawLine[3]) ||
		!isASCIIDigit(rawLine[5]) || !isASCIIDigit(rawLine[6]) ||
		!isASCIIDigit(rawLine[8]) || !isASCIIDigit(rawLine[9]) ||
		!isASCIIDigit(rawLine[11]) || !isASCIIDigit(rawLine[12]) ||
		!isASCIIDigit(rawLine[14]) || !isASCIIDigit(rawLine[15]) ||
		!isASCIIDigit(rawLine[17]) || !isASCIIDigit(rawLine[18]) {
		return "", false
	}

	pos := 19
	var fracDur time.Duration
	fracStart := -1
	fracEnd := -1
	fracVal := 0
	if pos+1 < n && (rawLine[pos] == '.' || rawLine[pos] == ',') && isASCIIDigit(rawLine[pos+1]) {
		fracStart = pos
		j := pos + 1
		for j < n && isASCIIDigit(rawLine[j]) {
			if j-(pos+1) < 6 {
				fracVal = fracVal*10 + int(rawLine[j]-'0')
			}
			j++
		}
		fracEnd = j
		pos = j
	}

	// Optional timezone suffix: (?:[+-][\d:]+|Z)?
	if pos < n {
		switch rawLine[pos] {
		case 'Z':
			pos++
		case '+', '-':
			if pos+1 < n && (isASCIIDigit(rawLine[pos+1]) || rawLine[pos+1] == ':') {
				pos += 2
				for pos < n && (isASCIIDigit(rawLine[pos]) || rawLine[pos] == ':') {
					pos++
				}
			}
		}
	}

	// Enforce the trailing \b word boundary of pattern 0. If the match ends on a
	// non-word char (e.g. "+02:") or is followed by a word char, fall back to
	// the regex loop for exact RE2 backtracking semantics.
	if !isWordChar(rawLine[pos-1]) || (pos < n && isWordChar(rawLine[pos])) {
		return "", false
	}

	year := int(rawLine[0]-'0')*1000 + int(rawLine[1]-'0')*100 + int(rawLine[2]-'0')*10 + int(rawLine[3]-'0')
	month := int(rawLine[5]-'0')*10 + int(rawLine[6]-'0')
	day := int(rawLine[8]-'0')*10 + int(rawLine[9]-'0')
	hour := int(rawLine[11]-'0')*10 + int(rawLine[12]-'0')
	min := int(rawLine[14]-'0')*10 + int(rawLine[15]-'0')
	sec := int(rawLine[17]-'0')*10 + int(rawLine[18]-'0')

	if month < 1 || month > 12 || day < 1 || day > daysInMonth(year, month) ||
		hour > 23 || min > 59 || sec > 59 {
		return "", false
	}

	// Apply fraction only if it satisfies `[:\d]([.,]\d{1,6})\b` inside
	// extracted = rawLine[:pos] (so trailing "Z" or >6 digits drops fraction).
	if fracStart != -1 {
		digits := fracEnd - (fracStart + 1)
		if digits <= 6 && (fracEnd == pos || !isWordChar(rawLine[fracEnd])) {
			fracDur = time.Duration(fracVal) * fracPow10Nsec[digits]
		}
	}

	if tzOffsetHours == 0 {
		return formatTimestampMillis(year, month, day, hour, min, sec, int(fracDur/time.Millisecond)), true
	}

	t := time.Date(year, time.Month(month), day, hour, min, sec, int(fracDur), time.UTC)
	t = t.Add(time.Duration(tzOffsetHours * float64(time.Hour)))
	return t.Format("2006-01-02 15:04:05.000"), true
}

// autoDetectTimestamp ports _auto_detect_timestamp (metadata_extractor.py:134-147):
// try every pattern, keep the parse that matched earliest in the line.
func autoDetectTimestamp(rawLine string, tzOffsetHours float64) (string, bool) {
	if ts, ok := tryParseISOPrefix(rawLine, tzOffsetHours); ok {
		return ts, true
	}

	bestStart := len(rawLine)
	var bestParsed string
	found := false

	for _, p := range autoTimestampPatterns {
		loc := p.re.FindStringSubmatchIndex(rawLine)
		if loc == nil || loc[0] >= bestStart {
			continue
		}
		extracted := rawLine[loc[2]:loc[3]]
		if ts, ok := parseTimestamp(extracted, p.cf, tzOffsetHours); ok {
			bestStart = loc[0]
			bestParsed = ts
			found = true
			if bestStart == 0 {
				break
			}
		}
	}
	return bestParsed, found
}

// extractCLFAndLevel ports _extract_clf_and_level (metadata_extractor.py:150-178).
func extractCLFAndLevel(rawLine string) (level, httpMethod, httpStatus string) {
	level = "INFO"

	if strings.IndexByte(rawLine, '"') != -1 {
		if loc := reHTTPCLF.FindStringSubmatchIndex(rawLine); loc != nil {
			httpMethod = rawLine[loc[2]:loc[3]]
			httpStatus = rawLine[loc[4]:loc[5]]
			if status, err := strconv.Atoi(httpStatus); err == nil {
				switch {
				case status >= 500:
					level = "ERROR"
				case status >= 400:
					level = "WARN"
				case status >= 300:
					level = "DEBUG"
				default:
					level = "INFO"
				}
			}
		}
	}

	if loc := reLevel.FindStringSubmatchIndex(rawLine); loc != nil {
		lvl := strings.ToUpper(rawLine[loc[2]:loc[3]])
		if lvl == "WARNING" {
			lvl = "WARN"
		}
		level = lvl
	}

	return level, httpMethod, httpStatus
}

// ParserConfig holds source-wide parsing overrides, mirroring the
// parser_config dict consumed by metadata_extractor.py's extract functions.
type ParserConfig struct {
	// TimestampRegex + TimestampFormat: a user-defined regex (optionally
	// with a "timestamp" named group) and strptime-style format string.
	// Highest priority timestamp source.
	TimestampRegex  string
	TimestampFormat string

	// Regex: a source-wide regex whose named groups ("timestamp", "level",
	// "message") can additionally override level/message. Tried only if
	// TimestampRegex didn't resolve a timestamp.
	Regex string

	// TimestampAutoDetect defaults to true (nil behaves as true), matching
	// parser_config.get("timestamp_auto_detect", True).
	TimestampAutoDetect *bool
}

func (c *ParserConfig) autoDetectEnabled() bool {
	if c == nil || c.TimestampAutoDetect == nil {
		return true
	}
	return *c.TimestampAutoDetect
}

// Rule is a user-defined facet-extraction rule: a regex whose named group
// (matching Name) or positional Group captures a facet value.
type Rule struct {
	Name  string
	Regex string
	Group int // 1-based; 0 defaults to 1, matching rule.get("group", 1)

	// Enabled defaults to true (nil behaves as true), matching
	// rule.get("enabled", True). Set to a pointer to false to disable.
	Enabled *bool
}

type compiledRule struct {
	name     string
	re       *regexp.Regexp
	namedIdx int
	group    int
}

// Extractor holds precompiled parser and custom facet regular expressions so
// metadata extraction can be reused across many log lines without recompiling
// patterns per line. An Extractor is strictly immutable after construction and
// safe for concurrent use by multiple goroutines without locks.
type Extractor struct {
	tsRe          *regexp.Regexp
	tsGroupIdx    int
	tsHasSubexp   bool
	tsFormat      *compiledFormat
	lineRe        *regexp.Regexp
	lineTSIdx     int
	lineHasSubexp bool
	lineLevelIdx  int
	lineMsgIdx    int
	autoDetect    bool
	tzOffsetHours float64
	rules         []compiledRule
}

// NewExtractor compiles parserConfig and enabled customRules once into an
// immutable, reusable Extractor. Invalid custom rule regexes are logged once
// and skipped; invalid parser regexes are silently ignored so extraction falls
// through to auto-detection, matching ExtractLogMetadata's error handling.
func NewExtractor(customRules []Rule, parserConfig *ParserConfig, tzOffsetHours float64) *Extractor {
	e := &Extractor{
		tsGroupIdx:    -1,
		lineTSIdx:     -1,
		lineLevelIdx:  -1,
		lineMsgIdx:    -1,
		autoDetect:    parserConfig.autoDetectEnabled(),
		tzOffsetHours: tzOffsetHours,
	}

	if parserConfig != nil {
		if parserConfig.TimestampFormat != "" {
			cf := compileFormat(parserConfig.TimestampFormat)
			e.tsFormat = &cf
		}
		if parserConfig.TimestampRegex != "" {
			if re, err := regexp.Compile(parserConfig.TimestampRegex); err == nil {
				names := re.SubexpNames()
				e.tsRe = re
				e.tsGroupIdx = indexOfName(names, "timestamp")
				e.tsHasSubexp = len(names) > 1
			}
		}
		if parserConfig.Regex != "" {
			if re, err := regexp.Compile(parserConfig.Regex); err == nil {
				names := re.SubexpNames()
				e.lineRe = re
				e.lineTSIdx = indexOfName(names, "timestamp")
				e.lineHasSubexp = len(names) > 1
				e.lineLevelIdx = indexOfName(names, "level")
				e.lineMsgIdx = indexOfName(names, "message")
			}
		}
	}

	if len(customRules) > 0 {
		compiled := make([]compiledRule, 0, len(customRules))
		for _, rule := range customRules {
			if rule.Enabled != nil && !*rule.Enabled {
				continue
			}
			if rule.Regex == "" || rule.Name == "" {
				continue
			}
			re, err := regexp.Compile(rule.Regex)
			if err != nil {
				log.Printf("metadata: custom extraction rule %q failed to compile: %v", rule.Name, err)
				continue
			}
			group := rule.Group
			if group == 0 {
				group = 1
			}
			compiled = append(compiled, compiledRule{
				name:     rule.Name,
				re:       re,
				namedIdx: indexOfName(re.SubexpNames(), rule.Name),
				group:    group,
			})
		}
		e.rules = compiled
	}

	return e
}

var defaultExtractor = NewExtractor(nil, nil, 0)

// extractTimestampAndMessage ports _extract_timestamp_and_message
// (metadata_extractor.py:181-212) using precompiled patterns.
func (e *Extractor) extractTimestampAndMessage(rawLine string, currentLevel string) (timestamp, level, message string) {
	level = currentLevel
	message = rawLine

	if e.tsRe != nil {
		if loc := e.tsRe.FindStringSubmatchIndex(rawLine); loc != nil {
			if ts, ok := timestampFromMatchIdx(rawLine, e.tsGroupIdx, e.tsHasSubexp, loc, e.tzOffsetHours, e.tsFormat); ok {
				timestamp = ts
			}
		}
	}

	if timestamp == "" && e.lineRe != nil {
		if loc := e.lineRe.FindStringSubmatchIndex(rawLine); loc != nil {
			if ts, ok := timestampFromMatchIdx(rawLine, e.lineTSIdx, e.lineHasSubexp, loc, e.tzOffsetHours, nil); ok {
				timestamp = ts
			}
			if e.lineLevelIdx != -1 && loc[2*e.lineLevelIdx] != -1 {
				level = strings.ToUpper(rawLine[loc[2*e.lineLevelIdx]:loc[2*e.lineLevelIdx+1]])
			}
			if e.lineMsgIdx != -1 && loc[2*e.lineMsgIdx] != -1 {
				message = rawLine[loc[2*e.lineMsgIdx]:loc[2*e.lineMsgIdx+1]]
			}
		}
	}

	if timestamp == "" && e.autoDetect {
		if ts, ok := autoDetectTimestamp(rawLine, e.tzOffsetHours); ok {
			timestamp = ts
		}
	}

	return timestamp, level, message
}

// extractBaseMetadata ports _extract_base_metadata (metadata_extractor.py:215-236).
// Only the first line of a multiline block is parsed for timestamp/level;
// the remainder is reattached to Message.
func (e *Extractor) extractBaseMetadata(rawLine string) (timestamp, level, message, httpMethod, httpStatus string) {
	firstLine := rawLine
	rest := ""
	hasRest := false
	if idx := strings.IndexByte(rawLine, '\n'); idx != -1 {
		firstLine = rawLine[:idx]
		rest = rawLine[idx+1:]
		hasRest = true
	}

	level, httpMethod, httpStatus = extractCLFAndLevel(firstLine)
	timestamp, level, message = e.extractTimestampAndMessage(firstLine, level)

	if timestamp == "" {
		timestamp = time.Now().Format("2006-01-02 15:04:05")
	}
	if hasRest {
		message = message + "\n" + rest
	}
	return timestamp, level, message, httpMethod, httpStatus
}

// applyCustomExtractions ports _apply_custom_extractions (metadata_extractor.py:239-247).
func (e *Extractor) applyCustomExtractions(rawLine string, facets map[string]string) {
	for _, rule := range e.rules {
		applyCompiledCustomRule(rawLine, rule, facets)
	}
}

// applyCompiledCustomRule ports _apply_single_custom_rule (metadata_extractor.py:250-267)
// using a precompiled rule. Any panic is caught and skipped, never propagated —
// a broken custom rule must not break ingestion of the line.
func applyCompiledCustomRule(rawLine string, rule compiledRule, facets map[string]string) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("metadata: custom extraction rule %q panicked: %v", rule.name, r)
		}
	}()

	m := rule.re.FindStringSubmatch(rawLine)
	if m == nil {
		return
	}

	if rule.namedIdx != -1 && rule.namedIdx < len(m) {
		facets[rule.name] = m[rule.namedIdx]
		return
	}

	if rule.group < len(m) {
		facets[rule.name] = m[rule.group]
	}
}

// Extract derives structured Metadata from rawLine using the Extractor's
// precompiled patterns. Auto-extracted CLF facets (http_method, http_status)
// are always included; custom rules run afterward and may override them.
func (e *Extractor) Extract(rawLine string) Metadata {
	return e.ExtractWithIngestTimestamp(rawLine, time.Now().Format("2006-01-02 15:04:05"))
}

// ExtractWithIngestTimestamp behaves identically to Extract, but uses the
// caller-provided ingestTS instead of formatting time.Now() on every line.
// Batch callers that share a single ingest timestamp (or discard
// IngestTimestamp) can pass a preformatted value or "" to avoid per-line clock
// and formatting overhead.
func (e *Extractor) ExtractWithIngestTimestamp(rawLine, ingestTS string) Metadata {
	if e == nil {
		e = defaultExtractor
	}
	timestamp, level, message, httpMethod, httpStatus := e.extractBaseMetadata(rawLine)

	capHint := len(e.rules)
	if httpMethod != "" {
		capHint += 2
	}
	facets := make(map[string]string, capHint)
	if httpMethod != "" {
		facets["http_method"] = httpMethod
		facets["http_status"] = httpStatus
	}
	e.applyCustomExtractions(rawLine, facets)

	return Metadata{
		Timestamp:       timestamp,
		IngestTimestamp: ingestTS,
		Level:           level,
		Message:         message,
		Facets:          facets,
	}
}

// IsNewLogHeader ports is_new_log_header (metadata_extractor.py:270-279): a
// line starting with whitespace is a continuation (stack trace / multiline
// body), not a new log entry.
func IsNewLogHeader(line string) bool {
	if line == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(line)
	return !unicode.IsSpace(r)
}

// Metadata is the structured result of ExtractLogMetadata, mirroring the
// dict returned by extract_log_metadata (metadata_extractor.py:282-311).
type Metadata struct {
	Timestamp       string
	IngestTimestamp string
	Level           string
	Message         string
	Facets          map[string]string
}

// ExtractLogMetadata ports extract_log_metadata (metadata_extractor.py:282-311).
// Auto-extracted CLF facets (http_method, http_status) are always included;
// custom rules run afterward and may override them.
func ExtractLogMetadata(rawLine string, customRules []Rule, parserConfig *ParserConfig, tzOffsetHours float64) Metadata {
	if len(customRules) == 0 && parserConfig == nil && tzOffsetHours == 0 {
		return defaultExtractor.Extract(rawLine)
	}
	return NewExtractor(customRules, parserConfig, tzOffsetHours).Extract(rawLine)
}
