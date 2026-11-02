//go:build linux || darwin

// Package fsutil holds small filesystem helpers tuned for reading tens of
// thousands of small files.
package fsutil

import (
	"io/fs"
	"syscall"
)

// ReadFile is os.ReadFile without the *os.File machinery: a regular file is
// opened, sized and read with plain system calls, skipping the poller
// registration, fcntl and finalizer work that os.Open does per file.
func ReadFile(path string) ([]byte, error) {
	var fd int
	var err error
	for {
		fd, err = syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	defer syscall.Close(fd)

	var st syscall.Stat_t
	size := 0
	if err := syscall.Fstat(fd, &st); err == nil && st.Size > 0 {
		size = int(st.Size)
	}
	buf := make([]byte, 0, size+1)
	for {
		if len(buf) == cap(buf) {
			buf = append(buf, 0)[:len(buf)]
		}
		n, err := syscall.Read(fd, buf[len(buf):cap(buf)])
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return nil, &fs.PathError{Op: "read", Path: path, Err: err}
		}
		if n <= 0 {
			return buf, nil
		}
		buf = buf[:len(buf)+n]
	}
}
