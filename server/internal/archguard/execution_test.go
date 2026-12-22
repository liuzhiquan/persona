package archguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/archguard/wirecount"
)

func executionDomain(pkg string) bool {
	return slices.ContainsFunc(executionDomains, func(root string) bool { return under(pkg, root) })
}

func localExecutor(pkg string) bool {
	return slices.ContainsFunc(localExecutors, func(root string) bool { return under(pkg, root) })
}

// taskWorkspaceLocalExecutor is the original scope of the typed-payload ratchet.
// Other local executors have separate legacy allowances and must not be pulled in.
func taskWorkspaceLocalExecutor(pkg string) bool {
	return under(pkg, "internal/taskworkspace/local") || under(pkg, "internal/node/taskworkspace/local")
}

// Inspect the local import graph across build tags and platforms. Domain tests
// must stand alone too. Tests of unrelated dependencies do not enter the graph.
func executionImportProblems(files []goFile) []string {
	imports := make(map[string][]string)
	var roots []string
	rootSeen := make(map[string]bool)
	for _, f := range files {
		if executionDomain(f.pkg) || localExecutor(f.pkg) {
			// A package has one goFile per source file, but it is one traversal root.
			if !rootSeen[f.pkg] {
				rootSeen[f.pkg] = true
				roots = append(roots, f.pkg)
			}
		} else if f.test {
			continue
		}
		for _, imp := range f.imports {
			if dep, ok := strings.CutPrefix(imp, modulePath); ok {
				imports[f.pkg] = append(imports[f.pkg], dep)
			}
		}
	}

	forbidden := slices.Concat([]string{"internal/node", "internal/nodecmd"}, hubPart, managerPart)
	var problems []string
	for _, root := range roots {
		// Each root gets its own visited set. A shared dependency must be checked from
		// every root: skipping a subtree because another root reached it first makes
		// the reported paths depend on file order.
		seen := make(map[string]bool)
		var visit func(string, string)
		visit = func(pkg, path string) {
			if seen[pkg] {
				return
			}
			seen[pkg] = true
			for _, dep := range imports[pkg] {
				next := path + " -> " + dep
				if slices.ContainsFunc(forbidden, func(part string) bool {
					if !under(dep, part) {
						return false
					}
					// Registered execution domains and local executors are device-plane
					// homes below internal/node, not the node composition root. In
					// particular, agentexec and sessionexec may depend on hooks. Every
					// other node subtree and all nodecmd/hub/manager packages stay forbidden.
					return part != "internal/node" || (!executionDomain(dep) && !localExecutor(dep))
				}) {
					problems = append(problems, next)
					continue
				}
				visit(dep, next)
			}
		}
		visit(root, root)
	}
	return problems
}

func TestExecutionDomainsDoNotImportNode(t *testing.T) {
	for _, path := range executionImportProblems(serverGoFiles(t)) {
		t.Errorf("execution domain imports a node or management package: %s; depend on contracts and inject implementations from nodecmd", path)
	}
}

// Registered execution-domain homes and local executors may depend on one another
// inside internal/node, including from the legacy execution roots. The exemption is
// path-aware and does not cover ordinary node domains or the node root.
func TestExecutionAllowsRegisteredNodeHomes(t *testing.T) {
	cases := map[string][]goFile{
		"sessionexec to hooks": {
			{pkg: "internal/sessionexec", imports: []string{modulePath + "internal/node/hooks"}},
		},
		"agentexec to hookwire": {
			{pkg: "internal/agentexec", imports: []string{modulePath + "internal/node/hooks/hookwire"}},
		},
		"execpolicy own subtree": {
			{pkg: "internal/node/execpolicy", test: true, imports: []string{modulePath + "internal/node/execpolicy"}},
			{pkg: "internal/node/execpolicy", imports: []string{modulePath + "internal/node/execpolicy/rules"}},
		},
		"taskworkspace local own subtree": {
			{pkg: "internal/node/taskworkspace/local", test: true, imports: []string{modulePath + "internal/node/taskworkspace/local"}},
			{pkg: "internal/node/taskworkspace/local", imports: []string{modulePath + "internal/node/taskworkspace/local/managedworkspace"}},
		},
		"execpolicy to shared taskworkspace local": {
			{pkg: "internal/node/execpolicy", imports: []string{modulePath + "internal/node/taskworkspace/local"}},
		},
		"agentexec to local preview executor": {
			{pkg: "internal/agentexec", imports: []string{modulePath + "internal/node/preview/local"}},
		},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			if got := executionImportProblems(files); len(got) != 0 {
				t.Fatalf("registered node-home imports = %v, want none", got)
			}
		})
	}

	for _, dep := range []string{
		"internal/node",
		"internal/node/nodekit",
		"internal/node/secgate",
		"internal/node/larkgate",       // ordinary node policy domain, not a strict execution home
		"internal/node/workspace",      // ordinary node domain
		"internal/node/taskworkspace",  // the contract parent, not the registered local executor
		"internal/node/agentexecutive", // segment look-alike of an execution home
		"internal/nodecmd/localrpc",
		"internal/hub",
		"internal/assistant",
	} {
		got := executionImportProblems([]goFile{{pkg: "internal/sessionexec", imports: []string{modulePath + dep}}})
		want := []string{"internal/sessionexec -> " + dep}
		if !slices.Equal(got, want) {
			t.Errorf("forbidden import %s problems = %v, want %v", dep, got, want)
		}
	}
}

// A shared dependency is traversed once per root, so the result is independent of
// file order and each root reports the forbidden edge through its own path.
func TestExecutionSharedDependenciesCheckedForEveryRoot(t *testing.T) {
	shared := "internal/bridge"
	files := []goFile{
		{pkg: "internal/agentexec", imports: []string{modulePath + shared}},
		{pkg: "internal/sessionexec", imports: []string{modulePath + shared}},
		{pkg: shared, imports: []string{modulePath + "internal/node/nodekit"}},
	}
	want := []string{
		"internal/agentexec -> internal/bridge -> internal/node/nodekit",
		"internal/sessionexec -> internal/bridge -> internal/node/nodekit",
	}
	for _, ordered := range [][]goFile{files, {files[2], files[1], files[0]}} {
		got := executionImportProblems(ordered)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("shared-dependency problems = %v, want %v", got, want)
		}
	}
}

// A legacy domain keeps its pre-W10 cross-domain edges when the dependency's new
// home moves under internal/node; the node prefix alone must not make that edge illegal.
func TestExecutionLegacyDomainAllowsMovedExecutionHome(t *testing.T) {
	files := []goFile{{
		pkg:     "internal/agentexec/modelswitch",
		imports: []string{modulePath + "internal/node/agentexec/claude"},
	}}
	if got := executionImportProblems(files); len(got) != 0 {
		t.Fatalf("legacy domain to moved node home = %v, want none", got)
	}
}

// The visited set belongs to one root: two execution homes that share a package
// must each report the package's forbidden node dependency.
func TestExecutionVisitedSetIsPerRoot(t *testing.T) {
	const shared = "internal/shared"
	files := []goFile{
		{pkg: "internal/node/execpolicy", imports: []string{modulePath + shared}},
		{pkg: "internal/node/sessionexec", imports: []string{modulePath + shared}},
		{pkg: shared, imports: []string{modulePath + "internal/node/nodekit"}},
	}
	got := executionImportProblems(files)
	want := []string{
		"internal/node/execpolicy -> " + shared + " -> internal/node/nodekit",
		"internal/node/sessionexec -> " + shared + " -> internal/node/nodekit",
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("problems = %v, want %v", got, want)
	}
}

// Check signatures, aliases and literals as well as the contract fields counted
// by the wire ratchet, including in adapter subpackages.
func executionUntypedMaps(file *ast.File) []token.Pos {
	var positions []token.Pos
	for m := range ast.Preorder(file) {
		if typ, ok := m.(*ast.MapType); ok && wirecount.IsMapAny(typ) {
			positions = append(positions, typ.Pos())
		}
	}
	return positions
}

func TestExecutionDomainsKeepPayloadsTyped(t *testing.T) {
	for _, f := range serverGoFiles(t) {
		if f.test || !(executionDomain(f.pkg) || taskWorkspaceLocalExecutor(f.pkg)) {
			continue
		}
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, filepath.Join(serverDir, f.pkg, f.name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, pos := range executionUntypedMaps(file) {
			t.Errorf("%s: use a typed execution payload or an existing protocol type instead of an untyped map", set.Position(pos))
		}
	}
}
