// SPDX-License-Identifier: MIT

package localmodel

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func tarball(t *testing.T, entries ...tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		h.Mode = 0o755
		if h.Typeflag == tar.TypeReg {
			h.Size = 1
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte("x"))
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// testStore serves model and runtime bytes from httptest.
func testStore(t *testing.T, model, runtimeTar []byte) *Store {
	t.Helper()
	t.Setenv(EnvServer, "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/org/repo/resolve/rev/m.gguf":
			w.Write(model)
		case "/" + runtimeTag + "/rt.tar.gz":
			w.Write(runtimeTar)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return &Store{
		Dir: t.TempDir(), ModelBaseURL: srv.URL, RuntimeBaseURL: srv.URL,
		models:  []Model{{Name: "tiny", Repo: "org/repo", Revision: "rev", File: "m.gguf", SHA256: sum([]byte("weights"))}},
		runtime: &runtimeAsset{File: "rt.tar.gz", SHA256: sum(runtimeTar)},
	}
}

func goodRuntime(t *testing.T) []byte {
	top := "llama-" + runtimeTag + "/"
	return tarball(t,
		tar.Header{Name: top, Typeflag: tar.TypeDir},
		tar.Header{Name: top + "libx.1", Typeflag: tar.TypeReg},
		tar.Header{Name: top + "libx", Typeflag: tar.TypeSymlink, Linkname: "libx.1"},
		tar.Header{Name: top + "llama-server", Typeflag: tar.TypeReg})
}

func TestModelPullAndRemove(t *testing.T) {
	s := testStore(t, []byte("weights"), goodRuntime(t))
	if s.Installed("tiny") {
		t.Fatal("installed before pull")
	}
	if err := s.Pull(context.Background(), "tiny", nil); err != nil {
		t.Fatal(err)
	}
	if !s.Installed("tiny") {
		t.Fatal("not installed after pull")
	}
	if err := s.Remove("tiny"); err != nil {
		t.Fatal(err)
	}
	if s.Installed("tiny") || s.Remove("tiny") == nil || s.Remove("../x") == nil {
		t.Fatal("remove did not behave")
	}
}

func TestModelChecksumMismatch(t *testing.T) {
	s := testStore(t, []byte("tampered"), goodRuntime(t))
	err := s.Pull(context.Background(), "tiny", nil)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("err = %v", err)
	}
	files, _ := os.ReadDir(filepath.Join(s.Dir, "tiny"))
	if len(files) != 0 {
		t.Fatalf("left behind: %v", files)
	}
}

func TestModelRuntimeChecksumMismatchNotExtracted(t *testing.T) {
	s := testStore(t, []byte("weights"), goodRuntime(t))
	s.runtime.SHA256 = sum([]byte("other"))
	if err := s.Pull(context.Background(), "tiny", nil); err == nil {
		t.Fatal("want error")
	}
	files, _ := os.ReadDir(filepath.Join(s.Dir, "runtime"))
	if len(files) != 0 {
		t.Fatalf("left behind: %v", files)
	}
}

func TestModelUnsafeArchiveRejected(t *testing.T) {
	for name, h := range map[string]tar.Header{
		"traversal":     {Name: "../evil", Typeflag: tar.TypeReg},
		"absolute":      {Name: "/tmp/evil", Typeflag: tar.TypeReg},
		"symlink up":    {Name: "a", Typeflag: tar.TypeSymlink, Linkname: ".."},
		"symlink abs":   {Name: "a", Typeflag: tar.TypeSymlink, Linkname: "/etc"},
		"symlink chain": {Name: "a", Typeflag: tar.TypeSymlink, Linkname: "b/.."},
		"hardlink":      {Name: "a", Typeflag: tar.TypeLink, Linkname: "b"},
	} {
		s := testStore(t, []byte("weights"), tarball(t, h))
		if err := s.Pull(context.Background(), "tiny", nil); err == nil {
			t.Errorf("%s: want error", name)
		}
		if s.Installed("tiny") {
			t.Errorf("%s: installed", name)
		}
		if _, err := os.Lstat(filepath.Join(s.Dir, "runtime", "evil")); err == nil {
			t.Errorf("%s: escaped", name)
		}
	}
}

func TestModelUnsupportedPlatform(t *testing.T) {
	s := testStore(t, []byte("weights"), nil)
	s.runtime, s.platform = nil, "plan9/386"
	err := s.Pull(context.Background(), "tiny", nil)
	if err == nil || !strings.Contains(err.Error(), "options.base_url") {
		t.Fatalf("err = %v", err)
	}
}

func TestModelCatalog(t *testing.T) {
	if _, ok := Lookup(DefaultModel); !ok {
		t.Fatal("default model missing")
	}
	for _, m := range Catalog() {
		if len(m.SHA256) != 64 || len(m.Revision) != 40 || m.SizeBytes <= 0 || m.License == "" {
			t.Errorf("unpinned entry: %+v", m)
		}
	}
}
