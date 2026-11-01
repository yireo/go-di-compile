package phpextract

// Emulation of the subset of the Rust `ignore` crate (v0.4.25, with globset
// v0.4.18) used by walker.rs: a `WalkBuilder` with default options
// (hidden files skipped, parents=true, .ignore, .gitignore, .git/info/exclude
// and global gitignore honoured, require_git=true, follow_links=false),
// a "*.php" file-type selection and an entry filter.

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

type ignoreMatch int

const (
	matchNone ignoreMatch = iota
	matchIgnore
	matchWhitelist
)

func (m ignoreMatch) or(other ignoreMatch) ignoreMatch {
	if m != matchNone {
		return m
	}
	return other
}

// ---------------------------------------------------------------------------
// globset emulation
// ---------------------------------------------------------------------------

type globTokKind int

const (
	tokLiteral globTokKind = iota
	tokAny
	tokZeroOrMore
	tokRecursivePrefix
	tokRecursiveSuffix
	tokRecursiveZeroOrMore
	tokClass
	tokAlternates
)

type globToken struct {
	kind    globTokKind
	lit     rune
	negated bool
	ranges  [][2]rune
	alts    [][]globToken
}

type globError string

func (e globError) Error() string { return string(e) }

type globParser struct {
	chars              []rune
	idx                int
	alternatesStack    []int
	branches           [][]globToken
	prev               rune // -1 == None
	cur                rune // -1 == None
	foundUnclosedClass bool
	backslashEscape    bool
	allowUnclosedClass bool
}

func (p *globParser) bump() rune {
	p.prev = p.cur
	if p.idx < len(p.chars) {
		p.cur = p.chars[p.idx]
		p.idx++
	} else {
		p.cur = -1
	}
	return p.cur
}

func (p *globParser) peek() rune {
	if p.idx < len(p.chars) {
		return p.chars[p.idx]
	}
	return -1
}

func (p *globParser) pushToken(t globToken) error {
	if len(p.branches) == 0 {
		return globError("unopened alternates")
	}
	p.branches[len(p.branches)-1] = append(p.branches[len(p.branches)-1], t)
	return nil
}

func (p *globParser) popToken() (globToken, error) {
	if len(p.branches) == 0 {
		return globToken{}, globError("unopened alternates")
	}
	last := p.branches[len(p.branches)-1]
	t := last[len(last)-1]
	p.branches[len(p.branches)-1] = last[:len(last)-1]
	return t, nil
}

func (p *globParser) haveTokens() (bool, error) {
	if len(p.branches) == 0 {
		return false, globError("unopened alternates")
	}
	return len(p.branches[len(p.branches)-1]) > 0, nil
}

func (p *globParser) parse() error {
	for {
		c := p.bump()
		if c < 0 {
			return nil
		}
		var err error
		switch {
		case c == '?':
			err = p.pushToken(globToken{kind: tokAny})
		case c == '*':
			err = p.parseStar()
		case c == '[' && !p.foundUnclosedClass:
			err = p.parseClass()
		case c == '{':
			p.alternatesStack = append(p.alternatesStack, len(p.branches))
			p.branches = append(p.branches, nil)
		case c == '}':
			err = p.popAlternate()
		case c == ',':
			if len(p.alternatesStack) == 0 {
				err = p.pushToken(globToken{kind: tokLiteral, lit: ','})
			} else {
				p.branches = append(p.branches, nil)
			}
		case c == '\\':
			err = p.parseBackslash()
		default:
			err = p.pushToken(globToken{kind: tokLiteral, lit: c})
		}
		if err != nil {
			return err
		}
	}
}

func (p *globParser) popAlternate() error {
	if len(p.alternatesStack) == 0 {
		return globError("unopened alternates")
	}
	start := p.alternatesStack[len(p.alternatesStack)-1]
	p.alternatesStack = p.alternatesStack[:len(p.alternatesStack)-1]
	alts := make([][]globToken, len(p.branches)-start)
	copy(alts, p.branches[start:])
	p.branches = p.branches[:start]
	return p.pushToken(globToken{kind: tokAlternates, alts: alts})
}

func (p *globParser) parseBackslash() error {
	if p.backslashEscape {
		c := p.bump()
		if c < 0 {
			return globError("dangling escape")
		}
		return p.pushToken(globToken{kind: tokLiteral, lit: c})
	}
	return p.pushToken(globToken{kind: tokLiteral, lit: '\\'})
}

func (p *globParser) parseStar() error {
	prev := p.prev
	if p.peek() != '*' {
		return p.pushToken(globToken{kind: tokZeroOrMore})
	}
	p.bump()
	have, err := p.haveTokens()
	if err != nil {
		return err
	}
	if !have {
		if pk := p.peek(); pk >= 0 && pk != '/' {
			if err := p.pushToken(globToken{kind: tokZeroOrMore}); err != nil {
				return err
			}
			return p.pushToken(globToken{kind: tokZeroOrMore})
		}
		if err := p.pushToken(globToken{kind: tokRecursivePrefix}); err != nil {
			return err
		}
		p.bump()
		return nil
	}

	if prev != '/' {
		if len(p.branches) <= 1 || (prev != ',' && prev != '{') {
			if err := p.pushToken(globToken{kind: tokZeroOrMore}); err != nil {
				return err
			}
			return p.pushToken(globToken{kind: tokZeroOrMore})
		}
	}
	var isSuffix bool
	switch pk := p.peek(); {
	case pk < 0:
		p.bump()
		isSuffix = true
	case (pk == ',' || pk == '}') && len(p.branches) >= 2:
		isSuffix = true
	case pk == '/':
		p.bump()
		isSuffix = false
	default:
		if err := p.pushToken(globToken{kind: tokZeroOrMore}); err != nil {
			return err
		}
		return p.pushToken(globToken{kind: tokZeroOrMore})
	}
	t, err := p.popToken()
	if err != nil {
		return err
	}
	switch t.kind {
	case tokRecursivePrefix:
		return p.pushToken(globToken{kind: tokRecursivePrefix})
	case tokRecursiveSuffix:
		return p.pushToken(globToken{kind: tokRecursiveSuffix})
	default:
		if isSuffix {
			return p.pushToken(globToken{kind: tokRecursiveSuffix})
		}
		return p.pushToken(globToken{kind: tokRecursiveZeroOrMore})
	}
}

func (p *globParser) parseClass() error {
	savedIdx, savedPrev, savedCur := p.idx, p.prev, p.cur
	var ranges [][2]rune
	negated := false
	if pk := p.peek(); pk == '!' || pk == '^' {
		p.bump()
		negated = true
	}
	first := true
	inRange := false
	for {
		c := p.bump()
		if c < 0 {
			if p.allowUnclosedClass {
				p.idx, p.prev, p.cur = savedIdx, savedPrev, savedCur
				p.foundUnclosedClass = true
				return p.pushToken(globToken{kind: tokLiteral, lit: '['})
			}
			return globError("unclosed character class")
		}
		switch c {
		case ']':
			if first {
				ranges = append(ranges, [2]rune{']', ']'})
			} else {
				goto done
			}
		case '-':
			if first {
				ranges = append(ranges, [2]rune{'-', '-'})
			} else if inRange {
				r := &ranges[len(ranges)-1]
				r[1] = '-'
				if r[1] < r[0] {
					return globError("invalid range")
				}
				inRange = false
			} else {
				inRange = true
			}
		default:
			if inRange {
				r := &ranges[len(ranges)-1]
				r[1] = c
				if r[1] < r[0] {
					return globError("invalid range")
				}
			} else {
				ranges = append(ranges, [2]rune{c, c})
			}
			inRange = false
		}
		first = false
	}
done:
	if inRange {
		ranges = append(ranges, [2]rune{'-', '-'})
	}
	return p.pushToken(globToken{kind: tokClass, negated: negated, ranges: ranges})
}

func escapeGlobLiteral(c rune) string {
	if c < utf8.RuneSelf && strings.ContainsRune(`\.+*?()|[]{}^$#&-~`, c) {
		return `\` + string(c)
	}
	return regexp.QuoteMeta(string(c))
}

func globTokensToRegex(tokens []globToken, re *strings.Builder) {
	for _, t := range tokens {
		switch t.kind {
		case tokLiteral:
			re.WriteString(escapeGlobLiteral(t.lit))
		case tokAny:
			re.WriteString("[^/]")
		case tokZeroOrMore:
			re.WriteString("[^/]*")
		case tokRecursivePrefix:
			re.WriteString("(?:/?|.*/)")
		case tokRecursiveSuffix:
			re.WriteString("/.*")
		case tokRecursiveZeroOrMore:
			re.WriteString("(?:/|/.*/)")
		case tokClass:
			re.WriteByte('[')
			if t.negated {
				re.WriteByte('^')
			}
			for _, r := range t.ranges {
				re.WriteString(escapeGlobLiteral(r[0]))
				if r[0] != r[1] {
					re.WriteByte('-')
					re.WriteString(escapeGlobLiteral(r[1]))
				}
			}
			re.WriteByte(']')
		case tokAlternates:
			var parts []string
			for _, pat := range t.alts {
				var alt strings.Builder
				globTokensToRegex(pat, &alt)
				if alt.Len() > 0 {
					parts = append(parts, alt.String())
				}
			}
			if len(parts) > 0 {
				re.WriteString("(?:")
				re.WriteString(strings.Join(parts, "|"))
				re.WriteByte(')')
			}
		}
	}
}

// compileGitignoreGlob compiles a glob with globset options
// literal_separator(true), backslash_escape(true), allow_unclosed_class(true).
func compileGitignoreGlob(glob string) (*regexp.Regexp, error) {
	p := &globParser{
		chars:              []rune(glob),
		branches:           [][]globToken{nil},
		prev:               -1,
		cur:                -1,
		backslashEscape:    true,
		allowUnclosedClass: true,
	}
	if err := p.parse(); err != nil {
		return nil, err
	}
	if len(p.branches) > 1 {
		return nil, globError("unclosed alternates")
	}
	tokens := p.branches[0]
	var re strings.Builder
	re.WriteByte('^')
	if len(tokens) == 1 && tokens[0].kind == tokRecursivePrefix {
		re.WriteString(".*$")
	} else {
		globTokensToRegex(tokens, &re)
		re.WriteByte('$')
	}
	return regexp.Compile(re.String())
}

// ---------------------------------------------------------------------------
// gitignore matcher
// ---------------------------------------------------------------------------

type gitignoreGlob struct {
	re          *regexp.Regexp
	isWhitelist bool
	isOnlyDir   bool
}

type gitignore struct {
	root  string
	globs []gitignoreGlob
}

func newGitignoreBuilder(root string) *gitignore {
	if r, ok := bytePrefixStrip("./", root); ok {
		root = r
	}
	return &gitignore{root: root}
}

func (g *gitignore) isEmpty() bool { return g == nil || len(g.globs) == 0 }

// addFile adds each glob from the given gitignore-formatted file.
func (g *gitignore) addFile(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	r := bufio.NewReader(bytes.NewReader(data))
	i := 0
	for {
		line, rerr := r.ReadString('\n')
		if line == "" && rerr != nil {
			break
		}
		line = strings.TrimSuffix(line, "\n")
		line = strings.TrimSuffix(line, "\r")
		if !utf8.ValidString(line) {
			break
		}
		if i == 0 {
			for strings.HasPrefix(line, "\uFEFF") {
				line = strings.TrimPrefix(line, "\uFEFF")
			}
		}
		g.addLine(line)
		i++
		if rerr != nil {
			break
		}
	}
}

func (g *gitignore) addLine(line string) {
	if strings.HasPrefix(line, "#") {
		return
	}
	if !strings.HasSuffix(line, "\\ ") {
		line = strings.TrimRightFunc(line, unicode.IsSpace)
	}
	if line == "" {
		return
	}
	var glob gitignoreGlob
	isAbsolute := false
	if strings.HasPrefix(line, "\\!") || strings.HasPrefix(line, "\\#") {
		line = line[1:]
		isAbsolute = strings.HasPrefix(line, "/")
	} else {
		if strings.HasPrefix(line, "!") {
			glob.isWhitelist = true
			line = line[1:]
		}
		if strings.HasPrefix(line, "/") {
			line = line[1:]
			isAbsolute = true
		}
	}
	if strings.HasSuffix(line, "/") {
		glob.isOnlyDir = true
		line = line[:len(line)-1]
		if strings.HasSuffix(line, "\\") {
			line = line[:len(line)-1]
		}
	}
	actual := line
	if !isAbsolute && !strings.Contains(line, "/") {
		if !(strings.HasPrefix(actual, "**/") || actual == "**") {
			actual = "**/" + actual
		}
	}
	if strings.HasSuffix(actual, "/**") {
		actual += "/*"
	}
	re, err := compileGitignoreGlob(actual)
	if err != nil {
		return
	}
	glob.re = re
	g.globs = append(g.globs, glob)
}

func (g *gitignore) strip(path string) string {
	if p, ok := bytePrefixStrip("./", path); ok {
		path = p
	}
	if g.root != "." && strings.Contains(path, "/") {
		if p, ok := bytePrefixStrip(g.root, path); ok {
			path = p
			if p2, ok := bytePrefixStrip("/", path); ok {
				path = p2
			}
		}
	}
	return path
}

func (g *gitignore) matched(path string, isDir bool) ignoreMatch {
	if g.isEmpty() {
		return matchNone
	}
	cand := g.strip(path)
	for i := len(g.globs) - 1; i >= 0; i-- {
		gl := &g.globs[i]
		if !gl.re.MatchString(cand) {
			continue
		}
		if !gl.isOnlyDir || isDir {
			if gl.isWhitelist {
				return matchWhitelist
			}
			return matchIgnore
		}
	}
	return matchNone
}

// createGitignore mirrors ignore::dir::create_gitignore.
func createGitignore(dir, dirForIgnorefile string, names []string) *gitignore {
	g := newGitignoreBuilder(dir)
	for _, name := range names {
		gipath := rustJoin(dirForIgnorefile, name)
		if pathExists(gipath) {
			g.addFile(gipath)
		}
	}
	return g
}

var excludesFileRe = regexp.MustCompile(`(?im)^[\t\n\v\f\r ]*excludesfile[\t\n\v\f\r ]*=[\t\n\v\f\r ]*"?[\t\n\v\f\r ]*([^\t\n\v\f\r ]+?)[\t\n\v\f\r ]*"?[\t\n\v\f\r ]*$`)

func parseExcludesFile(data []byte) (string, bool) {
	m := excludesFileRe.FindSubmatch(data)
	if m == nil {
		return "", false
	}
	if !utf8.Valid(m[1]) {
		return "", false
	}
	s := string(m[1])
	if home, ok := homeDir(); ok {
		s = strings.ReplaceAll(s, "~", home)
	}
	return s, true
}

func homeDir() (string, bool) {
	h := os.Getenv("HOME")
	if h == "" {
		return "", false
	}
	return h, true
}

func xdgConfigBase() (string, bool) {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return x, true
	}
	if h, ok := homeDir(); ok {
		return rustJoin(h, ".config"), true
	}
	return "", false
}

// gitconfigExcludesPath mirrors ignore::gitignore::gitconfig_excludes_path.
func gitconfigExcludesPath() (string, bool) {
	if h, ok := homeDir(); ok {
		if data, err := os.ReadFile(rustJoin(h, ".gitconfig")); err == nil {
			if p, ok := parseExcludesFile(data); ok {
				return p, true
			}
		}
	}
	if base, ok := xdgConfigBase(); ok {
		if data, err := os.ReadFile(rustJoin(base, "git/config")); err == nil {
			if p, ok := parseExcludesFile(data); ok {
				return p, true
			}
		}
	}
	if base, ok := xdgConfigBase(); ok {
		return rustJoin(base, "git/ignore"), true
	}
	return "", false
}

func buildGlobalGitignore() *gitignore {
	cwd, err := os.Getwd()
	if err != nil {
		return nil
	}
	path, ok := gitconfigExcludesPath()
	if !ok {
		return nil
	}
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
		return nil
	}
	g := newGitignoreBuilder(cwd)
	g.addFile(path)
	return g
}

// ---------------------------------------------------------------------------
// directory ignore stack
// ---------------------------------------------------------------------------

type ignoreDir struct {
	parent           *ignoreDir
	dir              string
	isAbsoluteParent bool
	absoluteBase     string // "" == None
	ignoreMatcher    *gitignore
	gitMatcher       *gitignore
	excludeMatcher   *gitignore
	hasGit           bool
}

// resolveGitCommondir mirrors ignore::dir::resolve_git_commondir.
func resolveGitCommondir(dir string, gitIsFile bool) (string, bool) {
	gitDir := rustJoin(dir, ".git")
	if !gitIsFile {
		return gitDir, true
	}
	line, ok := readFirstLine(gitDir)
	if !ok || !strings.HasPrefix(line, "gitdir: ") {
		return "", false
	}
	realGitDir := line[len("gitdir: "):]
	commondirLine, ok := readFirstLine(rustJoin(realGitDir, "commondir"))
	if !ok {
		return "", false
	}
	if strings.HasPrefix(commondirLine, ".") {
		return rustJoin(realGitDir, commondirLine), true
	}
	return commondirLine, true
}

func readFirstLine(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return "", false
	}
	line := string(data)
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	line = strings.TrimSuffix(line, "\r")
	if !utf8.ValidString(line) {
		return "", false
	}
	return line, true
}

func (ig *ignoreDir) addChildPath(dir string) *ignoreDir {
	gitIsFile := false
	hasGit := false
	if st, err := os.Stat(rustJoin(dir, ".git")); err == nil {
		hasGit = true
		gitIsFile = st.Mode().IsRegular()
	} else if pathExists(rustJoin(dir, ".jj")) {
		hasGit = true
	}
	child := &ignoreDir{
		parent:         ig,
		dir:            dir,
		absoluteBase:   ig.absoluteBase,
		ignoreMatcher:  createGitignore(dir, dir, []string{".ignore"}),
		gitMatcher:     createGitignore(dir, dir, []string{".gitignore"}),
		excludeMatcher: newGitignoreBuilder(dir),
		hasGit:         hasGit,
	}
	if gitDir, ok := resolveGitCommondir(dir, gitIsFile); ok {
		child.excludeMatcher = createGitignore(dir, gitDir, []string{"info/exclude"})
	}
	return child
}

type ignoreWalker struct {
	global *gitignore
	mu     sync.Mutex
	// cache of absolute-parent matchers keyed by directory (like `compiled`).
	compiled map[string]*ignoreDir
	root     *ignoreDir
}

func newIgnoreWalker() *ignoreWalker {
	return &ignoreWalker{
		global:   buildGlobalGitignore(),
		compiled: map[string]*ignoreDir{},
		root:     &ignoreDir{isAbsoluteParent: true},
	}
}

// addParents mirrors Ignore::add_parents. It returns the chain of absolute
// parent matchers and the canonicalised root ("" when canonicalisation fails,
// i.e. no absolute base).
func (w *ignoreWalker) addParents(path string) (*ignoreDir, string) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return w.root, ""
	}
	absoluteBase, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return w.root, ""
	}
	var parents []string
	p := absoluteBase
	for {
		parent, ok := rustParent(p)
		if !ok {
			break
		}
		parents = append(parents, parent)
		p = parent
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	ig := w.root
	for i := len(parents) - 1; i >= 0; i-- {
		parent := parents[i]
		if prebuilt, ok := w.compiled[parent]; ok {
			ig = prebuilt
			continue
		}
		tmp := ig.addChildPath(parent)
		tmp.isAbsoluteParent = true
		tmp.hasGit = pathExists(rustJoin(parent, ".git")) || pathExists(rustJoin(parent, ".jj"))
		w.compiled[parent] = tmp
		ig = tmp
	}
	return ig, absoluteBase
}

func (w *ignoreWalker) matchedIgnore(ig *ignoreDir, path string, isDir bool) ignoreMatch {
	mIgnore, mGi, mGiExclude := matchNone, matchNone, matchNone
	anyGit := false
	for p := ig; p != nil; p = p.parent {
		if p.hasGit {
			anyGit = true
			break
		}
	}
	sawGit := false
	var lastInWalk *ignoreDir
	p := ig
	for ; p != nil && !p.isAbsoluteParent; p = p.parent {
		lastInWalk = p
		if mIgnore == matchNone {
			mIgnore = p.ignoreMatcher.matched(path, isDir)
		}
		if anyGit && !sawGit && mGi == matchNone {
			mGi = p.gitMatcher.matched(path, isDir)
		}
		if anyGit && !sawGit && mGiExclude == matchNone {
			mGiExclude = p.excludeMatcher.matched(path, isDir)
		}
		sawGit = sawGit || p.hasGit
	}
	if ig.absoluteBase != "" {
		rel := path
		if lastInWalk != nil && lastInWalk.dir != "." {
			withoutDotSlash := stripIfIsPrefix("./", lastInWalk.dir)
			relativeBase := stripIfIsPrefix(withoutDotSlash, path)
			rel = stripIfIsPrefix("/", relativeBase)
		}
		absPath := rustJoin(ig.absoluteBase, rel)
		for ; p != nil; p = p.parent {
			if mIgnore == matchNone {
				mIgnore = p.ignoreMatcher.matched(absPath, isDir)
			}
			if anyGit && !sawGit && mGi == matchNone {
				mGi = p.gitMatcher.matched(absPath, isDir)
			}
			if anyGit && !sawGit && mGiExclude == matchNone {
				mGiExclude = p.excludeMatcher.matched(absPath, isDir)
			}
			sawGit = sawGit || p.hasGit
		}
	}
	mGlobal := matchNone
	if anyGit {
		mGlobal = w.global.matched(path, isDir)
	}
	return mIgnore.or(mGi).or(mGiExclude).or(mGlobal)
}

// matchedDirEntry mirrors Ignore::matched_dir_entry with the "*.php" type
// selection and hidden=true.
func (w *ignoreWalker) matchedDirEntry(ig *ignoreDir, path, name string, isDir bool) ignoreMatch {
	mpath := path
	if p, ok := bytePrefixStrip("./", mpath); ok {
		mpath = p
	}
	whitelisted := matchNone
	m := w.matchedIgnore(ig, mpath, isDir)
	if m == matchIgnore {
		return m
	} else if m == matchWhitelist {
		whitelisted = m
	}
	if !isDir {
		// Types: file name must match "*.php".
		if strings.HasSuffix(name, ".php") {
			whitelisted = matchWhitelist
		} else {
			return matchIgnore
		}
	}
	if whitelisted == matchNone && strings.HasPrefix(name, ".") {
		return matchIgnore
	}
	return whitelisted
}

// walk walks one root path and returns regular files that survive the
// ignore rules, the "*.php" type filter and the entry filter.
func (w *ignoreWalker) walk(root string, filter func(name string) bool) []string {
	if root == "-" {
		return nil
	}
	st, err := os.Stat(root)
	if err != nil {
		return nil
	}
	if !st.IsDir() {
		// Root entries (depth 0) are never skipped.
		if st.Mode().IsRegular() {
			return []string{root}
		}
		return nil
	}
	parents, absoluteBase := w.addParents(root)
	ig := parents.addChildPath(root)
	// The absolute base is per walk root; parent matchers are shared via the
	// cache, so set it on the walk-root layer (children inherit it).
	ig.absoluteBase = absoluteBase
	var out []string
	w.walkDir(ig, root, filter, &out)
	return out
}

func (w *ignoreWalker) walkDir(ig *ignoreDir, dir string, filter func(name string) bool, out *[]string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		name := e.Name()
		path := rustJoin(dir, name)
		isDir := e.Type().IsDir()
		if w.matchedDirEntry(ig, path, name, isDir) == matchIgnore {
			continue
		}
		if !filter(name) {
			continue
		}
		if isDir {
			w.walkDir(ig.addChildPath(path), path, filter, out)
			continue
		}
		if e.Type().IsRegular() {
			*out = append(*out, path)
		}
	}
}

// ---------------------------------------------------------------------------
// Rust path helpers
// ---------------------------------------------------------------------------

func bytePrefixStrip(prefix, path string) (string, bool) {
	if strings.HasPrefix(path, prefix) {
		return path[len(prefix):], true
	}
	return path, false
}

func stripIfIsPrefix(prefix, path string) string {
	p, _ := bytePrefixStrip(prefix, path)
	return p
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func isDirPath(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// rustJoin mirrors Rust `Path::join` on unix (no normalisation).
func rustJoin(base, rel string) string {
	if strings.HasPrefix(rel, "/") || base == "" {
		return rel
	}
	if strings.HasSuffix(base, "/") {
		return base + rel
	}
	return base + "/" + rel
}

// rustParent mirrors Rust `Path::parent` for absolute, canonical paths.
func rustParent(p string) (string, bool) {
	trimmed := strings.TrimRight(p, "/")
	if trimmed == "" {
		return "", false // "/" has no parent
	}
	i := strings.LastIndexByte(trimmed, '/')
	if i < 0 {
		return "", true
	}
	parent := strings.TrimRight(trimmed[:i], "/")
	if parent == "" && strings.HasPrefix(trimmed, "/") {
		return "/", true
	}
	return parent, true
}
