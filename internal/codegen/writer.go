// Content-addressed file writer — TKT-022

package codegen

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/yireo/go-di-compile/internal/fsutil"
)

// createdDirs remembers directories already ensured by WriteIfChanged so that
// thousands of generated files sharing a parent do not each pay for MkdirAll.
var createdDirs sync.Map

// WriteIfChanged writes content to path only if it differs from the existing file.
// Returns true if the file was written (content changed or new).
//
// Writes go to a temporary file in the same directory that is then renamed
// over the target, so a running Magento never includes a half-written file.
func WriteIfChanged(path, content string) (bool, error) {
	// The Rust version hashes both sides first as a fast reject and then
	// confirms with string equality; a direct comparison is equivalent.
	if existing, err := fsutil.ReadFile(path); err == nil {
		if string(existing) == content {
			return false, nil
		}
	}

	parent := filepath.Dir(path)
	if _, ok := createdDirs.Load(parent); !ok {
		if err := os.MkdirAll(parent, 0o777); err != nil {
			return false, err
		}
		createdDirs.Store(parent, struct{}{})
	}
	if err := writeFileAtomic(path, []byte(content)); err != nil {
		return false, err
	}
	return true, nil
}

var tmpCounter atomic.Uint64

func writeFileAtomic(path string, data []byte) error {
	// O_EXCL on a unique name; the kernel applies the umask to 0666 just like
	// a plain os.WriteFile would.
	tmpName := fmt.Sprintf("%s/.%s.%d.%d.tmp", filepath.Dir(path), filepath.Base(path), os.Getpid(), tmpCounter.Add(1))
	f, err := os.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmpName)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}
