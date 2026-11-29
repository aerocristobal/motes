// SPDX-License-Identifier: MIT
package core

import "testing"

// STORY-BM25-001: BM25 scores moved to the standard scale (a single distinctive
// term scores about its idf, ~3.5-6), so all three static min_score defaults
// were recalibrated together with the adaptive bases in internal/strata.
func TestDefaultConfig_BM25ThresholdsRecalibrated(t *testing.T) {
	cfg := DefaultConfig()
	cases := []struct {
		name string
		got  float64
		want float64
	}{
		{"dream.pre_scan.content_similarity.min_score", cfg.Dream.PreScan.ContentSimilarity.MinScore, 3.0},
		{"linking.min_score", cfg.Linking.MinScore, 6.0},
		{"strata.retrieval.min_relevance_score", cfg.Strata.Retrieval.MinRelevanceScore, 3.0},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
	// The pre-scanner treats the content-similarity default as "use the
	// adaptive threshold", so the config default must equal the sentinel.
	if cfg.Dream.PreScan.ContentSimilarity.MinScore != DefaultContentSimilarityMinScore {
		t.Error("content_similarity default must equal DefaultContentSimilarityMinScore")
	}
}
