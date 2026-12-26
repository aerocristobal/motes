// SPDX-License-Identifier: MIT
package dream

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/term"

	"motes/internal/core"
	"motes/internal/localmodel"
)

// LocalInvoker runs a model in a llama-server that motes downloads, starts on
// the first request and stops on Close. Nothing leaves the machine.
type LocalInvoker struct {
	entry     core.ProviderEntry
	model     string
	rpm       int
	serveOpts localmodel.ServeOptions

	mu     sync.Mutex
	server *localmodel.Server
	inner  *OpenAIInvoker
	failed error // a start failure is not retried for every question
	peak   int64
}

var _ StructuredInvoker = (*LocalInvoker)(nil)

// NewLocalInvoker reads options ctx_size, threads and gpu_layers.
func NewLocalInvoker(entry core.ProviderEntry, rateLimitRPM int) (*LocalInvoker, error) {
	li := &LocalInvoker{entry: entry, model: entry.Model, rpm: rateLimitRPM}
	if li.model == "" {
		li.model = localmodel.DefaultModel
	}
	if _, ok := localmodel.Lookup(li.model); !ok {
		return nil, fmt.Errorf("unknown local model %q (run `mote model ls`)", li.model)
	}
	for name, set := range map[string]func(int){
		"ctx_size":   func(n int) { li.serveOpts.CtxSize = n },
		"threads":    func(n int) { li.serveOpts.Threads = n },
		"gpu_layers": func(n int) { li.serveOpts.GPULayers = &n },
	} {
		if raw := entry.Options[name]; raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("local options.%s must be a non-negative integer; got %q", name, raw)
			}
			set(n)
		}
	}
	return li, nil
}

// Model returns the catalog name of the model.
func (li *LocalInvoker) Model() string { return li.model }

// start downloads the model if a person is there to see it, then serves it.
func (li *LocalInvoker) start() (*OpenAIInvoker, error) {
	li.mu.Lock()
	defer li.mu.Unlock()
	if li.inner != nil || li.failed != nil {
		return li.inner, li.failed
	}
	li.inner, li.failed = li.launch()
	return li.inner, li.failed
}

func (li *LocalInvoker) launch() (*OpenAIInvoker, error) {
	store, err := localmodel.DefaultStore()
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	if !store.Installed(li.model) {
		// Hooks and scripts must never start a multi-gigabyte download.
		if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stderr.Fd())) {
			return nil, fmt.Errorf("local model %s is not installed; run `mote model pull %s`", li.model, li.model)
		}
		m, _ := localmodel.Lookup(li.model)
		fmt.Fprintf(os.Stderr, "Downloading %s (%.1f GB, %s) for the dream cycle...\n", m.Name, float64(m.SizeBytes)/1e9, m.License)
		if err := store.Pull(ctx, li.model, os.Stderr); err != nil {
			return nil, err
		}
	}
	opts := li.serveOpts
	if opts.Threads == 0 {
		opts.Threads = restrictedCPUs()
	}
	server, err := store.Start(ctx, li.model, opts)
	if err != nil {
		return nil, err
	}
	options := map[string]string{"base_url": server.BaseURL, "temperature": "0"}
	for _, k := range []string{"max_tokens", "temperature", "timeout_seconds", "structured_output"} {
		if v := li.entry.Options[k]; v != "" {
			options[k] = v
		}
	}
	inner, err := NewOpenAIInvoker(core.ProviderEntry{Model: li.model, Auth: server.APIKey, Options: options}, li.rpm)
	if err != nil {
		_ = server.Stop()
		return nil, err
	}
	li.server = server
	return inner, nil
}

// restrictedCPUs is the CPU count when the process is confined to fewer CPUs
// than the machine has (a container or taskset), else 0. llama-server counts the
// whole machine and runs far slower with more threads than CPUs.
func restrictedCPUs() int {
	info, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return 0
	}
	var total int
	for _, line := range strings.Split(string(info), "\n") {
		if strings.HasPrefix(line, "processor") {
			total++
		}
	}
	if n := runtime.GOMAXPROCS(0); n < total {
		return n
	}
	return 0
}

// Invoke starts the server if needed and sends the prompt.
func (li *LocalInvoker) Invoke(prompt, tier string) (InvokeResult, error) {
	inner, err := li.start()
	if err != nil {
		return InvokeResult{}, err
	}
	return inner.Invoke(prompt, tier)
}

// InvokeStructured starts the server if needed and asks one question.
func (li *LocalInvoker) InvokeStructured(req StructuredRequest) (InvokeResult, error) {
	inner, err := li.start()
	if err != nil {
		return InvokeResult{}, err
	}
	return inner.InvokeStructured(req)
}

// Close stops the server, remembering how much memory it used.
func (li *LocalInvoker) Close() error {
	li.mu.Lock()
	defer li.mu.Unlock()
	if li.server == nil {
		return nil
	}
	err := li.server.Stop()
	li.peak = max(li.peak, li.server.PeakRSSBytes())
	li.server, li.inner = nil, nil
	return err
}

// PeakRSS is the server's peak memory, known once it has stopped.
func (li *LocalInvoker) PeakRSS() int64 {
	li.mu.Lock()
	defer li.mu.Unlock()
	return li.peak
}

// peakRSS returns the peak memory of a managed backend, or 0.
func peakRSS(inv Invoker) int64 {
	if g, ok := inv.(*gatedInvoker); ok {
		inv = g.inner
	}
	if li, ok := inv.(*LocalInvoker); ok {
		return li.PeakRSS()
	}
	return 0
}
