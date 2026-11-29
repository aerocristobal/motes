// SPDX-License-Identifier: MIT
package core

import (
	"bytes"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// bm25ThresholdMigrations lists the score thresholds whose default changed
// scale in STORY-BM25-001. `mote init` wrote the old defaults into every
// config.yaml, which would pin them forever, so a value exactly equal to the
// old default is rewritten to the new one. Any other value is a deliberate
// user choice and is left alone (`mote doctor` advises on low ones).
var bm25ThresholdMigrations = []struct {
	path   []string
	oldVal float64
	newVal float64
}{
	{[]string{"dream", "pre_scan", "content_similarity", "min_score"}, 1, DefaultContentSimilarityMinScore},
	{[]string{"linking", "min_score"}, 0.1, DefaultLinkingMinScore},
	{[]string{"strata", "retrieval", "min_relevance_score"}, 0.3, DefaultRetrievalMinRelevanceScore},
}

// migrateBM25Thresholds returns data with old-default BM25 thresholds replaced
// by the new defaults, and whether anything changed. Only the value tokens are
// replaced in the raw bytes, so comments, indentation and every other line stay
// byte-identical. Unparseable YAML is returned unchanged (the caller reports it).
func migrateBM25Thresholds(data []byte) ([]byte, bool) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil || len(doc.Content) == 0 {
		return data, false
	}

	type edit struct {
		line, col, length int
		repl              string
	}
	var edits []edit
	for _, m := range bm25ThresholdMigrations {
		n := yamlLookup(doc.Content[0], m.path)
		if n == nil || n.Kind != yaml.ScalarNode || n.Style != 0 || (n.Tag != "!!int" && n.Tag != "!!float") {
			continue
		}
		v, err := strconv.ParseFloat(n.Value, 64)
		if err != nil || v != m.oldVal {
			continue
		}
		repl := strconv.FormatFloat(m.newVal, 'f', -1, 64)
		if !strings.Contains(repl, ".") {
			repl += ".0"
		}
		edits = append(edits, edit{n.Line, n.Column, len(n.Value), repl})
	}
	if len(edits) == 0 {
		return data, false
	}

	// Apply right-to-left within a line so a replacement that changes the
	// token length cannot shift the columns of edits still to be applied.
	sort.SliceStable(edits, func(i, j int) bool {
		if edits[i].line != edits[j].line {
			return edits[i].line < edits[j].line
		}
		return edits[i].col > edits[j].col
	})

	lines := bytes.SplitAfter(data, []byte("\n"))
	for _, e := range edits {
		if e.line < 1 || e.line > len(lines) {
			return data, false
		}
		line := lines[e.line-1]
		start := byteOffsetOfColumn(line, e.col)
		if start < 0 || start+e.length > len(line) {
			return data, false
		}
		out := make([]byte, 0, len(line)+len(e.repl))
		out = append(out, line[:start]...)
		out = append(out, e.repl...)
		out = append(out, line[start+e.length:]...)
		lines[e.line-1] = out
	}
	return bytes.Join(lines, nil), true
}

// byteOffsetOfColumn converts a 1-based yaml.v3 column (counted in characters)
// to a byte offset within line, or -1 if the line is too short.
func byteOffsetOfColumn(line []byte, col int) int {
	if col < 1 {
		return -1
	}
	s := string(line)
	i := 0
	for off := range s {
		if i == col-1 {
			return off
		}
		i++
	}
	if i == col-1 {
		return len(s)
	}
	return -1
}

// yamlLookup walks nested mapping keys and returns the value node, or nil.
func yamlLookup(n *yaml.Node, path []string) *yaml.Node {
	for _, key := range path {
		if n == nil || n.Kind != yaml.MappingNode {
			return nil
		}
		var next *yaml.Node
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == key {
				next = n.Content[i+1]
				break
			}
		}
		n = next
	}
	return n
}
