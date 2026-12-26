// SPDX-License-Identifier: MIT
package dream

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"motes/internal/core"
)

// The task approach asks a model one narrow question per candidate. Small local
// models answer these far more reliably than a multi-mote, multi-task prompt.

// PromptVersion identifies the task prompts and schemas. Change it whenever
// either changes: it keys the verdict cache and labels telemetry.
const PromptVersion = "task-v4"

// Task names.
const (
	TaskPair      = "pair"
	TaskAction    = "action"
	TaskTags      = "tags"
	TaskCompress  = "compress"
	TaskMerge     = "merge"
	TaskDirection = "direction"
)

// Pair relations.
const (
	RelNone       = "none"
	RelRelates    = "relates_to"
	RelABuildsOnB = "a_builds_on_b"
	RelBBuildsOnA = "b_builds_on_a"
	RelConflict   = "contradicts"
	RelDuplicate  = "duplicate"
)

const (
	taskBodyWords  = 180
	maxActionRunes = 120
	maxVocabTags   = 60
	maxNewTags     = 2
)

const taskSystem = "You maintain a developer knowledge base. Judge only what the notes say. Answer with one JSON object."

// pairAnswer's field order matters: the model names each note's subject before
// it may claim a link. Without that, small models link any two notes that share
// a tool or a tag.
type pairAnswer struct {
	SubjectA    string `json:"subject_a"`
	SubjectB    string `json:"subject_b"`
	SameSubject bool   `json:"same_subject"`
	Reason      string `json:"reason"`
	Evidence    string `json:"evidence"`
	Relation    string `json:"relation"`
}

type actionAnswer struct {
	Action string `json:"action"`
}

type tagAnswer struct {
	Tags []string `json:"tags"`
}

type proseAnswer struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

func noteText(label string, m *core.Mote, words int) string {
	return fmt.Sprintf("%s (%s) title: %s\n%s", label, m.Type, m.Title, truncateBody(strings.TrimSpace(m.Body), words))
}

// PairRequest asks how two notes are related.
func PairRequest(a, b *core.Mote) StructuredRequest {
	return StructuredRequest{
		System: taskSystem,
		Prompt: noteText("NOTE A", a, taskBodyWords) + "\n\n" + noteText("NOTE B", b, taskBodyWords) + `

First, subject_a: in at most 8 words, the specific problem or decision note A is about. subject_b: the same for note B. same_subject: true if both notes concern the same component, feature, failure or decision, even from different angles; false if they only use the same tool, language or service.
Then pick the relation: none, duplicate, contradicts, a_builds_on_b, b_builds_on_a or relates_to. If same_subject is false the relation is almost always none.
- duplicate: both state the same knowledge. - contradicts: cannot both be followed. - a_builds_on_b: A depends on what B establishes. - b_builds_on_a: the reverse. - relates_to: same subject, no dependency.

reason: at most 25 words. evidence: a phrase of 3 to 15 words copied exactly from note A or note B; empty for none.`,
		Schema: json.RawMessage(`{"type":"object","properties":{"subject_a":{"type":"string"},"subject_b":{"type":"string"},` +
			`"same_subject":{"type":"boolean"},"reason":{"type":"string"},"evidence":{"type":"string"},` +
			`"relation":{"type":"string","enum":["none","relates_to","a_builds_on_b","b_builds_on_a","contradicts","duplicate"]}},` +
			`"required":["subject_a","subject_b","same_subject","reason","evidence","relation"],"additionalProperties":false}`),
		MaxTokens: 300,
	}
}

// ActionRequest asks for the one thing to do that a lesson or decision implies.
func ActionRequest(m *core.Mote) StructuredRequest {
	return StructuredRequest{
		System: taskSystem,
		Prompt: noteText("NOTE", m, taskBodyWords) + `

Write the single action a developer should take because of this note: one imperative sentence of at most 120 characters. Use the note's own names and terms. Answer with an empty string if the note prescribes nothing.`,
		Schema:    json.RawMessage(`{"type":"object","properties":{"action":{"type":"string"}},"required":["action"],"additionalProperties":false}`),
		MaxTokens: 120,
	}
}

// TagRequest asks which tags from vocab name the note's subject. An empty
// answer is allowed: a model made to choose pads with whatever is popular.
func TagRequest(m *core.Mote, vocab []string) StructuredRequest {
	enum, _ := json.Marshal(vocab)
	return StructuredRequest{
		System: taskSystem,
		Prompt: noteText("NOTE", m, taskBodyWords) + "\n\nAllowed tags: " + strings.Join(vocab, ", ") + `

Pick the allowed tags that name the main subject of this note: the technology, component or problem it is about. Pick only what the note itself is about, not things it merely mentions or its kind of note. One tag is usually enough; at most 2. Answer with an empty list if none fits.`,
		Schema: json.RawMessage(`{"type":"object","properties":{"tags":{"type":"array","items":{"type":"string","enum":` + string(enum) +
			`},"maxItems":2}},"required":["tags"],"additionalProperties":false}`),
		MaxTokens: 100,
	}
}

const keepLayout = "Keep its Markdown layout: line breaks, headings, lists and code blocks. Copy every code block exactly. Keep every distinct fact, number, identifier, command and name exactly. Add nothing."

// DirectionRequest asks which of two dependent notes came first. Small models
// often name the right pair and the wrong direction, so the direction is asked
// on its own, once in each order.
func DirectionRequest(a, b *core.Mote) StructuredRequest {
	return StructuredRequest{
		System: taskSystem,
		Prompt: noteText("NOTE A", a, taskBodyWords) + "\n\n" + noteText("NOTE B", b, taskBodyWords) + `

Note A and note B are related. Think about time: usually a problem, plan, decision or tool exists first, and a fix, consequence, later step or use of it comes after.
what_happened: at most 25 words, the order of events. earlier: the note about what happened or must happen first.`,
		Schema:    json.RawMessage(`{"type":"object","properties":{"what_happened":{"type":"string"},"earlier":{"type":"string","enum":["A","B"]}},"required":["what_happened","earlier"],"additionalProperties":false}`),
		MaxTokens: 300,
	}
}

// confirmDirection checks a builds_on answer. It returns the direction both
// orders agree on, or relates_to when they disagree or an answer is unusable.
func confirmDirection(a, b *core.Mote, ask func(StructuredRequest) (string, bool)) string {
	earlier := func(x, y *core.Mote) *core.Mote {
		response, ok := ask(DirectionRequest(x, y))
		var ans struct {
			Earlier string `json:"earlier"`
		}
		if !ok || !decodeAnswer(response, &ans) {
			return nil
		}
		switch ans.Earlier {
		case "A":
			return x
		case "B":
			return y
		}
		return nil
	}
	first := earlier(a, b)
	if first == nil || earlier(b, a) != first {
		return RelRelates
	}
	if first == a {
		return RelBBuildsOnA
	}
	return RelABuildsOnB
}

// keepsLayout reports whether a rewrite kept the originals' code lines and did
// not collapse their lines into a paragraph.
func keepsLayout(rewrite string, originals ...*core.Mote) bool {
	count := func(text string) (n int) {
		for _, l := range strings.Split(text, "\n") {
			if strings.TrimSpace(l) != "" {
				n++
			}
		}
		return n
	}
	longest := 0
	for _, m := range originals {
		longest = max(longest, count(m.Body))
		fenced := false
		for _, l := range strings.Split(m.Body, "\n") {
			line := strings.TrimSpace(l)
			if strings.HasPrefix(line, "```") {
				fenced = !fenced
			}
			if (fenced || strings.HasPrefix(l, "    ")) && !strings.Contains(rewrite, line) {
				return false
			}
		}
	}
	return count(rewrite) >= longest/2
}

// savesEnough rejects rewrites too close to the original to be worth a review.
func savesEnough(rewrite, original string) bool {
	return len(rewrite)*10 <= len(original)*9
}

// CompressRequest asks for a shorter body that keeps every fact.
func CompressRequest(m *core.Mote) StructuredRequest {
	return StructuredRequest{
		System: taskSystem,
		Prompt: noteText("NOTE", m, maxCompressionBodyWords) + `

Shorten the body by cutting filler and repetition. ` + keepLayout,
		Schema:    json.RawMessage(`{"type":"object","properties":{"body":{"type":"string"}},"required":["body"],"additionalProperties":false}`),
		MaxTokens: 4000,
	}
}

// MergeRequest asks for one note that replaces several near-duplicates.
func MergeRequest(motes []*core.Mote) StructuredRequest {
	var b strings.Builder
	for i, m := range motes {
		b.WriteString(noteText(fmt.Sprintf("NOTE %d", i+1), m, 600))
		b.WriteString("\n\n")
	}
	b.WriteString("Write one note that replaces all of the above. " + keepLayout)
	return StructuredRequest{
		System:    taskSystem,
		Prompt:    b.String(),
		Schema:    json.RawMessage(`{"type":"object","properties":{"title":{"type":"string"},"body":{"type":"string"}},"required":["title","body"],"additionalProperties":false}`),
		MaxTokens: 4000,
	}
}

// decodeAnswer reads the first JSON object in a response into v.
func decodeAnswer(response string, v any) bool {
	s := extractJSON(response)
	return s != "" && json.Unmarshal([]byte(s), v) == nil
}

// normalizeText lower-cases and keeps only letters and digits, single spaced.
func normalizeText(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ")
}

// evidenceFound reports whether the quoted phrase really appears in a note.
func evidenceFound(evidence string, motes ...*core.Mote) bool {
	quote := normalizeText(evidence)
	if len(strings.Fields(quote)) < 2 {
		return false
	}
	for _, m := range motes {
		if strings.Contains(" "+normalizeText(m.Title+" "+m.Body)+" ", " "+quote+" ") {
			return true
		}
	}
	return false
}

// hardFacts lists the tokens a rewrite must not lose: anything with a digit and
// anything in backticks.
func hardFacts(text string) []string {
	var facts []string
	for i, part := range strings.Split(text, "`") {
		if i%2 == 1 {
			facts = append(facts, part)
			continue
		}
		for _, w := range strings.Fields(part) {
			if w = strings.Trim(w, ".,;:!?()[]{}\"'"); strings.ContainsFunc(w, unicode.IsDigit) {
				facts = append(facts, w)
			}
		}
	}
	return facts
}

func keepsFacts(rewrite string, originals ...*core.Mote) bool {
	for _, m := range originals {
		for _, f := range hardFacts(m.Body) {
			if !strings.Contains(rewrite, f) {
				return false
			}
		}
	}
	return true
}

// checkAction returns the cleaned action and whether it is usable.
func checkAction(a string) (string, bool) {
	a = strings.TrimSpace(a)
	return a, a != "" && utf8.RuneCountInString(a) <= maxActionRunes && !strings.Contains(a, "\n")
}

// checkTags adds up to maxNewTags allowed tags to the current ones. It never
// removes one: the model sees too little to judge what a tag is there for.
func checkTags(got, current, vocab []string) (tags []string, changed bool) {
	tags = slices.Clone(current)
	for _, t := range got {
		if len(tags)-len(current) < maxNewTags && slices.Contains(vocab, t) && !slices.Contains(tags, t) {
			tags = append(tags, t)
		}
	}
	return tags, len(tags) > len(current)
}

// needsTags reports whether no other note shares any of the note's tags. A note
// with one shared tag is already connected, and suggestions for it are noise.
func needsTags(m *core.Mote, stats map[string]int) bool {
	return !slices.ContainsFunc(m.Tags, func(t string) bool { return stats[t] > 1 })
}

// tagVocabulary is the most used tags that more than one note carries.
func tagVocabulary(stats map[string]int) []string {
	var tags []string
	for t, n := range stats {
		if n > 1 {
			tags = append(tags, t)
		}
	}
	sort.Slice(tags, func(i, j int) bool {
		if stats[tags[i]] != stats[tags[j]] {
			return stats[tags[i]] > stats[tags[j]]
		}
		return tags[i] < tags[j]
	})
	return tags[:min(len(tags), maxVocabTags)]
}

// taskPairs merges the scan's pair lists, taking from each in turn so that a
// cap never starves one kind.
func taskPairs(sr *ScanResult, linked func(a, b string) bool, limit int) []CandidatePair {
	var merge []MotePair
	for _, c := range sr.MergeCandidates {
		for i := range c.MoteIDs {
			for j := i + 1; j < len(c.MoteIDs); j++ {
				merge = append(merge, MotePair{A: c.MoteIDs[i], B: c.MoteIDs[j]})
			}
		}
	}
	lists := []struct {
		task  string
		pairs []MotePair
	}{
		{"merge_review", merge},
		{"contradiction_detection", sr.ContradictionCandidates},
		{"link_inference", sr.LinkCandidates},
		{"content_link_review", sr.ContentLinkCandidates},
	}
	var out []CandidatePair
	seen := map[[2]string]bool{}
	next := make([]int, len(lists))
	for progressed := true; progressed; {
		progressed = false
		for i, l := range lists {
			for next[i] < len(l.pairs) && len(out) < limit {
				p := l.pairs[next[i]]
				next[i]++
				key := unorderedKey(p.A, p.B)
				if p.A == p.B || seen[key] || linked(p.A, p.B) {
					continue
				}
				seen[key] = true
				out = append(out, CandidatePair{A: p.A, B: p.B, Task: l.task})
				progressed = true
				break
			}
		}
	}
	return out
}

// duplicateClusters groups IDs connected by duplicate verdicts.
func duplicateClusters(pairs [][2]string) [][]string {
	parent := map[string]string{}
	var find func(string) string
	find = func(x string) string {
		if p, ok := parent[x]; ok && p != x {
			parent[x] = find(p)
			return parent[x]
		}
		parent[x] = x
		return x
	}
	for _, p := range pairs {
		parent[find(p[0])] = find(p[1])
	}
	groups := map[string][]string{}
	for id := range parent {
		r := find(id)
		groups[r] = append(groups[r], id)
	}
	var out [][]string
	for _, g := range groups {
		sort.Strings(g)
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}
