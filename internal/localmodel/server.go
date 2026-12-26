// SPDX-License-Identifier: MIT

package localmodel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ServeOptions tunes llama-server. Zero values use defaults.
type ServeOptions struct {
	CtxSize   int // default 8192
	Threads   int
	GPULayers *int
}

// Server is a running llama-server bound to loopback.
type Server struct {
	BaseURL string // http://127.0.0.1:PORT/v1
	APIKey  string

	cmd     *exec.Cmd
	stderr  tail
	done    chan struct{} // closed once the child has been reaped
	signals chan os.Signal
	quit    chan struct{}
	stop    sync.Once
}

// Start launches llama-server for a downloaded model and waits until it is
// healthy. ctx bounds startup only; call Stop to end the server.
func (s *Store) Start(ctx context.Context, name string, opts ServeOptions) (*Server, error) {
	m, err := s.lookup(name)
	if err != nil {
		return nil, err
	}
	if !s.Installed(name) {
		return nil, fmt.Errorf("model %q is not installed (run `mote model pull %s`)", name, name)
	}
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	key := make([]byte, 24)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if opts.CtxSize <= 0 {
		opts.CtxSize = 8192
	}
	args := []string{"-m", s.modelPath(m), "--host", "127.0.0.1", "--port", strconv.Itoa(port),
		"--reasoning", "off", "-c", strconv.Itoa(opts.CtxSize), "-np", "1",
		// The prompt cache otherwise grows to 8 GB over a run.
		"--cache-ram", "0"}
	if opts.Threads > 0 {
		args = append(args, "-t", strconv.Itoa(opts.Threads))
	}
	if opts.GPULayers != nil {
		args = append(args, "-ngl", strconv.Itoa(*opts.GPULayers))
	}

	url := "http://127.0.0.1:" + strconv.Itoa(port)
	srv := &Server{
		BaseURL: url + "/v1",
		APIKey:  hex.EncodeToString(key),
		cmd:     exec.Command(s.serverPath(), args...),
		done:    make(chan struct{}),
		signals: make(chan os.Signal, 1),
		quit:    make(chan struct{}),
	}
	// The key goes through the environment so it never shows up in `ps`.
	srv.cmd.Env = append(os.Environ(), "LLAMA_API_KEY="+srv.APIKey)
	srv.cmd.Stderr = &srv.stderr
	srv.cmd.WaitDelay = 2 * time.Second
	setProcessGroup(srv.cmd)

	signal.Notify(srv.signals, os.Interrupt, syscall.SIGTERM)
	if err := srv.cmd.Start(); err != nil {
		signal.Stop(srv.signals)
		return nil, fmt.Errorf("start llama-server: %w", err)
	}
	go func() {
		_ = srv.cmd.Wait()
		close(srv.done)
	}()
	go srv.forwardSignals()

	timeout := s.StartTimeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := srv.waitHealthy(ctx, url+"/health"); err != nil {
		_ = srv.Stop()
		return nil, fmt.Errorf("llama-server %w\n%s", err, srv.stderr.String())
	}
	return srv, nil
}

func (srv *Server) waitHealthy(ctx context.Context, url string) error {
	client := &http.Client{Timeout: 2 * time.Second}
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-srv.done:
			return fmt.Errorf("exited during startup: %s", srv.cmd.ProcessState)
		case <-ctx.Done():
			return fmt.Errorf("not healthy: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// forwardSignals stops the child (which has its own process group, so the
// terminal does not signal it) and then lets the signal take effect here.
func (srv *Server) forwardSignals() {
	select {
	case sig := <-srv.signals:
		_ = srv.Stop()
		raise(sig)
	case <-srv.quit:
	}
}

// Stop ends the server's process group. It is safe to call more than once.
func (srv *Server) Stop() error {
	srv.stop.Do(func() {
		signal.Stop(srv.signals)
		close(srv.quit)
		terminate(srv.cmd)
		select {
		case <-srv.done:
		case <-time.After(5 * time.Second):
		}
		kill(srv.cmd)
		<-srv.done
	})
	return nil
}

// PeakRSSBytes is the child's peak resident memory, known after Stop; else 0.
func (srv *Server) PeakRSSBytes() int64 {
	select {
	case <-srv.done:
		return peakRSS(srv.cmd.ProcessState)
	default:
		return 0
	}
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// tail keeps the last few KB written to it.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if n := len(t.buf) - 4096; n > 0 {
		t.buf = t.buf[n:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}
