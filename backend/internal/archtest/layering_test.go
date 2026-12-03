package archtest

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const modulePrefix = "tallpine.eu/tallpine/backend/"

// importEdge is one import of a non-test Go file.
type importEdge struct {
	file   string // slash path relative to the scanned root's parent
	pkgDir string // the importing file's directory, slash form
	path   string // the imported package path
}

// importsUnder lists the imports of every non-test Go file below root.
// testdata trees are skipped, like the go tool skips them.
func importsUnder(t *testing.T, root string) []importEdge {
	t.Helper()
	var edges []importEdge
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "testdata" {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, perr := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if perr != nil {
			return perr
		}
		for _, imp := range f.Imports {
			edges = append(edges, importEdge{
				file:   filepath.ToSlash(path),
				pkgDir: filepath.ToSlash(filepath.Dir(path)),
				path:   strings.Trim(imp.Path.Value, `"`),
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return edges
}

// internalPkg reports whether path is internal/<name> or below it.
func internalPkg(path, name string) bool {
	p := modulePrefix + "internal/" + name
	return path == p || strings.HasPrefix(path, p+"/")
}

func isStdlib(path string) bool {
	return !strings.Contains(strings.SplitN(path, "/", 2)[0], ".")
}

// serviceHTTPDViolations: services and review never import httpd; errors go
// through internal/apperr and request facts through internal/requestscope.
func serviceHTTPDViolations(edges []importEdge) []string {
	var bad []string
	for _, e := range edges {
		if internalPkg(e.path, "httpd") {
			bad = append(bad, fmt.Sprintf("%s imports %s; use internal/apperr or internal/requestscope, or move the code to httpd", e.file, e.path))
		}
	}
	return bad
}

// domainAllowed are the only non-domain packages of this module that domain
// may import (identity constants, the ssh config parser and the wire contract).
var domainAllowed = []string{
	modulePrefix + "internal/brand",
	modulePrefix + "internal/sshconfig",
	modulePrefix + "pkg/contract",
}

// domainViolations: domain imports the standard library, itself and
// domainAllowed only.
func domainViolations(edges []importEdge) []string {
	var bad []string
	for _, e := range edges {
		if isStdlib(e.path) || internalPkg(e.path, "domain") {
			continue
		}
		allowed := false
		for _, a := range domainAllowed {
			if e.path == a || strings.HasPrefix(e.path, a+"/") {
				allowed = true
			}
		}
		if !allowed {
			bad = append(bad, fmt.Sprintf("%s imports %s; domain stays pure (allowed: brand, sshconfig, pkg/contract)", e.file, e.path))
		}
	}
	return bad
}

// corePackages are what adapters may not import: the core (session_manager,
// lifecycle) and every layer above it.
var corePackages = []string{"session_manager", "lifecycle", "service", "review", "httpd", "daemon", "cli"}

// adapterCoreViolations: adapters are leaves that implement ports.
func adapterCoreViolations(edges []importEdge) []string {
	var bad []string
	for _, e := range edges {
		for _, c := range corePackages {
			if internalPkg(e.path, c) {
				bad = append(bad, fmt.Sprintf("%s imports %s; adapters implement ports and never import core or the layers above it", e.file, e.path))
			}
		}
	}
	return bad
}

// serviceStoreAllowed tracks the service packages that import the SQLite
// store directly instead of a port (B883 audit §4.2). Entries only leave this
// list: a new importer takes a port wired in daemon instead.
var serviceStoreAllowed = map[string]bool{
	"../service/backlog":       true,
	"../service/chat":          true,
	"../service/cleanup":       true,
	"../service/contextbudget": true,
	"../service/ownermsg":      true,
}

// serviceStoreViolations reports service packages importing storage/sqlite
// that are not on the tracked list, and tracked entries that no longer do.
func serviceStoreViolations(edges []importEdge, allowed map[string]bool) []string {
	var bad []string
	importers := map[string]bool{}
	for _, e := range edges {
		if !internalPkg(e.path, "storage/sqlite") {
			continue
		}
		importers[e.pkgDir] = true
		if !allowed[e.pkgDir] {
			bad = append(bad, fmt.Sprintf("%s imports %s; take a port wired in daemon (only tracked packages may import the store)", e.file, e.path))
		}
	}
	for dir := range allowed {
		if !importers[dir] {
			bad = append(bad, fmt.Sprintf("%s no longer imports storage/sqlite; drop it from serviceStoreAllowed", dir))
		}
	}
	sort.Strings(bad)
	return bad
}

func reportViolations(t *testing.T, bad []string) {
	t.Helper()
	for _, b := range bad {
		t.Error(b)
	}
}

func TestServicesDoNotImportHTTPD(t *testing.T) {
	reportViolations(t, serviceHTTPDViolations(append(importsUnder(t, "../service"), importsUnder(t, "../review")...)))
}

func TestDomainImportsOnlyDomainAndAllowList(t *testing.T) {
	reportViolations(t, domainViolations(importsUnder(t, "../domain")))
}

func TestAdaptersDoNotImportCore(t *testing.T) {
	reportViolations(t, adapterCoreViolations(importsUnder(t, "../adapters")))
}

func TestServiceStoreImportsAreTracked(t *testing.T) {
	reportViolations(t, serviceStoreViolations(importsUnder(t, "../service"), serviceStoreAllowed))
}

// The checks fail on a fixture tree holding one forbidden edge each, so a
// broken scanner cannot pass the real tree vacuously.
func TestLayeringChecksCatchFixtureEdges(t *testing.T) {
	cases := []struct {
		root  string
		check func([]importEdge) []string
	}{
		{"testdata/layering/service", serviceHTTPDViolations},
		{"testdata/layering/domain", domainViolations},
		{"testdata/layering/adapters", adapterCoreViolations},
		{"testdata/layering/store", func(e []importEdge) []string { return serviceStoreViolations(e, map[string]bool{}) }},
	}
	for _, c := range cases {
		edges := importsUnderFixture(t, c.root)
		if len(edges) == 0 {
			t.Fatalf("%s: fixture has no imports", c.root)
		}
		if got := c.check(edges); len(got) != 1 {
			t.Errorf("%s: want 1 violation, got %v", c.root, got)
		}
	}
}

// importsUnderFixture scans a fixture tree; fixtures live under testdata,
// which importsUnder skips when it meets it below its root.
func importsUnderFixture(t *testing.T, root string) []importEdge {
	t.Helper()
	var edges []importEdge
	entries, err := filepath.Glob(filepath.Join(root, "*.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range entries {
		f, perr := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if perr != nil {
			t.Fatal(perr)
		}
		for _, imp := range f.Imports {
			edges = append(edges, importEdge{file: filepath.ToSlash(path), pkgDir: filepath.ToSlash(root), path: strings.Trim(imp.Path.Value, `"`)})
		}
	}
	return edges
}
