// Package phpworker manages long-lived PHP reflection worker processes.
//
// Each worker loads <magento-root>/vendor/autoload.php once, then reads
// "cmd:FQCN\n" lines from stdin and writes one JSON line per request.
// Supported commands: methods, kind, const, ctor.
package phpworker

import (
	"bufio"
	_ "embed"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed worker.php
var WorkerPHP string

type worker struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	writer *bufio.Writer
	reader *bufio.Reader
}

func spawn(phpBin, magentoRoot, scriptPath string) *worker {
	cmd := exec.Command(phpBin, "-d", "display_errors=0", "-d", "display_startup_errors=0", scriptPath, magentoRoot)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil
	}
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return nil
	}
	return &worker{cmd: cmd, stdin: stdin, writer: bufio.NewWriter(stdin), reader: bufio.NewReaderSize(stdout, 1<<16)}
}

// request sends one line and reads back one line. ok=false means the worker died.
func (w *worker) request(line string) (string, bool) {
	if _, err := w.writer.WriteString(line + "\n"); err != nil {
		return "", false
	}
	if err := w.writer.Flush(); err != nil {
		return "", false
	}
	resp, err := w.reader.ReadString('\n')
	if resp == "" && err != nil {
		return "", false
	}
	return strings.TrimRight(resp, "\n"), true
}

func (w *worker) close() {
	_ = w.stdin.Close()
	_ = w.cmd.Wait()
}

// Pool is a lazily-growing pool of PHP workers.
type Pool struct {
	mu          sync.Mutex
	workers     []*worker
	all         []*worker
	phpBin      string
	magentoRoot string
	scriptPath  string
	closed      bool

	requests     atomic.Int64
	requestNanos atomic.Int64
	spawns       atomic.Int64
}

// Stats is a snapshot of pool activity. RequestTime is summed over all
// callers, so with concurrent requests it can exceed wall-clock time.
type Stats struct {
	Requests    int64
	RequestTime time.Duration
	Spawns      int64
}

// Sub returns the activity between an earlier snapshot and s.
func (s Stats) Sub(earlier Stats) Stats {
	return Stats{
		Requests:    s.Requests - earlier.Requests,
		RequestTime: s.RequestTime - earlier.RequestTime,
		Spawns:      s.Spawns - earlier.Spawns,
	}
}

// Stats returns a snapshot of the pool's request and spawn counters.
func (p *Pool) Stats() Stats {
	return Stats{
		Requests:    p.requests.Load(),
		RequestTime: time.Duration(p.requestNanos.Load()),
		Spawns:      p.spawns.Load(),
	}
}

func (p *Pool) spawn() *worker {
	p.spawns.Add(1)
	return spawn(p.phpBin, p.magentoRoot, p.scriptPath)
}

func (p *Pool) checkout() *worker {
	p.mu.Lock()
	if n := len(p.workers); n > 0 {
		w := p.workers[n-1]
		p.workers = p.workers[:n-1]
		p.mu.Unlock()
		return w
	}
	p.mu.Unlock()
	w := p.spawn()
	if w != nil {
		p.mu.Lock()
		p.all = append(p.all, w)
		p.mu.Unlock()
	}
	return w
}

func (p *Pool) checkin(w *worker) {
	p.mu.Lock()
	p.workers = append(p.workers, w)
	p.mu.Unlock()
}

// Request runs a single request ("cmd:arg"), retrying once with a fresh worker
// if the checked-out worker has died. ok=false when no response was obtained.
func (p *Pool) Request(line string) (string, bool) {
	started := time.Now()
	defer func() {
		p.requests.Add(1)
		p.requestNanos.Add(int64(time.Since(started)))
	}()
	for i := 0; i < 2; i++ {
		w := p.checkout()
		if w == nil {
			return "", false
		}
		if resp, ok := w.request(line); ok {
			p.checkin(w)
			return resp, true
		}
		w.close()
	}
	return "", false
}

// Prewarm starts n workers in the background so their autoload bootstrap
// overlaps with other work instead of delaying the first requests.
func (p *Pool) Prewarm(n int) {
	for i := 0; i < n; i++ {
		go func() {
			w := p.spawn()
			if w == nil {
				return
			}
			p.mu.Lock()
			if p.closed {
				p.mu.Unlock()
				w.close()
				return
			}
			p.all = append(p.all, w)
			p.workers = append(p.workers, w)
			p.mu.Unlock()
		}()
	}
}

// Close terminates all workers.
func (p *Pool) Close() {
	p.mu.Lock()
	all := p.all
	p.all = nil
	p.workers = nil
	p.closed = true
	p.mu.Unlock()
	// Workers hold no state worth a clean shutdown; kill them instead of
	// waiting for each PHP process to tear down its loaded class graph.
	for _, w := range all {
		_ = w.stdin.Close()
		if w.cmd.Process != nil {
			_ = w.cmd.Process.Kill()
		}
	}
	for _, w := range all {
		_ = w.cmd.Wait()
	}
}

var (
	global   *Pool
	globalMu sync.Mutex
)

// Init writes the worker script to the temp dir and initialises the global pool.
// Returns the script path (caller should remove it on exit).
func Init(phpBin, magentoRoot string) (string, error) {
	scriptPath := filepath.Join(os.TempDir(), fmt.Sprintf("fast-di-worker-%d.php", os.Getpid()))
	if err := os.WriteFile(scriptPath, []byte(WorkerPHP), 0o644); err != nil {
		return "", fmt.Errorf("failed to write PHP worker script to temp dir: %w", err)
	}
	globalMu.Lock()
	defer globalMu.Unlock()
	if global == nil {
		global = &Pool{phpBin: phpBin, magentoRoot: magentoRoot, scriptPath: scriptPath}
	}
	return scriptPath, nil
}

// Global returns the global pool, or nil if Init was never called
// (equivalent of PHP_WORKER_POOL.get()).
func Global() *Pool {
	globalMu.Lock()
	defer globalMu.Unlock()
	return global
}

// Shutdown closes the global pool's workers.
func Shutdown() {
	if p := Global(); p != nil {
		p.Close()
	}
}
