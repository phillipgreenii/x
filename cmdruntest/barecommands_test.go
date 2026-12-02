package cmdruntest

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// writeModule writes files (path -> content) under a fresh temp dir and
// returns it. A go.mod is added when files has none.
func writeModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if _, ok := files["go.mod"]; !ok {
		files["go.mod"] = "module example.com/m\n\ngo 1.26\n"
	}
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestBareCommandsPositiveFixture(t *testing.T) {
	found, viol, err := BareCommands("testdata/bare/pos", "cmd/tool")
	if err != nil {
		t.Fatal(err)
	}
	if len(viol) != 0 {
		t.Fatalf("violations: %v", viol)
	}
	wantNames := []string{"darwin-only", "fd", "git", "jq", "lib-tool", "linux-only", "literal-tool", "lookpath-name", "rg", "vi"}
	if !reflect.DeepEqual(found.Names, wantNames) {
		t.Errorf("Names = %v, want %v", found.Names, wantNames)
	}
	if want := []string{"registry"}; !reflect.DeepEqual(found.Configs, want) {
		t.Errorf("Configs = %v, want %v", found.Configs, want)
	}
}

func TestBareCommandsSiblingNotInClosure(t *testing.T) {
	found, _, err := BareCommands("testdata/bare/pos", "cmd/tool")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range found.Names {
		if n == "sibling-only" || n == "integration-only" || n == "test-only" {
			t.Errorf("%q must not be in the found set", n)
		}
	}
	sib, _, err := BareCommands("testdata/bare/pos", "cmd/sibling")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"sibling-only"}; !reflect.DeepEqual(sib.Names, want) {
		t.Errorf("sibling Names = %v, want %v", sib.Names, want)
	}
}

func TestBareCommandsAbsoluteMainDir(t *testing.T) {
	abs, err := filepath.Abs("testdata/bare/pos/cmd/sibling")
	if err != nil {
		t.Fatal(err)
	}
	found, _, err := BareCommands("testdata/bare/pos", abs)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"sibling-only"}; !reflect.DeepEqual(found.Names, want) {
		t.Errorf("Names = %v, want %v", found.Names, want)
	}
}

func TestAssertBareCommandsManifestPositive(t *testing.T) {
	AssertBareCommandsManifest(t, "testdata/bare/pos", "cmd/tool", "testdata/bare/pos/manifest.txt")
}

func TestBareCommandsViolations(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  string // substring of the single violation, with file:line
	}{
		{"unannotated variable name", map[string]string{"main.go": `package main

import "github.com/phillipgreenii/x/cmdrun"

func main() {
	n := "x"
	_ = cmdrun.Call{Name: n}
}
`}, "main.go:7: program is not a string literal"},
		{"unannotated LookPath value", map[string]string{"main.go": `package main

import "os/exec"

var lp = exec.LookPath
`}, "main.go:5: program is not"},
		{"program without reason", map[string]string{"main.go": `package main

import "os/exec"

func main() {
	//cmdrun:program
	_ = exec.Command(flag())
}
func flag() string { return "" }
`}, "main.go:7: //cmdrun:program needs a reason"},
		{"bare without names", map[string]string{"main.go": `package main

import "os/exec"

func main() {
	//cmdrun:bare
	_ = exec.Command(flag())
}
func flag() string { return "" }
`}, "needs at least one program name"},
		{"config without reason", map[string]string{"main.go": `package main

import "os/exec"

func main() {
	//cmdrun:config registry
	_ = exec.Command(flag())
}
func flag() string { return "" }
`}, "needs a class and a reason"},
		{"CommandContext without program", map[string]string{"main.go": `package main

import "os/exec"

func main() { _ = exec.CommandContext(nil) }
`}, "main.go:5: program is not"},
		{"call literal without name", map[string]string{"main.go": `package main

import "github.com/phillipgreenii/x/cmdrun"

func main() { _ = cmdrun.Call{Dir: "d"} }
`}, "main.go:5: program is not"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeModule(t, tc.files)
			_, viol, err := BareCommands(dir, ".")
			if err != nil {
				t.Fatal(err)
			}
			if len(viol) != 1 || !strings.Contains(viol[0].String(), tc.want) {
				t.Fatalf("violations = %v, want one containing %q", viol, tc.want)
			}
		})
	}
}

func TestBareCommandsMissingReplaceDirIsError(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"go.mod":  "module example.com/m\n\ngo 1.26\n\nreplace (\n\texample.com/gone v0.0.0 => ../nowhere // x\n\texample.com/ver => example.com/other v1.0.0\n)\n",
		"main.go": "package main\n\nimport _ \"example.com/gone/pkg\"\n\nfunc main() {}\n",
	})
	if _, _, err := BareCommands(dir, "."); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("err = %v, want a does-not-exist error", err)
	}
}

func TestBareCommandsErrors(t *testing.T) {
	if _, _, err := BareCommands(t.TempDir(), "."); err == nil {
		t.Error("missing go.mod: want error")
	}
	if _, _, err := BareCommands(writeModule(t, map[string]string{"go.mod": "go 1.26\n"}), "."); err == nil {
		t.Error("go.mod without module: want error")
	}
	if _, _, err := BareCommands(writeModule(t, map[string]string{"main.go": "package main\n"}), "nope"); err == nil {
		t.Error("missing main dir: want error")
	}
	if _, _, err := BareCommands(writeModule(t, map[string]string{"main.go": "not go"}), "."); err == nil {
		t.Error("unparsable file: want error")
	}
	if _, _, err := BareCommands(writeModule(t, map[string]string{"main.go": "package main\n\nimport _ \"example.com/m/missing\"\n"}), "."); err == nil {
		t.Error("missing in-module import dir: want error")
	}
}

func TestBareCommandsResolution(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.26\n\nreplace example.com/side => ./side\n\nreplace example.com/rel v1.0.0 => example.com/elsewhere v1.0.0\n",
		"main.go": `package main

import (
	"os/exec"

	exe "os/exec"
	"example.com/m/internal/c"
	"example.com/m/internal/c/testdata"
	"example.com/side"
	"example.com/rel"
	"github.com/phillipgreenii/x/cmdrun"
	"github.com/third/party"
)

func main() {
	_ = exec.Command(c.Prog)
	_ = exe.LookPath("viaalias")
	_ = (exec.Command)
}
`,
		"internal/c/c.go":             "package c\n\nconst Prog = \"cprog\"\n",
		"internal/c/testdata/t.go":    "package testdata\n\nimport \"os/exec\"\n\nvar _ = exec.Command(\"skipped\")\n",
		"internal/c/ignored.go":       "//go:build ignore\n\npackage c\n\nimport \"os/exec\"\n\nvar _ = exec.Command(\"ignored\")\n",
		"internal/c/tagged.go":        "//go:build cgo && !integration\n\npackage c\n\nimport \"os/exec\"\n\nvar _ = exec.Command(\"tagged\")\n",
		"internal/c/_x/u.go":          "package u\n",
		"side/s.go":                   "package side\n\nimport \"os/exec\"\n\nvar _ = exec.Command(\"side\")\n",
		"internal/c/badconstraint.go": "//go:build (\n\npackage c\n",
	})
	// The bad constraint line makes the file unparsable as a constraint; it is
	// kept (treated as active) so it must not break the scan.
	found, viol, err := BareCommands(dir, ".")
	if err != nil {
		t.Fatal(err)
	}
	// (exec.Command) as a parenthesised value is a function-value site.
	if len(viol) != 1 || !strings.Contains(viol[0].String(), "main.go:") {
		t.Fatalf("violations = %v, want exactly the function-value site", viol)
	}
	want := []string{"cprog", "side", "tagged", "viaalias"}
	if !reflect.DeepEqual(found.Names, want) {
		t.Errorf("Names = %v, want %v", found.Names, want)
	}
}

func TestBareCommandsMainModuleIsX(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"go.mod":   "module github.com/phillipgreenii/x\n\ngo 1.26\n",
		"main.go":  "package main\n\nimport _ \"github.com/phillipgreenii/x/sub\"\n",
		"sub/s.go": "package sub\n\nimport \"os/exec\"\n\nvar _ = exec.Command(\"inx\")\n",
	})
	found, _, err := BareCommands(dir, ".")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"inx"}; !reflect.DeepEqual(found.Names, want) {
		t.Errorf("Names = %v, want %v", found.Names, want)
	}
}

// recorder captures failures of the assertion so a negative case can inspect
// them.
type recorder struct {
	testing.TB
	errs  []string
	fatal bool
}

func (r *recorder) Helper() {}
func (r *recorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

func (r *recorder) Fatalf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
	r.fatal = true
	panic(r)
}

func runRecorded(f func(r *recorder)) (r *recorder) {
	r = &recorder{}
	defer func() {
		if p := recover(); p != nil && p != any(r) {
			panic(p)
		}
	}()
	f(r)
	return r
}

func TestAssertBareCommandsManifestNegative(t *testing.T) {
	mod := writeModule(t, map[string]string{"main.go": `package main

import "os/exec"

func main() {
	_ = exec.Command("alpha")
	_ = exec.Command("beta")
}
`})
	manifest := func(content string) string {
		p := filepath.Join(t.TempDir(), "m.txt")
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	tests := []struct {
		name     string
		manifest string
		want     []string
	}{
		{"missing name", "alpha caller\n", []string{`missing entry for "beta"`}},
		{"stale name", "alpha caller\nbeta caller\ngamma system\n", []string{`stale entry "gamma"`}},
		{"missing config class", "alpha caller\nbeta caller\n@x config\n", []string{`stale entry "@x"`}},
		{"malformed line", "alpha caller\nbeta caller\nwhat\nbad nope\n@c caller\n", []string{"line 3", "line 4", "line 5"}},
		{"extra whitespace and notes ok except mismatch", "  alpha   wrapper # n\n\n# c\n", []string{`missing entry for "beta"`}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := runRecorded(func(r *recorder) { AssertBareCommandsManifest(r, mod, ".", manifest(tc.manifest)) })
			joined := strings.Join(r.errs, "\n")
			if len(r.errs) == 0 {
				t.Fatal("assertion passed, want failure")
			}
			for _, w := range tc.want {
				if !strings.Contains(joined, w) {
					t.Errorf("failures %q lack %q", joined, w)
				}
			}
		})
	}

	t.Run("missing manifest file", func(t *testing.T) {
		r := runRecorded(func(r *recorder) { AssertBareCommandsManifest(r, mod, ".", filepath.Join(t.TempDir(), "none.txt")) })
		if !r.fatal {
			t.Error("want Fatalf")
		}
	})
	t.Run("scanner error", func(t *testing.T) {
		r := runRecorded(func(r *recorder) { AssertBareCommandsManifest(r, mod, "nope", manifest("")) })
		if !r.fatal {
			t.Error("want Fatalf")
		}
	})
	t.Run("violation reported", func(t *testing.T) {
		bad := writeModule(t, map[string]string{"main.go": "package main\n\nimport \"os/exec\"\n\nvar lp = exec.LookPath\n"})
		r := runRecorded(func(r *recorder) { AssertBareCommandsManifest(r, bad, ".", manifest("")) })
		if len(r.errs) != 1 || !strings.Contains(r.errs[0], "main.go:5") {
			t.Errorf("errs = %v", r.errs)
		}
	})
}
