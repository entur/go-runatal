package runatal

import (
	"encoding/json/v2"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// mcpkitModules are go-mcpkit and the modules it pulls in (v0.4.0). Only mcptool builds on them (doc/contract.adoc,
// "MCP tools").
var mcpkitModules = []string{
	"github.com/entur/go-mcpkit",
	"github.com/modelcontextprotocol/go-sdk",
	"github.com/google/jsonschema-go",
	"github.com/yosida95/uritemplate/v3",
	"github.com/segmentio/asm",
	"github.com/segmentio/encoding",
	"golang.org/x/oauth2",
	"golang.org/x/sync",
	"golang.org/x/sys",
	"golang.org/x/time",
}

// TestImportGraph asserts that the root and refresh packages depend only on the standard library, this module's
// root package and golang.org/x/text (so no cloud, database, MCP or logging SDK); that mcptool adds go-mcpkit and
// the modules it pulls in, and nothing else; and that go.mod requires nothing beyond those, each pinned. A new
// module, a cloud or logging SDK among them, fails here until it is reviewed.
func TestImportGraph(t *testing.T) {
	for _, tc := range []struct {
		pkg, path string
		modules   []string // modules allowed beyond the standard library, this module and golang.org/x/text
	}{
		{".", "github.com/entur/go-runatal", nil},
		{"./refresh", "github.com/entur/go-runatal/refresh", nil},
		{"./mcptool", "github.com/entur/go-runatal/mcptool", mcpkitModules},
	} {
		out, err := exec.Command("go", "list", "-deps", "-f",
			"{{if not .Standard}}{{.ImportPath}} {{with .Module}}{{.Path}}{{end}}{{end}}", tc.pkg).Output()
		if err != nil {
			t.Fatalf("go list %s: %v", tc.pkg, err)
		}
		deps := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(deps) == 0 || deps[0] == "" {
			t.Fatalf("go list %s listed nothing", tc.pkg)
		}
		for _, d := range deps {
			p, mod, _ := strings.Cut(d, " ")
			switch {
			case p == "github.com/entur/go-runatal", p == tc.path, strings.HasPrefix(p, "golang.org/x/text/"):
			case mod != "github.com/entur/go-runatal" && slices.Contains(tc.modules, mod):
			default:
				t.Errorf("%s depends on %s", tc.pkg, p)
			}
		}
	}
	modJSON, err := exec.Command("go", "mod", "edit", "-json").Output()
	if err != nil {
		t.Fatalf("go mod edit: %v", err)
	}
	var mod struct {
		Require []struct{ Path, Version string }
	}
	if err := json.Unmarshal(modJSON, &mod); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, r := range mod.Require {
		paths = append(paths, r.Path)
		if r.Version == "" || r.Path != "golang.org/x/text" && !slices.Contains(mcpkitModules, r.Path) {
			t.Errorf("go.mod requires %s %q, want only a pinned golang.org/x/text, go-mcpkit and its modules", r.Path, r.Version)
		}
	}
	if !slices.Contains(paths, "golang.org/x/text") || !slices.Contains(paths, "github.com/entur/go-mcpkit") {
		t.Errorf("go.mod requires %v, want golang.org/x/text and github.com/entur/go-mcpkit", paths)
	}
}
