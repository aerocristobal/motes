// SPDX-License-Identifier: MIT

// Package eval measures retrieval quality over a labelled query set.
package eval

// Case is one labelled query: any of Relevant counts as a correct result.
type Case struct {
	Kind     string   `json:"kind"`
	Query    string   `json:"query"`
	Relevant []string `json:"relevant"`
}

// Ranker returns document IDs for a query, best first.
type Ranker func(query string) []string

// Metrics holds averages over a query set.
type Metrics struct {
	N       int
	RecallK float64 // share of cases with a relevant document in the top k
	MRR     float64 // mean reciprocal rank of the first relevant document, within the top k
}

// Evaluate scores rank against cases at cutoff k.
func Evaluate(cases []Case, rank Ranker, k int) Metrics {
	m := Metrics{N: len(cases)}
	if m.N == 0 {
		return m
	}
	for _, c := range cases {
		relevant := make(map[string]bool, len(c.Relevant))
		for _, id := range c.Relevant {
			relevant[id] = true
		}
		for i, id := range rank(c.Query) {
			if i >= k {
				break
			}
			if relevant[id] {
				m.RecallK++
				m.MRR += 1 / float64(i+1)
				break
			}
		}
	}
	m.RecallK /= float64(m.N)
	m.MRR /= float64(m.N)
	return m
}
