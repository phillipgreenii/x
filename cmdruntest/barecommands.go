package cmdruntest

import (
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	xModulePath    = "github.com/phillipgreenii/x"
	execImportPath = "os/exec"
	annotPrefix    = "//cmdrun:"
)

// Found is the set of programs a main package runs by bare name, as derived
// from code by BareCommands. Both slices are sorted and free of duplicates.
type Found struct {
	// Names are the bare program names (no "/").
	Names []string
	// Configs are the classes of //cmdrun:config sites; the manifest states
	// each as an "@<class> config" line.
	Configs []string
}

// Violation is a site the scanner cannot classify, or an annotation that is
// malformed.
type Violation struct {
	File string
	Line int
	Msg  string
}

// String reports the violation as "file:line: message".
func (v Violation) String() string { return fmt.Sprintf("%s:%d: %s", v.File, v.Line, v.Msg) }

// BareCommands derives the set of programs run by bare name from the non-test
// import closure of the main package at mainPkgDir. mainPkgDir is a directory
// relative to moduleRoot (for example "cmd/pg-desk") or an absolute path;
// moduleRoot is the directory holding the main module's go.mod.
//
// An import is walked when its path starts with the main module's path, or
// with the left side of a local `replace <path> => ../<dir>` line of the main
// module's go.mod. Standard-library, third-party and x imports are not
// walked, and a resolved directory that does not exist is an error. Every
// non-test .go file is read whatever its GOOS/GOARCH suffix or build tags,
// except a file whose //go:build expression is false with the tags
// "integration" and "ignore" false and every other tag true.
//
// Sites are every cmdrun.Call literal (also through a type alias), every call
// of exec.Command, exec.CommandContext and exec.LookPath, and every use of
// those three as a function value. A site names its program by a string
// literal, a string const of a walked package, or an annotation on its line or
// the line above:
//
//	//cmdrun:bare <name>...
//	//cmdrun:program <reason>
//	//cmdrun:config <class> <reason>
//
// A name containing "/" is not bare and contributes nothing; program
// contributes nothing; config contributes its class. Anything else is
// returned as a Violation.
func BareCommands(moduleRoot, mainPkgDir string) (Found, []Violation, error) {
	s := &scanner{
		root:   moduleRoot,
		fset:   token.NewFileSet(),
		byDir:  map[string]*pkg{},
		names:  map[string]bool{},
		config: map[string]bool{},
	}
	if err := s.readGoMod(); err != nil {
		return Found{}, nil, err
	}
	dir := mainPkgDir
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(moduleRoot, dir)
	}
	if err := s.load(dir); err != nil {
		return Found{}, nil, err
	}
	for _, d := range s.order {
		s.scan(s.byDir[d])
	}
	sort.Slice(s.viol, func(i, j int) bool {
		a, b := s.viol[i], s.viol[j]
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
	return Found{Names: sortedKeys(s.names), Configs: sortedKeys(s.config)}, s.viol, nil
}

// AssertBareCommandsManifest fails t when the set BareCommands finds for the
// main package at mainPkgDir (see BareCommands for the argument forms) differs
// from the manifest at manifestPath, or when BareCommands reports a violation.
// The manifest has one entry per line:
//
//	<name> <wrapper|caller|system> [# note]
//	@<class> config [# note]
//
// Blank lines and lines starting with "#" are ignored. The comparison is over
// names and @<class> entries; the wrapper|caller|system word and the note are
// the package's declaration about who supplies a name and are not compared.
func AssertBareCommandsManifest(t testing.TB, moduleRoot, mainPkgDir, manifestPath string) {
	t.Helper()
	found, viol, err := BareCommands(moduleRoot, mainPkgDir)
	if err != nil {
		t.Fatalf("AssertBareCommandsManifest: %v", err)
	}
	for _, v := range viol {
		t.Errorf("%s", v)
	}
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("AssertBareCommandsManifest: %v", err)
	}
	want, problems := parseManifest(string(data))
	for _, p := range problems {
		t.Errorf("%s: %s", manifestPath, p)
	}
	got := map[string]bool{}
	for _, n := range found.Names {
		got[n] = true
	}
	for _, c := range found.Configs {
		got["@"+c] = true
	}
	for _, k := range sortedKeys(got) {
		if !want[k] {
			t.Errorf("%s: missing entry for %q (the code runs it)", manifestPath, k)
		}
	}
	for _, k := range sortedKeys(want) {
		if !got[k] {
			t.Errorf("%s: stale entry %q (no code runs it)", manifestPath, k)
		}
	}
}

func parseManifest(text string) (map[string]bool, []string) {
	set := map[string]bool{}
	var problems []string
	for i, line := range strings.Split(text, "\n") {
		if before, _, ok := strings.Cut(line, "#"); ok {
			line = before
		}
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) != 2 {
			problems = append(problems, fmt.Sprintf("line %d: want \"<name> <wrapper|caller|system>\" or \"@<class> config\"", i+1))
			continue
		}
		switch {
		case strings.HasPrefix(f[0], "@") && len(f[0]) > 1 && f[1] == "config":
		case !strings.HasPrefix(f[0], "@") && (f[1] == "wrapper" || f[1] == "caller" || f[1] == "system"):
		default:
			problems = append(problems, fmt.Sprintf("line %d: invalid entry %q", i+1, strings.TrimSpace(line)))
			continue
		}
		set[f[0]] = true
	}
	return set, problems
}

type fileInfo struct {
	path    string
	ast     *ast.File
	imports map[string]string // local name -> import path
}

type pkg struct {
	dir    string
	files  []*fileInfo
	consts map[string]string
	alias  map[string]bool // names aliasing cmdrun.Call
}

type scanner struct {
	root    string
	fset    *token.FileSet
	modPath string
	repl    map[string]string // replaced module path -> directory
	byDir   map[string]*pkg
	order   []string
	names   map[string]bool
	config  map[string]bool
	viol    []Violation
}

func (s *scanner) readGoMod() error {
	data, err := os.ReadFile(filepath.Join(s.root, "go.mod"))
	if err != nil {
		return fmt.Errorf("read go.mod: %w", err)
	}
	s.repl = map[string]string{}
	inReplace := false
	for _, line := range strings.Split(string(data), "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "module "):
			s.modPath = strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "module ")), `"`)
			continue
		case line == "replace (":
			inReplace = true
			continue
		case inReplace && line == ")":
			inReplace = false
			continue
		case strings.HasPrefix(line, "replace "):
			line = strings.TrimSpace(strings.TrimPrefix(line, "replace "))
		case !inReplace:
			continue
		}
		left, right, ok := strings.Cut(line, "=>")
		if !ok {
			continue
		}
		lf, rf := strings.Fields(left), strings.Fields(right)
		if len(lf) == 0 || len(rf) == 0 {
			continue
		}
		target := rf[0]
		if !strings.HasPrefix(target, ".") && !filepath.IsAbs(target) {
			continue
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(s.root, target)
		}
		s.repl[lf[0]] = target
	}
	if s.modPath == "" {
		return fmt.Errorf("go.mod under %s has no module line", s.root)
	}
	return nil
}

// resolve maps an import path to a directory to walk; ok is false when the
// import is not walked.
func (s *scanner) resolve(p string) (dir string, ok bool, err error) {
	under := func(prefix string) (string, bool) {
		if p == prefix {
			return "", true
		}
		return strings.CutPrefix(p, prefix+"/")
	}
	if _, isX := under(xModulePath); isX {
		if _, isMain := under(s.modPath); !isMain && s.modPath != xModulePath {
			return "", false, nil
		}
	}
	best, bestRest, bestBase := "", "", ""
	consider := func(prefix, base string) {
		if rest, ok := under(prefix); ok && len(prefix) > len(best) {
			best, bestRest, bestBase = prefix, rest, base
		}
	}
	consider(s.modPath, s.root)
	for path, d := range s.repl {
		consider(path, d)
	}
	if best == "" {
		return "", false, nil
	}
	for _, seg := range strings.Split(bestRest, "/") {
		if seg == "testdata" || seg == "vendor" || strings.HasPrefix(seg, ".") || strings.HasPrefix(seg, "_") {
			return "", false, nil
		}
	}
	dir = filepath.Join(bestBase, filepath.FromSlash(bestRest))
	if st, statErr := os.Stat(dir); statErr != nil || !st.IsDir() {
		return "", false, fmt.Errorf("import %q resolves to %s, which does not exist", p, dir)
	}
	return dir, true, nil
}

func (s *scanner) load(dir string) error {
	dir = filepath.Clean(dir)
	if _, done := s.byDir[dir]; done {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read package dir: %w", err)
	}
	p := &pkg{dir: dir, consts: map[string]string{}, alias: map[string]bool{}}
	s.byDir[dir] = p
	s.order = append(s.order, dir)
	var imports []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		path := filepath.Join(dir, name)
		f, err := parser.ParseFile(s.fset, path, nil, parser.ParseComments)
		if err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		if !buildActive(f) {
			continue
		}
		fi := &fileInfo{path: path, ast: f, imports: map[string]string{}}
		for _, imp := range f.Imports {
			ip, _ := strconv.Unquote(imp.Path.Value)
			local := ip[strings.LastIndex(ip, "/")+1:]
			if imp.Name != nil {
				local = imp.Name.Name
			}
			fi.imports[local] = ip
			imports = append(imports, ip)
		}
		p.files = append(p.files, fi)
		collectDecls(fi, p)
	}
	for _, ip := range imports {
		d, ok, err := s.resolve(ip)
		if err != nil {
			return err
		}
		if ok {
			if err := s.load(d); err != nil {
				return err
			}
		}
	}
	return nil
}

// buildActive reports whether the file's //go:build line (if any) holds with
// "integration" and "ignore" false and every other tag true.
func buildActive(f *ast.File) bool {
	for _, cg := range f.Comments {
		if cg.End() >= f.Package {
			break
		}
		for _, c := range cg.List {
			if !constraint.IsGoBuild(c.Text) {
				continue
			}
			expr, err := constraint.Parse(c.Text)
			if err != nil {
				return true
			}
			return expr.Eval(func(tag string) bool { return tag != "integration" && tag != "ignore" })
		}
	}
	return true
}

func collectDecls(fi *fileInfo, p *pkg) {
	cmdrunLocal := fi.localFor(cmdrunImportPath)
	ast.Inspect(fi.ast, func(n ast.Node) bool {
		switch d := n.(type) {
		case *ast.ValueSpec:
			for i, id := range d.Names {
				if i >= len(d.Values) {
					break
				}
				if bl, ok := d.Values[i].(*ast.BasicLit); ok && bl.Kind == token.STRING {
					if v, err := strconv.Unquote(bl.Value); err == nil {
						p.consts[id.Name] = v
					}
				}
			}
		case *ast.TypeSpec:
			if d.Assign.IsValid() && cmdrunLocal != "" && isCallType(d.Type, cmdrunLocal) {
				p.alias[d.Name.Name] = true
			}
		}
		return true
	})
}

func (fi *fileInfo) localFor(importPath string) string {
	for local, ip := range fi.imports {
		if ip == importPath {
			return local
		}
	}
	return ""
}

type annot struct {
	kind, rest string
}

func (s *scanner) violate(pos token.Pos, format string, args ...any) {
	p := s.fset.Position(pos)
	s.viol = append(s.viol, Violation{File: p.Filename, Line: p.Line, Msg: fmt.Sprintf(format, args...)})
}

func (s *scanner) scan(p *pkg) {
	for _, fi := range p.files {
		s.scanFile(p, fi)
	}
}

func (s *scanner) scanFile(p *pkg, fi *fileInfo) {
	cmdrunLocal := fi.localFor(cmdrunImportPath)
	execLocal := map[string]bool{}
	for local, ip := range fi.imports {
		if ip == execImportPath {
			execLocal[local] = true
		}
	}
	annots := map[int][]annot{}
	for _, cg := range fi.ast.Comments {
		for _, c := range cg.List {
			rest, ok := strings.CutPrefix(c.Text, annotPrefix)
			if !ok {
				continue
			}
			kind, args := rest, ""
			if i := strings.IndexAny(rest, " \t"); i >= 0 {
				kind, args = rest[:i], rest[i+1:]
			}
			annots[s.fset.Position(c.End()).Line] = append(annots[s.fset.Position(c.End()).Line], annot{kind, strings.TrimSpace(args)})
		}
	}
	callFuns := map[*ast.SelectorExpr]bool{}
	ast.Inspect(fi.ast, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CompositeLit:
			if cmdrunLocal == "" && len(p.alias) == 0 {
				return true
			}
			if !isCallType(x.Type, cmdrunLocal) && !isAliasType(x.Type, p.alias) {
				return true
			}
			s.site(p, fi, annots, x.Pos(), callName(x))
		case *ast.CallExpr:
			if sel, name, ok := execSel(x.Fun, execLocal); ok {
				callFuns[sel] = true
				idx := 0
				if name == "CommandContext" {
					idx = 1
				}
				var arg ast.Expr
				if idx < len(x.Args) {
					arg = x.Args[idx]
				}
				s.site(p, fi, annots, x.Pos(), arg)
			}
		case *ast.SelectorExpr:
			if _, _, ok := execSel(x, execLocal); ok && !callFuns[x] {
				s.site(p, fi, annots, x.Pos(), nil)
			}
		}
		return true
	})
}

func execSel(e ast.Expr, execLocal map[string]bool) (*ast.SelectorExpr, string, bool) {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return nil, "", false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok || !execLocal[id.Name] {
		return nil, "", false
	}
	switch sel.Sel.Name {
	case "Command", "CommandContext", "LookPath":
		return sel, sel.Sel.Name, true
	}
	return nil, "", false
}

func isAliasType(e ast.Expr, alias map[string]bool) bool {
	id, ok := e.(*ast.Ident)
	return ok && alias[id.Name]
}

// callName returns the expression giving the program of a cmdrun.Call
// literal: its Name field, or its first element when unkeyed. Nil if absent.
func callName(lit *ast.CompositeLit) ast.Expr {
	for i, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			if i == 0 {
				return el
			}
			continue
		}
		if id, ok := kv.Key.(*ast.Ident); ok && id.Name == "Name" {
			return kv.Value
		}
	}
	return nil
}

// site classifies one site: an annotation on its line or the line above wins;
// otherwise expr must be a string literal or a string const of a walked
// package.
func (s *scanner) site(p *pkg, fi *fileInfo, annots map[int][]annot, pos token.Pos, expr ast.Expr) {
	line := s.fset.Position(pos).Line
	as := append(append([]annot{}, annots[line-1]...), annots[line]...)
	handled := false
	for _, a := range as {
		switch a.kind {
		case "bare":
			handled = true
			names := strings.Fields(a.rest)
			if len(names) == 0 {
				s.violate(pos, "//cmdrun:bare needs at least one program name")
			}
			for _, n := range names {
				s.addName(n)
			}
		case "program":
			handled = true
			if a.rest == "" {
				s.violate(pos, "//cmdrun:program needs a reason")
			}
		case "config":
			handled = true
			f := strings.Fields(a.rest)
			if len(f) < 2 {
				s.violate(pos, "//cmdrun:config needs a class and a reason")
				continue
			}
			s.config[f[0]] = true
		}
	}
	if handled {
		return
	}
	if v, ok := s.constString(p, fi, expr); ok {
		s.addName(v)
		return
	}
	s.violate(pos, "program is not a string literal or const; annotate with //cmdrun:bare <name>..., //cmdrun:program <reason> or //cmdrun:config <class> <reason>")
}

func (s *scanner) addName(n string) {
	if n != "" && !strings.Contains(n, "/") {
		s.names[n] = true
	}
}

func (s *scanner) constString(p *pkg, fi *fileInfo, e ast.Expr) (string, bool) {
	switch x := e.(type) {
	case *ast.ParenExpr:
		return s.constString(p, fi, x.X)
	case *ast.BasicLit:
		if x.Kind != token.STRING {
			return "", false
		}
		v, err := strconv.Unquote(x.Value)
		return v, err == nil
	case *ast.Ident:
		v, ok := p.consts[x.Name]
		return v, ok
	case *ast.SelectorExpr:
		id, ok := x.X.(*ast.Ident)
		if !ok {
			return "", false
		}
		ip, ok := fi.imports[id.Name]
		if !ok {
			return "", false
		}
		d, ok, err := s.resolve(ip)
		if err != nil || !ok {
			return "", false
		}
		other := s.byDir[filepath.Clean(d)]
		if other == nil {
			return "", false
		}
		v, ok := other.consts[x.Sel.Name]
		return v, ok
	}
	return "", false
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
