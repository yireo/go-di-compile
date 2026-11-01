// Package logx is a tiny leveled logger (replacement for Rust's log/env_logger).
package logx

import (
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

var (
	verbose atomic.Bool
	mu      sync.Mutex
)

// SetVerbose enables debug output.
func SetVerbose(v bool) { verbose.Store(v) }

// Verbose reports whether debug output is enabled.
func Verbose() bool { return verbose.Load() }

func emit(level, format string, args ...any) {
	ts := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	mu.Lock()
	defer mu.Unlock()
	fmt.Fprintf(os.Stderr, "[%s %-5s go_di_compile] %s\n", ts, level, fmt.Sprintf(format, args...))
}

// Debugf logs only in verbose mode.
func Debugf(format string, args ...any) {
	if verbose.Load() {
		emit("DEBUG", format, args...)
	}
}

// Infof always logs (Rust default level is Info).
func Infof(format string, args ...any) { emit("INFO", format, args...) }

func Warnf(format string, args ...any) { emit("WARN", format, args...) }

func Errorf(format string, args ...any) { emit("ERROR", format, args...) }
