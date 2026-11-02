// Package par provides bounded parallel helpers (replacement for rayon).
package par

import (
	"runtime"
	"sync"
	"sync/atomic"
)

var jobs atomic.Int64

func init() { jobs.Store(int64(defaultJobs())) }

// defaultJobs follows GOMAXPROCS rather than NumCPU so a container CPU quota
// (honoured by the runtime since Go 1.25) also bounds the worker count.
func defaultJobs() int { return runtime.GOMAXPROCS(0) }

// SetJobs sets the global worker count (<=0 resets to GOMAXPROCS).
func SetJobs(n int) {
	if n <= 0 {
		n = defaultJobs()
	}
	jobs.Store(int64(n))
}

// Jobs returns the global worker count.
func Jobs() int { return int(jobs.Load()) }

// ForEach calls f(i) for every index in [0, n) using the global worker count.
func ForEach(n int, f func(i int)) {
	if n == 0 {
		return
	}
	w := Jobs()
	if w > n {
		w = n
	}
	if w <= 1 {
		for i := 0; i < n; i++ {
			f(i)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	wg.Add(w)
	for k := 0; k < w; k++ {
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				f(i)
			}
		}()
	}
	wg.Wait()
}

// Map applies f to every item in parallel and returns results in input order.
func Map[T, R any](items []T, f func(T) R) []R {
	out := make([]R, len(items))
	ForEach(len(items), func(i int) { out[i] = f(items[i]) })
	return out
}

// FilterMap applies f in parallel and keeps results where ok is true, in input order.
func FilterMap[T, R any](items []T, f func(T) (R, bool)) []R {
	type slot struct {
		v  R
		ok bool
	}
	tmp := make([]slot, len(items))
	ForEach(len(items), func(i int) {
		v, ok := f(items[i])
		tmp[i] = slot{v, ok}
	})
	out := make([]R, 0, len(items))
	for _, s := range tmp {
		if s.ok {
			out = append(out, s.v)
		}
	}
	return out
}
