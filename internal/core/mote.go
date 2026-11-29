// SPDX-License-Identifier: MIT
package core

import (
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
	"motes/internal/security"
)

// ExternalRef represents a reference to an external system (e.g., GitHub issue, Jira ticket).
type ExternalRef struct {
	Provider string `yaml:"provider" json:"provider"`
	ID       string `yaml:"id" json:"id"`
	URL      string `yaml:"url,omitempty" json:"url,omitempty"`
}

var wikiLinkRe = regexp.MustCompile(`\[\[([a-zA-Z0-9._-]+)\]\]`)

// ExtractBodyLinks finds all [[id]] wiki-links in body text, excluding self-references and duplicates.
func ExtractBodyLinks(body, selfID string) []string {
	matches := wikiLinkRe.FindAllStringSubmatch(body, -1)
	seen := map[string]bool{}
	var result []string
	for _, m := range matches {
		id := m[1]
		if id == selfID || seen[id] {
			continue
		}
		seen[id] = true
		result = append(result, id)
	}
	return result
}

// ExtractBodyLinksClassified classifies wiki-links as resolved (target is a known mote ID)
// or concept (target is an unresolved term like "authentication").
func ExtractBodyLinksClassified(body, selfID string, moteIDs map[string]bool) (resolved, concepts []string) {
	matches := wikiLinkRe.FindAllStringSubmatch(body, -1)
	seen := map[string]bool{}
	for _, m := range matches {
		target := m[1]
		if target == selfID || seen[target] {
			continue
		}
		seen[target] = true
		if moteIDs[target] {
			resolved = append(resolved, target)
		} else {
			concepts = append(concepts, target)
		}
	}
	return
}

// CountConcepts returns the number of concept terms associated with a mote (tags + unresolved wiki-links).
func CountConcepts(m *Mote) int {
	return len(m.Tags) + len(ExtractBodyLinks(m.Body, m.ID))
}

// Mote is the atomic unit of knowledge in the nebula.
type Mote struct {
	// Identity
	ID     string   `yaml:"id"`
	Type   string   `yaml:"type"`   // task|decision|lesson|context|question|constellation|anchor|explore
	Status string   `yaml:"status"` // active|in_progress|deprecated|archived|completed
	Title  string   `yaml:"title"`
	Tags   []string `yaml:"tags"`
	Weight float64  `yaml:"weight"`           // 0.0-1.0
	Origin string   `yaml:"origin"`           // normal|failure|revert|hotfix|discovery
	Action string   `yaml:"action,omitempty"` // Dream-extracted prescriptive summary

	// Retrieval metadata (auto-managed)
	CreatedAt    time.Time  `yaml:"created_at"`
	LastAccessed *time.Time `yaml:"last_accessed"`
	AccessCount  int        `yaml:"access_count"`

	// Planning links
	DependsOn []string `yaml:"depends_on"`
	Blocks    []string `yaml:"blocks"`

	// Memory links
	RelatesTo   []string `yaml:"relates_to"`
	BuildsOn    []string `yaml:"builds_on"`
	Contradicts []string `yaml:"contradicts"`
	Supersedes  []string `yaml:"supersedes"`
	CausedBy    []string `yaml:"caused_by"`
	InformedBy  []string `yaml:"informed_by"`

	// Provenance links (non-blocking) — A discovered_from B means A was found
	// while working on B. Reverse edge `discovered_ref` lives in the index only.
	DiscoveredFrom []string `yaml:"discovered_from,omitempty"`

	// External references
	ExternalRefs []ExternalRef `yaml:"external_refs,omitempty"`

	// Issue integration
	SourceIssue    string     `yaml:"source_issue,omitempty"`
	CrystallizedAt *time.Time `yaml:"crystallized_at,omitempty"`

	// Global promotion
	PromotedTo string `yaml:"promoted_to,omitempty"`

	// Deprecation tracking
	DeprecatedBy    string     `yaml:"deprecated_by,omitempty"`
	StatusChangedAt *time.Time `yaml:"status_changed_at,omitempty"`

	// Temporal scheduling (STORY-TIME-001).
	// DueAt surfaces a mote in `mote ls --overdue` once the timestamp passes
	// but does NOT hide it from the ready queue. DeferUntil hides a mote from
	// `mote ls --ready` until the timestamp elapses but does NOT mark it as
	// overdue. The two fields are independent.
	DueAt      *time.Time `yaml:"due_at,omitempty"`
	DeferUntil *time.Time `yaml:"defer_until,omitempty"`

	// Hierarchy
	Parent string `yaml:"parent,omitempty"`

	// Acceptance criteria
	Acceptance    []string `yaml:"acceptance,omitempty"`
	AcceptanceMet []bool   `yaml:"acceptance_met,omitempty"`

	// Effort sizing
	Size string `yaml:"size,omitempty"` // xs|s|m|l|xl

	// Strata integration (anchor motes only)
	StrataCorpus      string     `yaml:"strata_corpus,omitempty"`
	StrataQueryHint   string     `yaml:"strata_query_hint,omitempty"`
	StrataQueryCount  int        `yaml:"strata_query_count,omitempty"`
	StrataLastQueried *time.Time `yaml:"strata_last_queried,omitempty"`

	// Code artifact references (anchor motes linking to source files)
	CodeFilePaths []string `yaml:"code_file_paths,omitempty"`

	// Agent tracking
	CreatedBy  string `yaml:"created_by,omitempty"`
	ModifiedBy string `yaml:"modified_by,omitempty"`
	ClaimedBy  string `yaml:"claimed_by,omitempty"` // Agent that holds an atomic claim (set by `mote update --claim`)

	// Execution metadata — orchestration hints read by a parent agent BEFORE
	// dispatching a subagent. A running subagent cannot change its model or
	// reasoning effort, so the orchestrator's first read decides everything.
	// All fields optional; an unannotated mote behaves identically to today.
	ExecutionAgentType       string `yaml:"execution_agent_type,omitempty"`
	ExecutionSuggestedModel  string `yaml:"execution_suggested_model,omitempty"`
	ExecutionReasoningEffort string `yaml:"execution_reasoning_effort,omitempty"` // low|medium|high
	ExecutionMode            string `yaml:"execution_mode,omitempty"`             // local|delegated|parallel
	ExecutionParallelGroup   string `yaml:"execution_parallel_group,omitempty"`

	// Global knowledge routing
	OriginProject string `yaml:"origin_project,omitempty"`
	ForwardedTo   string `yaml:"forwarded_to,omitempty"`

	// Soft-delete tracking
	DeletedAt *time.Time `yaml:"deleted_at,omitempty"`

	// Non-YAML (populated after parse)
	Body     string `yaml:"-"` // markdown content below frontmatter
	FilePath string `yaml:"-"` // absolute path to .md file

	// RawFrontmatter is the schema-agnostic view of the YAML frontmatter,
	// populated by ParseMote alongside the typed fields above. It is the only
	// way to distinguish `key: ""` (explicit empty string) from an absent key
	// once typed fields with `omitempty` have been unmarshaled. Used by the
	// `--metadata-field` / `--has-metadata-key` query surface (STORY-MQRY-001).
	// Not serialized.
	RawFrontmatter map[string]any `yaml:"-" json:"-"`

	// extra holds frontmatter keys that are not typed fields of Mote, as
	// alternating key/value nodes in their original order. SerializeMote
	// appends them after the known fields so custom keys survive a re-save.
	extra []*yaml.Node
}

// knownFrontmatterKeys is the set of YAML keys backed by typed Mote fields.
var knownFrontmatterKeys = func() map[string]bool {
	keys := map[string]bool{}
	t := reflect.TypeOf(Mote{})
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("yaml")
		if tag == "-" || !t.Field(i).IsExported() {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if name == "" {
			name = strings.ToLower(t.Field(i).Name)
		}
		keys[name] = true
	}
	return keys
}()

type frontmatterParts struct {
	frontmatter string
	body        string
}

// splitFrontmatter splits a mote file into YAML frontmatter and markdown body.
// Returns nil if the file doesn't have valid --- delimiters.
func splitFrontmatter(content string) *frontmatterParts {
	// Must start with ---
	if !strings.HasPrefix(content, "---") {
		return nil
	}

	// Find the closing ---
	if len(content) < 4 {
		return nil
	}
	rest, err := security.SafeSubstring(content, 3, len(content))
	if err != nil {
		return nil
	}
	// Skip the newline after opening ---
	if len(rest) > 0 && rest[0] == '\n' {
		if newRest, err := security.SafeSubstring(rest, 1, len(rest)); err == nil {
			rest = newRest
		}
	} else if len(rest) > 1 && rest[0] == '\r' && rest[1] == '\n' {
		if newRest, err := security.SafeSubstring(rest, 2, len(rest)); err == nil {
			rest = newRest
		}
	}

	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return nil
	}

	fm, err := security.SafeSubstring(rest, 0, idx)
	if err != nil {
		return nil
	}
	if idx+4 > len(rest) {
		return nil
	}
	after, err := security.SafeSubstring(rest, idx+4, len(rest))
	if err != nil {
		return nil
	}

	// Strip leading newline from body
	if len(after) > 0 && after[0] == '\n' {
		if newAfter, err := security.SafeSubstring(after, 1, len(after)); err == nil {
			after = newAfter
		}
	} else if len(after) > 1 && after[0] == '\r' && after[1] == '\n' {
		if newAfter, err := security.SafeSubstring(after, 2, len(after)); err == nil {
			after = newAfter
		}
	}

	return &frontmatterParts{
		frontmatter: fm,
		body:        after,
	}
}

// ParseMote reads and parses a mote file from disk.
func ParseMote(path string) (*Mote, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	parts := splitFrontmatter(string(data))
	if parts == nil {
		return nil, fmt.Errorf("no frontmatter in %s", path)
	}
	// Parse the frontmatter once into a node tree, then decode it into the
	// typed struct and the schema-agnostic map (which distinguishes `key: ""`
	// from a missing key; typed omitempty fields collapse both to zero).
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(parts.frontmatter), &doc); err != nil {
		return nil, fmt.Errorf("bad frontmatter in %s: %w", path, err)
	}
	var m Mote
	if doc.Kind != 0 {
		if err := doc.Decode(&m); err != nil {
			return nil, fmt.Errorf("bad frontmatter in %s: %w", path, err)
		}
		if err := doc.Decode(&m.RawFrontmatter); err != nil {
			return nil, fmt.Errorf("bad frontmatter in %s: %w", path, err)
		}
		if root := doc.Content[0]; root.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(root.Content); i += 2 {
				if !knownFrontmatterKeys[root.Content[i].Value] {
					m.extra = append(m.extra, selfContainedNode(root.Content[i], 0), selfContainedNode(root.Content[i+1], 0))
				}
			}
		}
	}
	m.Body = parts.body
	m.FilePath = path
	return &m, nil
}

// SerializeMote renders a Mote back to the markdown-with-frontmatter format.
func SerializeMote(m *Mote) ([]byte, error) {
	yamlBytes, err := yaml.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("marshal frontmatter: %w", err)
	}

	var buf strings.Builder
	buf.WriteString("---\n")
	buf.Write(yamlBytes)
	if len(m.extra) > 0 {
		extraBytes, err := yaml.Marshal(&yaml.Node{Kind: yaml.MappingNode, Content: m.extra})
		if err != nil {
			return nil, fmt.Errorf("marshal custom frontmatter keys: %w", err)
		}
		buf.Write(extraBytes)
	}
	buf.WriteString("---\n")
	if m.Body != "" {
		buf.WriteString(m.Body)
	}
	return []byte(buf.String()), nil
}

// maxAliasDepth bounds alias resolution so a self-referential anchor cannot
// recurse forever.
const maxAliasDepth = 64

// selfContainedNode returns a deep copy of n that does not depend on anchors
// elsewhere in the document: alias nodes are replaced by copies of their
// targets, merge keys (<<) are expanded in place, and anchors are dropped.
// Extra frontmatter keys are re-emitted apart from the typed fields, so an
// alias to (or an anchor inside) another key would otherwise fail to re-parse.
func selfContainedNode(n *yaml.Node, depth int) *yaml.Node {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.AliasNode {
		if n.Alias == nil || depth >= maxAliasDepth {
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null"}
		}
		return selfContainedNode(n.Alias, depth+1)
	}
	c := *n
	c.Anchor = ""
	c.Alias = nil
	c.Content = nil
	if n.Kind != yaml.MappingNode {
		for _, ch := range n.Content {
			c.Content = append(c.Content, selfContainedNode(ch, depth))
		}
		return &c
	}

	// Mapping: copy explicit pairs first, then fill in merged keys that the
	// mapping does not define itself (earlier merge sources win).
	have := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if !isMergeKey(n.Content[i]) {
			have[n.Content[i].Value] = true
		}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if !isMergeKey(k) {
			c.Content = append(c.Content, selfContainedNode(k, depth), selfContainedNode(v, depth))
			continue
		}
		var sources []*yaml.Node
		resolved := selfContainedNode(v, depth)
		if resolved.Kind == yaml.SequenceNode {
			sources = resolved.Content
		} else {
			sources = []*yaml.Node{resolved}
		}
		for _, src := range sources {
			if src.Kind != yaml.MappingNode {
				continue
			}
			for j := 0; j+1 < len(src.Content); j += 2 {
				if mk := src.Content[j].Value; !have[mk] {
					have[mk] = true
					c.Content = append(c.Content, src.Content[j], src.Content[j+1])
				}
			}
		}
	}
	return &c
}

func isMergeKey(k *yaml.Node) bool {
	return k.Kind == yaml.ScalarNode && k.Tag == "!!merge"
}
