package compiler

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/yireo/go-di-compile/internal/par"
	"github.com/yireo/go-di-compile/internal/phpextract"
)

// Whole-run fingerprint for --incremental: when no input file and no output
// file changed since the last successful run, the compile is skipped.
//
// Inputs are fingerprinted by path, size and modification time; outputs by
// the same for every file under generated/code and generated/metadata, so a
// deleted or edited generated file also forces a full run.

const runFpSchema = "go-di-compile run fingerprint v1"

type runFingerprint struct {
	inputs  string
	outputs string
}

func runFpPath(generatedRoot string) string {
	return filepath.Join(generatedRoot, ".fast-di-cache", "run.fp")
}

func loadRunFingerprint(generatedRoot string) (runFingerprint, bool) {
	data, err := os.ReadFile(runFpPath(generatedRoot))
	if err != nil {
		return runFingerprint{}, false
	}
	inputs, outputs, ok := strings.Cut(strings.TrimSpace(string(data)), "\n")
	if !ok || inputs == "" || outputs == "" {
		return runFingerprint{}, false
	}
	return runFingerprint{inputs: inputs, outputs: outputs}, true
}

func saveRunFingerprint(generatedRoot string, fp runFingerprint) {
	path := runFpPath(generatedRoot)
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = os.WriteFile(path, []byte(fp.inputs+"\n"+fp.outputs+"\n"), 0o644)
}

func removeRunFingerprint(generatedRoot string) {
	_ = os.Remove(runFpPath(generatedRoot))
}

// runInputs lists what a compile reads besides the scanned PHP files.
type runInputs struct {
	args        Args
	magentoRoot string
	comps       *ComponentPaths
	phpFiles    []string
	configFiles []string // di.xml, extension_attributes.xml, module.xml, ...
	actionList  string   // app_action_list.php content built from module Controller dirs
}

func computeRunInputsFp(in runInputs) string {
	h := sha256.New()
	fpStr(h, runFpSchema)
	fpStr(h, in.magentoRoot)
	fpStr(h, in.args.Output)
	fpBool(h, in.args.LegacyDiscovery)
	fpBool(h, in.args.IgnoreConstructorIntegrity)
	fpBool(h, in.args.Strict)
	fpBool(h, in.args.AllowDuplicateTypes)
	fpBool(h, in.args.Prune)

	// The binary itself: a rebuilt tool may generate different output.
	if exe, err := os.Executable(); err == nil {
		fpStat(h, exe)
	}
	// The PHP runtime: constants and reflection depend on it.
	if php, err := exec.LookPath(in.args.FallbackPhp); err == nil {
		fpStr(h, php)
		if real, err := filepath.EvalSymlinks(php); err == nil {
			fpStat(h, real)
		}
	}

	if in.comps != nil {
		for _, m := range in.comps.Modules {
			fpStr(h, m.Name)
			fpStr(h, m.Path)
		}
		fpStrs(h, in.comps.Libraries)
		fpStr(h, in.comps.Setup)
		for _, s := range in.comps.Statuses {
			fpStr(h, s.Name)
			fpInt(h, int64(s.Status))
		}
	}

	// Installation-wide files: module statuses, primary DI, Composer state
	// (covers vendor libraries that are reflected but not scanned).
	for _, rel := range []string{
		"app/etc/config.php",
		"app/etc/env.php",
		"app/etc/di.xml",
		"app/etc/extension_attributes.xml",
		"composer.lock",
		"vendor/autoload.php",
		"vendor/composer/installed.json",
		"vendor/composer/installed.php",
		"vendor/composer/autoload_classmap.php",
		"vendor/composer/autoload_psr4.php",
		"vendor/composer/autoload_files.php",
	} {
		fpStat(h, filepath.Join(in.magentoRoot, rel))
	}

	config := append([]string(nil), in.configFiles...)
	sort.Strings(config)
	fpStatList(h, config)
	fpStatList(h, in.phpFiles)
	fpStr(h, in.actionList)
	return hex.EncodeToString(h.Sum(nil))
}

// computeRunOutputsFp fingerprints every file under generated/code and
// generated/metadata.
func computeRunOutputsFp(codeRoot, metadataRoot string) string {
	h := sha256.New()
	fpStr(h, runFpSchema)
	files := phpextract.WalkMagentoPhpFiles([]string{codeRoot}, nil)
	fpInt(h, int64(len(files)))
	fpStatList(h, files)
	if entries, err := os.ReadDir(metadataRoot); err == nil {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, filepath.Join(metadataRoot, e.Name()))
		}
		sort.Strings(names)
		fpStatList(h, names)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// collectRunConfigFiles lists the XML inputs that affect a compile.
func collectRunConfigFiles(allDiXml, extensionAttrFiles, modulePaths []string) []string {
	out := make([]string, 0, len(allDiXml)+len(extensionAttrFiles)+len(modulePaths))
	out = append(out, allDiXml...)
	out = append(out, extensionAttrFiles...)
	for _, p := range modulePaths {
		out = append(out, filepath.Join(p, "etc", "module.xml"))
	}
	return out
}

func fpStatList(h hash.Hash, paths []string) {
	type st struct {
		size, mtime int64
		ok          bool
	}
	stats := par.Map(paths, func(p string) st {
		fi, err := os.Stat(p)
		if err != nil {
			return st{}
		}
		return st{size: fi.Size(), mtime: fi.ModTime().UnixNano(), ok: true}
	})
	for i, p := range paths {
		fpStr(h, p)
		s := stats[i]
		fpBool(h, s.ok)
		fpInt(h, s.size)
		fpInt(h, s.mtime)
	}
}

func fpStat(h hash.Hash, path string) {
	fpStr(h, path)
	fi, err := os.Stat(path)
	if err != nil {
		fpBool(h, false)
		return
	}
	fpBool(h, true)
	fpInt(h, fi.Size())
	fpInt(h, fi.ModTime().UnixNano())
}

func fpStr(h hash.Hash, s string) {
	fpInt(h, int64(len(s)))
	h.Write([]byte(s))
}

func fpStrs(h hash.Hash, ss []string) {
	fpInt(h, int64(len(ss)))
	for _, s := range ss {
		fpStr(h, s)
	}
}

func fpInt(h hash.Hash, n int64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(n))
	h.Write(b[:])
}

func fpBool(h hash.Hash, b bool) {
	if b {
		h.Write([]byte{1})
	} else {
		h.Write([]byte{0})
	}
}
