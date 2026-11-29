// SPDX-License-Identifier: MIT
package core

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// LoadProjectSignals returns the priming signals declared in <root>/config.yaml
// only, without the global layer or defaults. A missing file yields no signals.
func LoadProjectSignals(root string) ([]SignalConfig, error) {
	data, err := os.ReadFile(filepath.Join(root, "config.yaml"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var c struct {
		Priming PrimingConfig `yaml:"priming"`
	}
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse project config: %w", err)
	}
	return c.Priming.Signals, nil
}

// AppendProjectSignal appends s to priming.signals in <root>/config.yaml,
// editing the file as a yaml.Node so comments and key order survive. Unlike
// SaveConfig it never writes the merged (global + default) config. The file,
// the priming mapping and the signals sequence are created when missing.
func AppendProjectSignal(root string, s SignalConfig) error {
	path := filepath.Join(root, "config.yaml")
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("parse project config: %w", err)
	}
	// Empty or comment-only files decode to a zero node; keep the raw text
	// (comments) and append a fresh document after it.
	prefix := []byte(nil)
	if doc.Kind == 0 {
		prefix = raw
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	top := doc.Content[0]
	if top.Kind != yaml.MappingNode {
		return fmt.Errorf("project config: top level is not a mapping")
	}

	priming := mappingValueOrAdd(top, "priming")
	if priming.Kind == yaml.ScalarNode && priming.Tag == "!!null" {
		*priming = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	if priming.Kind != yaml.MappingNode {
		return fmt.Errorf("project config: priming is not a mapping")
	}
	if len(priming.Content) == 0 {
		priming.Style = 0
	}

	signals := mappingValueOrAdd(priming, "signals")
	if signals.Kind == yaml.ScalarNode && signals.Tag == "!!null" {
		*signals = yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		// A project signals list replaces the inherited one on load, so seed
		// the new list with the effective inherited signals (defaults plus
		// the global config) to keep them in effect.
		inherited, err := loadInheritedConfig()
		if err != nil {
			return err
		}
		for _, d := range inherited.Priming.Signals {
			var dn yaml.Node
			if err := dn.Encode(d); err != nil {
				return fmt.Errorf("encode default signal: %w", err)
			}
			signals.Content = append(signals.Content, &dn)
		}
	}
	if signals.Kind != yaml.SequenceNode {
		return fmt.Errorf("project config: priming.signals is not a sequence")
	}
	if len(signals.Content) == 0 {
		signals.Style = 0
	}

	var sn yaml.Node
	if err := sn.Encode(s); err != nil {
		return fmt.Errorf("encode signal: %w", err)
	}
	signals.Content = append(signals.Content, &sn)

	var buf bytes.Buffer
	buf.Write(prefix)
	if len(prefix) > 0 && prefix[len(prefix)-1] != '\n' {
		buf.WriteByte('\n')
	}
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return fmt.Errorf("marshal project config: %w", err)
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("marshal project config: %w", err)
	}
	return AtomicWrite(path, buf.Bytes(), 0644)
}

// mappingValueOrAdd returns the value node for key in mapping m, appending an
// empty null-valued entry when absent.
func mappingValueOrAdd(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	k := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}
	v := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null"}
	m.Content = append(m.Content, k, v)
	return v
}
