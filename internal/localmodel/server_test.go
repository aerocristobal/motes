// SPDX-License-Identifier: MIT

//go:build !windows

package localmodel

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain doubles as the fake llama-server: the fake script re-executes the
// test binary with MOTES_FAKE_SERVER set.
func TestMain(m *testing.M) {
	if os.Getenv("MOTES_FAKE_SERVER") != "" {
		fakeServer()
		return
	}
	os.Exit(m.Run())
}

func fakeServer() {
	args := os.Getenv("MOTES_FAKE_ARGS")
	var port string
	fields := strings.Fields(args)
	for i, a := range fields {
		if a == "--port" {
			port = fields[i+1]
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		os.Exit(1)
	}
	http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/echo" {
			fmt.Fprintf(w, "%s|%s", os.Getenv("LLAMA_API_KEY"), args)
		}
	}))
}

func fakeStore(t *testing.T, script string) *Store {
	t.Helper()
	s := testStore(t, []byte("weights"), nil)
	bin := filepath.Join(t.TempDir(), "llama-server")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvServer, bin)
	if err := s.Pull(context.Background(), "tiny", nil); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestModelServerStartStop(t *testing.T) {
	s := fakeStore(t, fmt.Sprintf("MOTES_FAKE_SERVER=1 MOTES_FAKE_ARGS=\"$*\" exec '%s'", os.Args[0]))
	layers := 0
	srv, err := s.Start(context.Background(), "tiny", ServeOptions{Threads: 2, GPULayers: &layers})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	if !strings.HasPrefix(srv.BaseURL, "http://127.0.0.1:") || !strings.HasSuffix(srv.BaseURL, "/v1") {
		t.Fatalf("BaseURL = %s", srv.BaseURL)
	}
	resp, err := http.Get(srv.BaseURL + "/echo")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	key, args, _ := strings.Cut(string(body), "|")
	if key != srv.APIKey || key == "" || strings.Contains(args, key) {
		t.Errorf("key not passed by env only: %q %q", key, args)
	}
	for _, want := range []string{"--reasoning off", "-c 8192", "-np 1", "--host 127.0.0.1", "-t 2", "-ngl 0"} {
		if !strings.Contains(args, want) {
			t.Errorf("args %q missing %q", args, want)
		}
	}
	if srv.PeakRSSBytes() != 0 {
		t.Error("peak RSS known before Stop")
	}
	if err := srv.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := srv.Stop(); err != nil {
		t.Fatal(err)
	}
	if srv.PeakRSSBytes() < 1<<20 {
		t.Errorf("PeakRSSBytes = %d", srv.PeakRSSBytes())
	}
	if _, err := http.Get(srv.BaseURL + "/echo"); err == nil {
		t.Error("server still up")
	}
}

func TestModelServerStartFailureReportsStderr(t *testing.T) {
	s := fakeStore(t, "echo boom-from-llama >&2; exit 3")
	_, err := s.Start(context.Background(), "tiny", ServeOptions{})
	if err == nil || !strings.Contains(err.Error(), "boom-from-llama") {
		t.Fatalf("err = %v", err)
	}
}

func TestModelServerStartTimeout(t *testing.T) {
	s := fakeStore(t, "sleep 60")
	s.StartTimeout = 300 * time.Millisecond
	start := time.Now()
	_, err := s.Start(context.Background(), "tiny", ServeOptions{})
	if err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("err = %v after %s", err, time.Since(start))
	}
}
