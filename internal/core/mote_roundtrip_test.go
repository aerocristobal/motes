package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func BenchmarkParseMote(b *testing.B) {
	files, _ := filepath.Glob("testdata/golden/*.md")
	if len(files) == 0 {
		b.Skip("no fixtures")
	}
	data, _ := os.ReadFile("testdata/golden/synth-01-task.md")
	path := filepath.Join(b.TempDir(), "bench.md")
	if err := os.WriteFile(path, data, 0644); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ParseMote(path); err != nil {
			b.Fatal(err)
		}
	}
}

// STORY-YAML-001 scenario 1: custom key survives an update.
func TestSerializeMote_PreservesUnknownKeys(t *testing.T) {
	path := writeFrontmatterFile(t, "id: motes-X1\ntype: task\nstatus: active\ntitle: t\njira: ENG-42\n")
	m, err := ParseMote(path)
	if err != nil {
		t.Fatal(err)
	}
	m.Status = "completed"
	out, err := SerializeMote(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0644); err != nil {
		t.Fatal(err)
	}
	m2, err := ParseMote(path)
	if err != nil {
		t.Fatal(err)
	}
	if m2.Status != "completed" {
		t.Errorf("status = %q", m2.Status)
	}
	if v := m2.RawFrontmatter["jira"]; v != "ENG-42" {
		t.Errorf("jira = %v; want ENG-42", v)
	}
}

// STORY-YAML-001 scenario 6: unknown keys keep original order, after known fields.
func TestSerializeMote_PreservesUnknownKeyOrder(t *testing.T) {
	path := writeFrontmatterFile(t, "id: motes-X2\ntype: task\nstatus: active\ntitle: t\nzeta: 1\nalpha: {a: [1, 2]}\n")
	m, err := ParseMote(path)
	if err != nil {
		t.Fatal(err)
	}
	out, err := SerializeMote(m)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	z, a := strings.Index(s, "zeta:"), strings.Index(s, "alpha:")
	if z < 0 || a < 0 || z > a {
		t.Fatalf("want zeta before alpha, got:\n%s", s)
	}
	if strings.Index(s, "title:") > z {
		t.Errorf("known fields must precede unknown keys:\n%s", s)
	}
	// Second round trip is stable.
	if err := os.WriteFile(path, out, 0644); err != nil {
		t.Fatal(err)
	}
	m2, _ := ParseMote(path)
	out2, _ := SerializeMote(m2)
	if string(out) != string(out2) {
		t.Errorf("not idempotent:\n%s\nvs\n%s", out, out2)
	}
}

// STORY-YAML-001 scenario 2.
func TestParseMote_RawFrontmatterExplicitEmptyCustomKey(t *testing.T) {
	empty, err := ParseMote(writeFrontmatterFile(t, "id: a\ntype: task\nstatus: active\ntitle: t\nowner: \"\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	absent, err := ParseMote(writeFrontmatterFile(t, "id: b\ntype: task\nstatus: active\ntitle: t\n"))
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := empty.RawFrontmatter["owner"]; !ok || v != "" {
		t.Errorf("explicit empty owner: %v ok=%v", v, ok)
	}
	if _, ok := absent.RawFrontmatter["owner"]; ok {
		t.Error("absent owner reported present")
	}
}

// STORY-YAML-001 scenario 3.
func TestParseMote_RawFrontmatterExplicitEmptyTypedKey(t *testing.T) {
	empty, err := ParseMote(writeFrontmatterFile(t, "id: a\ntype: task\nstatus: active\ntitle: t\naction: \"\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	absent, err := ParseMote(writeFrontmatterFile(t, "id: b\ntype: task\nstatus: active\ntitle: t\n"))
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := empty.RawFrontmatter["action"]; !ok || v != "" {
		t.Errorf("explicit empty action: %v ok=%v", v, ok)
	}
	if _, ok := absent.RawFrontmatter["action"]; ok {
		t.Error("absent action reported present")
	}
	if len(empty.extra) != 0 {
		t.Error("typed key must not be treated as unknown")
	}
}

// STORY-YAML-001 scenario 4.
func TestParseMote_InvalidYAMLErrorNamesFile(t *testing.T) {
	path := writeFrontmatterFile(t, "id: [unclosed\ntitle: : :\n")
	_, err := ParseMote(path)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %q does not name %s", err, path)
	}
}

// Critical constraint: motes without unknown keys re-serialize byte-identical
// to the pre-change SerializeMote output (golden files generated from the
// original two-pass implementation).
func TestSerializeMote_GoldenUnchangedForKnownKeys(t *testing.T) {
	files, _ := filepath.Glob("testdata/golden/*.md")
	if len(files) < 20 {
		t.Fatalf("expected 20+ fixtures, got %d", len(files))
	}
	for _, f := range files {
		m, err := ParseMote(f)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		got, err := SerializeMote(m)
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(strings.TrimSuffix(f, ".md") + ".golden")
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) {
			t.Errorf("%s: serialization differs from golden", f)
		}
	}
}
