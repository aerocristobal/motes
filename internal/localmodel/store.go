// SPDX-License-Identifier: MIT

// Package localmodel downloads GGUF models and a pinned llama.cpp runtime,
// and runs llama-server on loopback for the fully local dream cycle.
package localmodel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"motes/internal/core"
)

// EnvServer overrides the llama-server binary; no runtime is then downloaded.
const EnvServer = "MOTES_LLAMA_SERVER"

// Store holds models at <Dir>/<name>/<File> and the runtime under
// <Dir>/runtime/<tag>/.
type Store struct {
	Dir            string
	ModelBaseURL   string        // default https://huggingface.co
	RuntimeBaseURL string        // default llama.cpp GitHub release downloads
	StartTimeout   time.Duration // default 5m

	models   []Model       // test override of Catalog()
	runtime  *runtimeAsset // test override of the platform asset
	platform string        // test override of GOOS/GOARCH
}

// DefaultStore returns the store under the global motes root.
func DefaultStore() (*Store, error) {
	root, err := core.GlobalRoot()
	if err != nil {
		return nil, err
	}
	return &Store{Dir: filepath.Join(root, "models")}, nil
}

func (s *Store) lookup(name string) (Model, error) {
	models := s.models
	if models == nil {
		models = Catalog()
	}
	m, ok := find(models, name)
	if !ok {
		return Model{}, fmt.Errorf("unknown model %q (see `mote model ls`)", name)
	}
	return m, nil
}

func (s *Store) modelPath(m Model) string { return filepath.Join(s.Dir, m.Name, m.File) }

func (s *Store) asset() (runtimeAsset, error) {
	if s.runtime != nil {
		return *s.runtime, nil
	}
	platform := s.platform
	if platform == "" {
		platform = runtime.GOOS + "/" + runtime.GOARCH
	}
	a, ok := runtimes[platform]
	if !ok {
		return a, fmt.Errorf("no bundled llama.cpp runtime for %s: run your own OpenAI-compatible server and set options.base_url, or set %s", platform, EnvServer)
	}
	return a, nil
}

// serverPath is where llama-server is expected to be.
func (s *Store) serverPath() string {
	if p := os.Getenv(EnvServer); p != "" {
		return p
	}
	return filepath.Join(s.Dir, "runtime", runtimeTag, "llama-"+runtimeTag, "llama-server")
}

// ModelPresent reports whether the model file alone has been downloaded.
func (s *Store) ModelPresent(name string) bool {
	m, err := s.lookup(name)
	return err == nil && isFile(s.modelPath(m))
}

// Installed reports whether both the model file and the runtime are present.
func (s *Store) Installed(name string) bool {
	return s.ModelPresent(name) && isFile(s.serverPath())
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// Pull downloads whatever of the runtime and the named model is missing.
func (s *Store) Pull(ctx context.Context, name string, progress io.Writer) error {
	m, err := s.lookup(name)
	if err != nil {
		return err
	}
	if err := s.pullRuntime(ctx, progress); err != nil {
		return err
	}
	dest := s.modelPath(m)
	if isFile(dest) {
		return nil
	}
	base := s.ModelBaseURL
	if base == "" {
		base = "https://huggingface.co"
	}
	return download(ctx, base+"/"+m.Repo+"/resolve/"+m.Revision+"/"+m.File, dest, m.SHA256, progress)
}

func (s *Store) pullRuntime(ctx context.Context, progress io.Writer) error {
	if p := os.Getenv(EnvServer); p != "" {
		if !isFile(p) {
			return fmt.Errorf("%s: %s is not a file", EnvServer, p)
		}
		return nil
	}
	if isFile(s.serverPath()) {
		return nil
	}
	a, err := s.asset()
	if err != nil {
		return err
	}
	base := s.RuntimeBaseURL
	if base == "" {
		base = "https://github.com/ggml-org/llama.cpp/releases/download"
	}
	dir := filepath.Join(s.Dir, "runtime")
	archive := filepath.Join(dir, a.File)
	if err := download(ctx, base+"/"+runtimeTag+"/"+a.File, archive, a.SHA256, progress); err != nil {
		return err
	}
	defer os.Remove(archive)

	// Extract aside and rename, so a partial runtime is never picked up.
	tmp, err := os.MkdirTemp(dir, runtimeTag+".part-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := extract(archive, tmp); err != nil {
		return fmt.Errorf("extract %s: %w", a.File, err)
	}
	final := filepath.Join(dir, runtimeTag)
	if err := os.RemoveAll(final); err != nil {
		return err
	}
	if err := os.Rename(tmp, final); err != nil {
		return err
	}
	if !isFile(s.serverPath()) {
		return fmt.Errorf("llama-server not found in %s", a.File)
	}
	return nil
}

// Remove deletes a downloaded model. The shared runtime is kept.
func (s *Store) Remove(name string) error {
	m, err := s.lookup(name)
	if err != nil {
		return err
	}
	dir := filepath.Join(s.Dir, m.Name)
	if _, err := os.Stat(dir); err != nil {
		return fmt.Errorf("model %q is not downloaded", name)
	}
	return os.RemoveAll(dir)
}

// download fetches url into dest+".part", verifies it, and renames it to dest.
func download(ctx context.Context, url, dest, sum string, progress io.Writer) error {
	if progress == nil {
		progress = io.Discard
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", url, resp.Status)
	}

	part := dest + ".part"
	f, err := os.Create(part)
	if err != nil {
		return err
	}
	defer f.Close()
	fmt.Fprintf(progress, "downloading %s\n", filepath.Base(dest))
	meter := &meter{w: progress, total: resp.ContentLength}
	if _, err := io.Copy(f, io.TeeReader(resp.Body, meter)); err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}

	// Hash what is on disk, not what was streamed.
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		os.Remove(part)
		return fmt.Errorf("checksum mismatch for %s: got %s, want %s", filepath.Base(dest), got, sum)
	}
	return os.Rename(part, dest)
}

// meter prints a progress line every 10%.
type meter struct {
	w           io.Writer
	total, done int64
	next        int64
}

func (m *meter) Write(p []byte) (int, error) {
	m.done += int64(len(p))
	if m.total > 0 {
		if pct := m.done * 100 / m.total; pct >= m.next {
			fmt.Fprintf(m.w, "  %3d%% (%d MB)\n", pct, m.done/1e6)
			m.next = pct - pct%10 + 10
		}
	}
	return len(p), nil
}
