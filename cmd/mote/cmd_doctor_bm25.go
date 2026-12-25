// SPDX-License-Identifier: MIT
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
	"motes/internal/core"
)

// bm25ScaleFactor: a min_score is "below the new scale" when it is under
// default/bm25ScaleFactor. Scores rose ~100x for normal-length memories
// (STORY-BM25-001), so a value left over from the old scale is typically 1-2
// orders of magnitude under the new default, while a deliberate loosening of
// the default rarely goes below half of it. A factor of 2 therefore flags old
// values without nagging about intentional tuning.
const bm25ScaleFactor = 2.0

// bm25ScoreKeys are the user-settable BM25 score thresholds whose scale changed.
var bm25ScoreKeys = []struct {
	path []string
	def  float64
}{
	{[]string{"dream", "pre_scan", "content_similarity", "min_score"}, core.DefaultContentSimilarityMinScore},
	{[]string{"linking", "min_score"}, core.DefaultLinkingMinScore},
	{[]string{"strata", "retrieval", "min_relevance_score"}, core.DefaultRetrievalMinRelevanceScore},
}

// runDoctorBM25Advisories warns about explicit min_score overrides in the
// global and project config.yaml that are below the new BM25 scale. It reads
// the raw files (not the merged config) so only keys the user actually wrote
// are reported. Report only; config files are never modified.
func runDoctorBM25Advisories() []string {
	var files []string
	if g := globalConfigPath(); g != "" {
		files = append(files, g)
	}
	if root, err := findMemoryRoot(); err == nil {
		p := filepath.Join(root, "config.yaml")
		if len(files) == 0 || !sameFile(files[0], p) {
			files = append(files, p)
		}
	}
	return bm25OverrideAdvisories(files)
}

// sameFile reports whether two paths name one existing file, even when one
// goes through a symlink (macOS /var -> /private/var).
func sameFile(a, b string) bool {
	ai, errA := os.Stat(a)
	bi, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ai, bi)
}

// globalConfigPath returns the global config.yaml path without the side
// effects of core.GlobalRoot (directory creation, legacy migration) so a
// read-only advisory never changes anything. By the time doctor runs,
// LoadConfig has already resolved and migrated the global root. A test binary
// with no MOTE_GLOBAL_ROOT override gets "" rather than touching the real home.
func globalConfigPath() string {
	home, _ := os.UserHomeDir()
	return globalConfigPathFor(os.Getenv("MOTE_GLOBAL_ROOT"), home, core.IsTestBinary())
}

func globalConfigPathFor(override, home string, testBinary bool) string {
	switch {
	case override != "":
		return filepath.Join(override, "config.yaml")
	case testBinary || home == "":
		return ""
	}
	return filepath.Join(home, ".motes", "config.yaml")
}

// bm25OverrideAdvisories checks each config file for explicit BM25 min_score
// keys below default/bm25ScaleFactor.
func bm25OverrideAdvisories(files []string) []string {
	var out []string
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var raw map[string]any
		if err := yaml.Unmarshal(data, &raw); err != nil {
			continue // LoadConfig already reports malformed YAML
		}
		for _, k := range bm25ScoreKeys {
			v, ok := rawNumber(raw, k.path)
			if !ok || v >= k.def/bm25ScaleFactor {
				continue
			}
			out = append(out, fmt.Sprintf(
				"%s sets %s = %g, below the BM25 scoring scale (default %g). Scores were rescaled by the BM25 length-normalisation fix, so values from the old scale now match nearly everything. Raise it or delete the key to use the default; the file was not modified.",
				f, joinKey(k.path), v, k.def))
		}
	}
	return out
}

// rawNumber walks nested maps and returns the numeric value at path, if the key
// is present and numeric.
func rawNumber(m map[string]any, path []string) (float64, bool) {
	var cur any = m
	for _, p := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return 0, false
		}
		if cur, ok = mm[p]; !ok {
			return 0, false
		}
	}
	switch n := cur.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	}
	return 0, false
}

func joinKey(path []string) string {
	s := path[0]
	for _, p := range path[1:] {
		s += "." + p
	}
	return s
}
