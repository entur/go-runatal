package mcptool

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// allowedImports are the direct imports mcptool's own source may use. Any other import fails until it is reviewed
// and added here. The list does not prove what these packages do; TestImportGraph covers which modules they come
// from.
var allowedImports = []string{
	"context",
	"encoding/json",
	"errors",
	"fmt",
	"net/url",
	"reflect",
	"slices",
	"strings",
	"time",
	"unicode",
	"unicode/utf8",
	"github.com/entur/go-mcpkit",
	"github.com/entur/go-mcpkit/output",
	"github.com/entur/go-mcpkit/retrieved",
	"github.com/modelcontextprotocol/go-sdk/mcp",
	"github.com/entur/go-runatal",
}

// TestLibraryRules checks mcptool's own source the way AGENTS.md states the rules for library code: direct imports
// from allowedImports only, no go statement, no time.AfterFunc (its callback runs on a new goroutine), no init and no
// package-level state other than sentinel errors.
func TestLibraryRules(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for _, v := range libraryViolations(t, name, string(src)) {
			t.Error(v)
		}
	}
	if checked == 0 {
		t.Fatal("no source checked")
	}
}

// TestLibraryRulesRefuse feeds the guard sources that break each rule, and one that keeps them.
func TestLibraryRulesRefuse(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string // a substring of each violation, in order
	}{
		{"environment through x/sys", `package p
import "golang.org/x/sys/unix"
func f() { _, _ = unix.Getenv("X") }`, []string{`imports "golang.org/x/sys/unix"`}},
		{"os", `package p
import "os"
func f() { _ = os.Getenv("X") }`, []string{`imports "os"`}},
		{"time.AfterFunc", `package p
import "time"
func f() { time.AfterFunc(time.Second, func() {}) }`, []string{"time.AfterFunc"}},
		{"renamed time.AfterFunc", `package p
import clock "time"
func f() { t := clock.AfterFunc; _ = t }`, []string{"time.AfterFunc"}},
		{"dot import", `package p
import . "time"
func f() { AfterFunc(Second, func() {}) }`, []string{"dot import"}},
		{"go statement", `package p
func f() { go func() {}() }`, []string{"starts a goroutine"}},
		{"init", `package p
func init() {}`, []string{"declares init"}},
		{"package variable", `package p
var x = 1`, []string{"package state"}},
		{"sentinel error", `package p
import "errors"
var errX = errors.New("x")`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := libraryViolations(t, "p.go", tc.src)
			if len(got) != len(tc.want) {
				t.Fatalf("violations = %q, want %d", got, len(tc.want))
			}
			for i, w := range tc.want {
				if !strings.Contains(got[i], w) {
					t.Errorf("violation %q, want it to mention %q", got[i], w)
				}
			}
		})
	}
}

// libraryViolations parses one source file and returns how it breaks the library rules.
func libraryViolations(t testing.TB, name, src string) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	report := func(pos token.Pos, format string, args ...any) {
		out = append(out, fmt.Sprintf("%s %s", fset.Position(pos), fmt.Sprintf(format, args...)))
	}
	timeNames := map[string]bool{}
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(allowedImports, p) {
			report(imp.Pos(), "imports %q, which is not on the reviewed list", p)
			continue
		}
		local := p[strings.LastIndex(p, "/")+1:]
		if imp.Name != nil {
			local = imp.Name.Name
		}
		if local == "." {
			report(imp.Pos(), "dot import of %q", p)
		}
		if p == "time" {
			timeNames[local] = true
		}
	}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil && d.Name.Name == "init" {
				report(d.Pos(), "declares init")
			}
		case *ast.GenDecl:
			if d.Tok == token.VAR {
				for _, spec := range d.Specs {
					if !sentinel(spec.(*ast.ValueSpec)) {
						report(spec.Pos(), "declares package state other than a sentinel error")
					}
				}
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.GoStmt:
			report(n.Pos(), "starts a goroutine")
		case *ast.SelectorExpr:
			if x, ok := n.X.(*ast.Ident); ok && timeNames[x.Name] && n.Sel.Name == "AfterFunc" {
				report(n.Pos(), "uses time.AfterFunc, whose callback runs on a new goroutine")
			}
		}
		return true
	})
	return out
}

// sentinel reports whether v declares errX = errors.New("...") values only.
func sentinel(v *ast.ValueSpec) bool {
	if len(v.Names) != len(v.Values) {
		return false
	}
	for i, name := range v.Names {
		call, ok := v.Values[i].(*ast.CallExpr)
		if !ok || !strings.HasPrefix(name.Name, "err") && !strings.HasPrefix(name.Name, "Err") {
			return false
		}
		fn, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || fn.Sel.Name != "New" || len(call.Args) != 1 {
			return false
		}
		if pkg, ok := fn.X.(*ast.Ident); !ok || pkg.Name != "errors" {
			return false
		}
	}
	return true
}
