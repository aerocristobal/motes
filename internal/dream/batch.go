// SPDX-License-Identifier: MIT
package dream

import (
	"sort"

	"motes/internal/core"
)

// BatchConstructor implements hybrid batching: tag-clustered then interleaved.
type BatchConstructor struct {
	config     core.BatchingConfig
	moteReader func(string) (*core.Mote, error)
}

// NewBatchConstructor creates a batch constructor.
func NewBatchConstructor(cfg core.BatchingConfig, reader func(string) (*core.Mote, error)) *BatchConstructor {
	return &BatchConstructor{config: cfg, moteReader: reader}
}

// Build creates batches from scan results using hybrid batching.
func (bc *BatchConstructor) Build(candidates *ScanResult) []Batch {
	maxPerBatch := bc.config.MaxMotesPerBatch
	if maxPerBatch <= 0 {
		maxPerBatch = 50
	}
	clusteredFrac := bc.config.ClusteredFraction
	if clusteredFrac <= 0 {
		clusteredFrac = 0.6
	}

	// Collect all unique mote IDs and their associated tasks
	moteTaskMap := map[string]map[string]bool{}
	addMotes := func(ids []string, task string) {
		for _, id := range ids {
			if moteTaskMap[id] == nil {
				moteTaskMap[id] = map[string]bool{}
			}
			moteTaskMap[id][task] = true
		}
	}
	addPairs := func(pairs []MotePair, task string) {
		for _, p := range pairs {
			if moteTaskMap[p.A] == nil {
				moteTaskMap[p.A] = map[string]bool{}
			}
			moteTaskMap[p.A][task] = true
			if moteTaskMap[p.B] == nil {
				moteTaskMap[p.B] = map[string]bool{}
			}
			moteTaskMap[p.B][task] = true
		}
	}

	addPairs(candidates.LinkCandidates, "link_inference")
	addPairs(candidates.ContentLinkCandidates, "content_link_review")
	addPairs(candidates.ContradictionCandidates, "contradiction_detection")
	addMotes(candidates.StaleMotes, "staleness_evaluation")
	addMotes(candidates.CompressionCandidates, "compression")
	addMotes(candidates.UncrystallizedIssues, "crystallization")
	for _, ce := range candidates.ConstellationEvolution {
		if moteTaskMap[ce.ConstellationID] == nil {
			moteTaskMap[ce.ConstellationID] = map[string]bool{}
		}
		moteTaskMap[ce.ConstellationID]["constellation_evolution"] = true
	}
	for _, mc := range candidates.MergeCandidates {
		addMotes(mc.MoteIDs, "merge_review")
	}
	for _, sc := range candidates.SignalCandidates {
		if moteTaskMap[sc.MoteID] == nil {
			moteTaskMap[sc.MoteID] = map[string]bool{}
		}
		moteTaskMap[sc.MoteID]["signal_discovery"] = true
	}
	for _, ac := range candidates.ActionCandidates {
		if moteTaskMap[ac.MoteID] == nil {
			moteTaskMap[ac.MoteID] = map[string]bool{}
		}
		moteTaskMap[ac.MoteID]["action_extraction"] = true
	}
	for _, ot := range candidates.OverloadedTags {
		// Tag overload doesn't map directly to motes, but we include for batch prompt context
		_ = ot
	}

	if len(moteTaskMap) == 0 {
		return nil
	}

	// Build mote-to-tag map for clustering
	moteIDs := make([]string, 0, len(moteTaskMap))
	for id := range moteTaskMap {
		moteIDs = append(moteIDs, id)
	}
	sort.Strings(moteIDs)

	// Read motes for tag info
	moteTags := map[string][]string{}
	for _, id := range moteIDs {
		m, err := bc.moteReader(id)
		if err != nil {
			continue
		}
		moteTags[id] = m.Tags
	}

	// Phase A: Tag-clustered batches
	clusteredCount := int(float64(len(moteIDs)) * clusteredFrac)
	if clusteredCount > len(moteIDs) {
		clusteredCount = len(moteIDs)
	}

	// Cluster by primary (most common) tag
	tagGroups := map[string][]string{}
	assigned := map[string]bool{}
	for _, id := range moteIDs {
		tags := moteTags[id]
		if len(tags) > 0 {
			tagGroups[tags[0]] = append(tagGroups[tags[0]], id)
		}
	}

	// Sort tag groups by size descending
	type tagGroup struct {
		tag string
		ids []string
	}
	var sortedGroups []tagGroup
	for tag, ids := range tagGroups {
		sortedGroups = append(sortedGroups, tagGroup{tag, ids})
	}
	sort.Slice(sortedGroups, func(i, j int) bool {
		if len(sortedGroups[i].ids) != len(sortedGroups[j].ids) {
			return len(sortedGroups[i].ids) > len(sortedGroups[j].ids)
		}
		return sortedGroups[i].tag < sortedGroups[j].tag
	})

	var batches []Batch
	clusteredAssigned := 0
	for _, g := range sortedGroups {
		if clusteredAssigned >= clusteredCount {
			break
		}
		// Build batches from this tag group
		var batchIDs []string
		for _, id := range g.ids {
			if assigned[id] || clusteredAssigned >= clusteredCount {
				continue
			}
			batchIDs = append(batchIDs, id)
			assigned[id] = true
			clusteredAssigned++
			if len(batchIDs) >= maxPerBatch {
				batches = append(batches, Batch{
					Phase:          "clustered",
					PrimaryCluster: g.tag,
					MoteIDs:        batchIDs,
					Tasks:          collectTasks(batchIDs, moteTaskMap),
				})
				batchIDs = nil
			}
		}
		if len(batchIDs) > 0 {
			batches = append(batches, Batch{
				Phase:          "clustered",
				PrimaryCluster: g.tag,
				MoteIDs:        batchIDs,
				Tasks:          collectTasks(batchIDs, moteTaskMap),
			})
		}
	}

	// Phase B: Interleaved batches from remaining motes
	var remaining []string
	for _, id := range moteIDs {
		if !assigned[id] {
			remaining = append(remaining, id)
		}
	}
	for i := 0; i < len(remaining); i += maxPerBatch {
		end := i + maxPerBatch
		if end > len(remaining) {
			end = len(remaining)
		}
		chunk := remaining[i:end]
		batches = append(batches, Batch{
			Phase:   "interleaved",
			MoteIDs: chunk,
			Tasks:   collectTasks(chunk, moteTaskMap),
		})
	}

	// Ensure merge cluster co-location: all members of each cluster must be in the same batch
	batches = ensureMergeCoLocation(batches, candidates.MergeCandidates, moteTaskMap)

	// Put both members of every candidate pair into at least one batch, then
	// record the pairs each batch can be asked about.
	pairs := candidatePairs(candidates)
	coLocatePairs(batches, pairs, maxPerBatch, moteTaskMap)

	// Apply MaxBatches cap: prefer clustered batches (higher information density)
	maxBatches := bc.config.MaxBatches
	if maxBatches > 0 && len(batches) > maxBatches {
		// Stable sort: clustered batches first, then interleaved
		sort.SliceStable(batches, func(i, j int) bool {
			if batches[i].Phase == "clustered" && batches[j].Phase != "clustered" {
				return true
			}
			return false
		})
		batches = batches[:maxBatches]
	}

	for i := range batches {
		batches[i].Pairs = pairsWithin(batches[i].MoteIDs, pairs)
	}

	compression := make(map[string]bool, len(candidates.CompressionCandidates))
	for _, id := range candidates.CompressionCandidates {
		compression[id] = true
	}
	for i := range batches {
		for _, id := range batches[i].MoteIDs {
			if compression[id] {
				batches[i].CompressionIDs = append(batches[i].CompressionIDs, id)
			}
		}
	}

	return batches
}

// ensureMergeCoLocation moves scattered merge cluster members into the batch containing the majority.
func ensureMergeCoLocation(batches []Batch, clusters []MergeCluster, moteTaskMap map[string]map[string]bool) []Batch {
	for _, mc := range clusters {
		if len(mc.MoteIDs) == 0 {
			continue
		}
		clusterSet := make(map[string]bool, len(mc.MoteIDs))
		for _, id := range mc.MoteIDs {
			clusterSet[id] = true
		}

		// Find which batch has the most members
		batchCounts := make(map[int]int)
		moteInBatch := make(map[string]int)
		for bi, b := range batches {
			for _, id := range b.MoteIDs {
				if clusterSet[id] {
					batchCounts[bi]++
					moteInBatch[id] = bi
				}
			}
		}

		// Find majority batch
		majorityBatch := -1
		majorityCount := 0
		for bi, count := range batchCounts {
			if count > majorityCount {
				majorityCount = count
				majorityBatch = bi
			}
		}
		if majorityBatch < 0 || len(batchCounts) <= 1 {
			continue // All in one batch or not found
		}

		// Move scattered members to majority batch
		for id := range clusterSet {
			bi, ok := moteInBatch[id]
			if !ok || bi == majorityBatch {
				continue
			}
			// Remove from old batch
			var remaining []string
			for _, mid := range batches[bi].MoteIDs {
				if mid != id {
					remaining = append(remaining, mid)
				}
			}
			batches[bi].MoteIDs = remaining
			batches[bi].Tasks = collectTasks(remaining, moteTaskMap)

			// Add to majority batch
			batches[majorityBatch].MoteIDs = append(batches[majorityBatch].MoteIDs, id)
		}
		batches[majorityBatch].Tasks = collectTasks(batches[majorityBatch].MoteIDs, moteTaskMap)
	}

	// Remove empty batches
	var result []Batch
	for _, b := range batches {
		if len(b.MoteIDs) > 0 {
			result = append(result, b)
		}
	}
	return result
}

func collectTasks(ids []string, moteTaskMap map[string]map[string]bool) []string {
	taskSet := map[string]bool{}
	for _, id := range ids {
		for task := range moteTaskMap[id] {
			taskSet[task] = true
		}
	}
	tasks := make([]string, 0, len(taskSet))
	for t := range taskSet {
		tasks = append(tasks, t)
	}
	sort.Strings(tasks)
	return tasks
}

// candidatePairs lists every pre-scan pair with the task it was found for,
// contradictions first, then links by strength.
func candidatePairs(sr *ScanResult) []CandidatePair {
	var out []CandidatePair
	seen := map[[2]string]bool{}
	add := func(pairs []MotePair, task string) {
		for _, p := range pairs {
			key := unorderedKey(p.A, p.B)
			if p.A == p.B || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, CandidatePair{A: p.A, B: p.B, Task: task})
		}
	}
	add(sr.ContradictionCandidates, "contradiction_detection")
	add(sr.LinkCandidates, "link_inference")
	add(sr.ContentLinkCandidates, "content_link_review")
	return out
}

func unorderedKey(a, b string) [2]string {
	if a > b {
		a, b = b, a
	}
	return [2]string{a, b}
}

// coLocatePairs copies a pair's partner into a batch that already holds one
// member, for pairs no batch holds in full. A batch may grow to twice the cap.
func coLocatePairs(batches []Batch, pairs []CandidatePair, maxPerBatch int, tasks map[string]map[string]bool) {
	has := make([]map[string]bool, len(batches))
	for i, b := range batches {
		has[i] = map[string]bool{}
		for _, id := range b.MoteIDs {
			has[i][id] = true
		}
	}
	for _, p := range pairs {
		host, missing := -1, ""
		for i := range batches {
			a, b := has[i][p.A], has[i][p.B]
			if a && b {
				host, missing = -1, ""
				break
			}
			if (a || b) && host < 0 && len(batches[i].MoteIDs) < 2*maxPerBatch {
				host, missing = i, p.A
				if a {
					missing = p.B
				}
			}
		}
		if host >= 0 {
			batches[host].MoteIDs = append(batches[host].MoteIDs, missing)
			batches[host].Tasks = collectTasks(batches[host].MoteIDs, tasks)
			has[host][missing] = true
		}
	}
}

// maxPairsPerBatch bounds the pair list added to one batch prompt.
const maxPairsPerBatch = 30

func pairsWithin(ids []string, pairs []CandidatePair) []CandidatePair {
	in := make(map[string]bool, len(ids))
	for _, id := range ids {
		in[id] = true
	}
	var out []CandidatePair
	for _, p := range pairs {
		if in[p.A] && in[p.B] && len(out) < maxPairsPerBatch {
			out = append(out, p)
		}
	}
	return out
}
