package phpextract

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWalkExcludesTestDirs(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "src/Foo.php"), "<?php")
	writeFile(t, filepath.Join(root, "src/Test/FooTest.php"), "<?php")
	writeFile(t, filepath.Join(root, "src/tests/bar_test.php"), "<?php")

	files := WalkPhpFiles([]string{root})
	if len(files) != 1 {
		t.Fatalf("Only Foo.php should be found, not test files: %v", files)
	}
	if !strings.HasSuffix(files[0], "Foo.php") {
		t.Fatalf("got %v", files)
	}
}

func TestWalkDeterministic(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"Zzz.php", "Aaa.php", "Mmm.php"} {
		writeFile(t, filepath.Join(root, "src", name), "<?php")
	}
	r1 := WalkPhpFiles([]string{root})
	r2 := WalkPhpFiles([]string{root})
	if !reflect.DeepEqual(r1, r2) {
		t.Fatalf("%v != %v", r1, r2)
	}
	var names []string
	for _, p := range r1 {
		names = append(names, filepath.Base(p))
	}
	if !reflect.DeepEqual(names, []string{"Aaa.php", "Mmm.php", "Zzz.php"}) {
		t.Fatalf("got %v", names)
	}
}

func TestReadModulePathsIncludesSetupRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "setup/src/Magento/Setup"), 0o755); err != nil {
		t.Fatal(err)
	}
	paths := ReadModulePaths(root)
	if !containsPath(paths, filepath.Join(root, "setup")) {
		t.Fatalf("got %v", paths)
	}
}

func TestReadModulePathsIncludesNestedRegistrationPaths(t *testing.T) {
	root := t.TempDir()
	moduleRoot := filepath.Join(root, "vendor/acme/pkg/src/deep/module-a")
	writeFile(t, filepath.Join(moduleRoot, "registration.php"), "<?php")
	paths := ReadModulePaths(root)
	if !containsPath(paths, moduleRoot) {
		t.Fatalf("got %v", paths)
	}
}

// --- Additional tests for the `ignore` crate emulation ---

func relNames(root string, files []string) []string {
	var out []string
	for _, f := range files {
		r, _ := filepath.Rel(root, f)
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

func TestWalkHiddenAndTypes(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "A.php"), "")
	writeFile(t, filepath.Join(root, "B.txt"), "")
	writeFile(t, filepath.Join(root, "C.PHP"), "")
	writeFile(t, filepath.Join(root, ".hidden/D.php"), "")
	// Hidden *files* matching the type selection are whitelisted by the type
	// matcher, so the ignore crate does not apply its hidden check to them.
	writeFile(t, filepath.Join(root, ".E.php"), "")
	if err := os.Symlink(filepath.Join(root, "A.php"), filepath.Join(root, "Link.php")); err != nil {
		t.Fatal(err)
	}
	got := relNames(root, WalkPhpFiles([]string{root}))
	want := []string{".E.php", "A.php"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestWalkGitignoreRequiresGit(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".gitignore"), "Ignored.php\n")
	writeFile(t, filepath.Join(root, "Ignored.php"), "")
	writeFile(t, filepath.Join(root, "Kept.php"), "")
	got := relNames(root, WalkPhpFiles([]string{root}))
	if !reflect.DeepEqual(got, []string{"Ignored.php", "Kept.php"}) {
		t.Fatalf("without .git: got %v", got)
	}
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	got = relNames(root, WalkPhpFiles([]string{root}))
	if !reflect.DeepEqual(got, []string{"Kept.php"}) {
		t.Fatalf("with .git: got %v", got)
	}
}

func TestWalkGitignorePatterns(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git/info"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, ".git/info/exclude"), "Excluded.php\n")
	writeFile(t, filepath.Join(root, ".gitignore"), "# comment\n/build/\ngen*/\n!keep.php\n*.php\n!Keep*.php\nsub/**/deep.php\n")
	writeFile(t, filepath.Join(root, "Keep1.php"), "")
	writeFile(t, filepath.Join(root, "Drop.php"), "")
	writeFile(t, filepath.Join(root, "Excluded.php"), "")
	writeFile(t, filepath.Join(root, "build/Keep2.php"), "")
	writeFile(t, filepath.Join(root, "x/build/Keep3.php"), "")
	writeFile(t, filepath.Join(root, "generated/Keep4.php"), "")
	writeFile(t, filepath.Join(root, "sub/a/b/Keep5.php"), "")
	writeFile(t, filepath.Join(root, "sub/a/b/deep.php"), "")
	// nested .gitignore overrides parent
	writeFile(t, filepath.Join(root, "nested/.gitignore"), "!Drop.php\n")
	writeFile(t, filepath.Join(root, "nested/Drop.php"), "")
	// .ignore takes precedence over .gitignore
	writeFile(t, filepath.Join(root, "ign/.ignore"), "Keep6.php\n")
	writeFile(t, filepath.Join(root, "ign/Keep6.php"), "")
	got := relNames(root, WalkPhpFiles([]string{root}))
	want := []string{"Keep1.php", "nested/Drop.php", "sub/a/b/Keep5.php", "x/build/Keep3.php"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestWalkParentGitignore(t *testing.T) {
	top := t.TempDir()
	if err := os.MkdirAll(filepath.Join(top, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(top, ".gitignore"), "mod/Gen.php\n")
	writeFile(t, filepath.Join(top, "mod/Gen.php"), "")
	writeFile(t, filepath.Join(top, "mod/Ok.php"), "")
	mod := filepath.Join(top, "mod")
	got := relNames(mod, WalkPhpFiles([]string{mod}))
	if !reflect.DeepEqual(got, []string{"Ok.php"}) {
		t.Fatalf("got %v", got)
	}
}

func TestGlobCompile(t *testing.T) {
	cases := []struct {
		glob, path string
		want       bool
	}{
		{"**/foo", "foo", true},
		{"**/foo", "a/b/foo", true},
		{"**/*.php", "a/b.php", true},
		{"*.php", "a/b.php", false},
		{"a/**/b", "a/b", true},
		{"a/**/b", "a/x/y/b", true},
		{"a/**/*", "a/x", true},
		{"a/**", "a/x/y", true},
		{"**", "anything/at/all", true},
		{"[abc].php", "b.php", true},
		{"[!abc].php", "b.php", false},
		{"[a-c]x", "bx", true},
		{"[abc", "[abc", true},
		{"{a,b}.php", "b.php", true},
		{"\\*.php", "*.php", true},
		{"\\*.php", "x.php", false},
		{"a?c", "abc", true},
		{"a?c", "a/c", false},
	}
	for _, c := range cases {
		re, err := compileGitignoreGlob(c.glob)
		if err != nil {
			t.Fatalf("%s: %v", c.glob, err)
		}
		if got := re.MatchString(c.path); got != c.want {
			t.Errorf("glob %q path %q: got %v want %v (re %s)", c.glob, c.path, got, c.want, re)
		}
	}
}

func TestComparePathsComponentOrder(t *testing.T) {
	// Rust Path ordering is component-wise: "a/b/c" < "a/b-c".
	paths := []string{"a/b-c", "a/b/c", "a/b"}
	got := sortDedupPaths(paths)
	want := []string{"a/b", "a/b/c", "a/b-c"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	if ComparePaths("a//b", "a/b") != 0 || ComparePaths("a/./b", "a/b") != 0 {
		t.Fatal("expected component equality")
	}
}

func TestComparePathsComponentWise(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"/a/b", "/a-c", -1}, // component "a" < "a-c", unlike byte order
		{"/a/b", "/a/b", 0},
		{"/a//b/", "/a/b", 0},
		{"/a/./b", "/a/b", 0},
		{"./a", "a", -1},
		{"/a", "a", -1},
		{"/a/..", "/a/b", -1},
		{"/a/b/c", "/a/b", 1},
	}
	for _, c := range cases {
		if got := ComparePaths(c.a, c.b); got != c.want {
			t.Errorf("ComparePaths(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestWalkMagentoPhpFilesMatchesClassesScanner(t *testing.T) {
	root := t.TempDir()
	other := t.TempDir()
	write := func(base, rel string) {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("<?php\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(root, "Model/A.php")
	write(root, ".hidden/B.php")       // hidden directories are entered
	write(root, "Model/.C.php")        // dot files are skipped
	write(root, "Model/D.phtml")       // only .php
	write(root, "Test/Unit/ETest.php") // left to the exclude callback
	write(other, "Linked.php")
	if err := os.Symlink(other, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	realRoot, _ := filepath.EvalSymlinks(root)
	realOther, _ := filepath.EvalSymlinks(other)
	exclude := func(p string) bool { return strings.Contains(p, "/Test/") }
	got := WalkMagentoPhpFiles([]string{root}, exclude)
	want := []string{
		realRoot + "/.hidden/B.php",
		realRoot + "/Model/A.php",
		realOther + "/Linked.php",
	}
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}
