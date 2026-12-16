package drain3

import (
	"regexp"
	"strings"
)

// maskToken finds "<LABEL>" placeholders in a mined template — both mask
// labels (e.g. "<IP>") and Drain's own wildcard ("<*>") — assuming the
// default mask prefix/suffix "<"/">" (true for every Config this package
// ever constructs; DefaultConfig and every caller in this migration keep
// parser.py's own defaults, which never override them either).
var maskToken = regexp.MustCompile(`<[^<>]+>`)

// extractFacets ports TemplateMiner.extract_parameters(exact_matching=false)
// (template_miner.py:190-234, 236-314): given a mined template (containing
// "<LABEL>" placeholders) and the ORIGINAL, unmasked log line, it rebuilds
// a regex from the template — literal spans escaped (with whitespace runs
// relaxed to `\s+`, matching template_miner.py:311-312's
// `re.sub(r"\\ ", r"\\s+", ...)` applied to a `re.escape`d template, since
// Python's re.escape escapes spaces too) and each "<LABEL>" placeholder
// replaced with a non-greedy capture group — then matches it against the
// log line and returns one facet per captured group whose label isn't the
// bare wildcard "*". Facet keys are lowercased mask labels, matching
// parser.py:75 (`param.mask_name.strip("<>").lower()`).
//
// Simplification versus Python: this only implements the
// exact_matching=false code path (parser.py always calls
// extract_parameters with exact_matching=false — see parser.py:71), which
// uses a generic ".+?" capture for every placeholder regardless of label.
// Python's exact_matching=true path additionally plugs each mask's own
// regex pattern into its capture group (falling back to named-group
// renaming to avoid collisions); since parser.py never exercises that path,
// it isn't ported here, and this function doesn't need per-mask patterns
// at all — only where each label sits in the template.
//
// Because every position gets a distinct capture group in strict left-to-
// right order, this also doesn't need Python's synthetic p_0/p_1/...
// group-naming scheme (which exists there to give every occurrence of a
// possibly-repeated mask name its own regex group) — positional submatches
// already line up 1:1 with the labels slice built alongside the pattern.
// facetExtractor is an immutable, precompiled facet extraction plan cached on
// a LogCluster and rebuilt only when the cluster's template tokens are created
// or widened. When hasNamedLabels is false (literal-only or "<*>" wildcard-only
// templates), re is nil and extractFacets returns an empty map immediately
// without running delimiter replacement or regex matching.
type facetExtractor struct {
	re             *regexp.Regexp
	labels         []string // ordered placeholder labels; named labels are pre-lowercased, wildcards stay "*"
	hasNamedLabels bool
}

var emptyFacetExtractor = &facetExtractor{}

// compileExtraDelimiters precompiles valid ExtraDelimiters patterns once at
// Miner construction time, silently skipping patterns that fail regexp.Compile
// to preserve the per-line fallback behavior.
func compileExtraDelimiters(delimiters []string) []*regexp.Regexp {
	if len(delimiters) == 0 {
		return nil
	}
	compiled := make([]*regexp.Regexp, 0, len(delimiters))
	for _, d := range delimiters {
		if re, err := regexp.Compile(d); err == nil {
			compiled = append(compiled, re)
		}
	}
	return compiled
}

// compileFacetExtractor compiles template's facet extraction regex once per
// cluster template version. Templates containing no named mask labels (empty,
// literal-only, or "<*>" wildcard-only) skip regex compilation and return
// emptyFacetExtractor.
func compileFacetExtractor(template string) *facetExtractor {
	if template == "" {
		return emptyFacetExtractor
	}

	matches := maskToken.FindAllStringIndex(template, -1)
	if len(matches) == 0 {
		return emptyFacetExtractor
	}

	hasNamed := false
	for _, m := range matches {
		if strings.Trim(template[m[0]:m[1]], "<>") != "*" {
			hasNamed = true
			break
		}
	}
	if !hasNamed {
		return emptyFacetExtractor
	}

	var pattern strings.Builder
	pattern.WriteString("^")

	labels := make([]string, 0, len(matches))
	lastEnd := 0
	for _, m := range matches {
		pattern.WriteString(escapeLiteral(template[lastEnd:m[0]]))

		label := strings.Trim(template[m[0]:m[1]], "<>")
		if label != "*" {
			label = strings.ToLower(label)
		}
		labels = append(labels, label)
		pattern.WriteString(`(.+?)`)

		lastEnd = m[1]
	}
	pattern.WriteString(escapeLiteral(template[lastEnd:]))
	pattern.WriteString("$")

	re, err := regexp.Compile(pattern.String())
	if err != nil {
		return emptyFacetExtractor
	}

	return &facetExtractor{
		re:             re,
		labels:         labels,
		hasNamedLabels: true,
	}
}

// extractFacets executes a cluster's precompiled facetExtractor against the
// original, unmasked logLine after applying precompiled extraDelimiters,
// returning lowercased-key facets for every non-wildcard placeholder.
func extractFacets(extractor *facetExtractor, logLine string, extraDelimiters []*regexp.Regexp) map[string]string {
	if extractor == nil || !extractor.hasNamedLabels || extractor.re == nil {
		return map[string]string{}
	}

	for _, re := range extraDelimiters {
		logLine = re.ReplaceAllString(logLine, " ")
	}

	m := extractor.re.FindStringSubmatch(logLine)
	if m == nil {
		return map[string]string{}
	}

	facets := make(map[string]string, len(extractor.labels))
	for i, label := range extractor.labels {
		if label == "*" {
			continue
		}
		facets[label] = m[i+1]
	}
	return facets
}

// escapeLiteral escapes s for use as a literal regex fragment, then relaxes
// single spaces to "\s+" so the extraction regex tolerates irregular
// whitespace in the raw log line.
func escapeLiteral(s string) string {
	return strings.ReplaceAll(regexp.QuoteMeta(s), " ", `\s+`)
}
