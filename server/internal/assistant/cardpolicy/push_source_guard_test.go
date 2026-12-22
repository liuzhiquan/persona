package cardpolicy_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAllAssistantPushesTagCardSource guards every non-test push/deliver call site in internal/assistant and in the
// models, views, schedule, urgentcall and memorymerge components (internal/assistant/<component>, which push through
// their Host, #23574, #23800, #23799, #28063; memorymerge's Host has platform.Base's Push, #7891) so no new untagged
// owner push can quietly slip into card ledger category 0.
func TestAllAssistantPushesTagCardSource(t *testing.T) {
	fset := token.NewFileSet()
	for _, dir := range []string{"..", filepath.Join("..", "models"), filepath.Join("..", "views"), filepath.Join("..", "schedule"), filepath.Join("..", "urgentcall"), filepath.Join("..", "memorymerge")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".go") && !strings.HasSuffix(entry.Name(), "_test.go") {
				checkPushesTagCardSource(t, fset, filepath.Join(dir, entry.Name()))
			}
		}
	}
}

// checkPushesTagCardSource is TestAllAssistantPushesTagCardSource on one file.
func checkPushesTagCardSource(t *testing.T, fset *token.FileSet, name string) {
	t.Helper()
	f, err := parser.ParseFile(fset, name, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pos := fset.Position(call.Pos())
		switch sel.Sel.Name {
		case "push", "pushResult", "Push":
			// Service.push(ctx, n) / pushResult(ctx, n) and a component's c.host.Push(ctx, n) always take 2
			// arguments (excluding Service.push itself in service.go, the platform.Base forwarder Push in
			// platform_host.go that hands on its caller's ctx, unrelated 1-arg helpers like r.push(kind), and a
			// Push that is no Host's, heap.Push).
			if base := filepath.Base(name); base == "service.go" || base == "platform_host.go" || len(call.Args) != 2 ||
				sel.Sel.Name == "Push" && !isHostExpr(sel.X) {
				return true
			}
			if !isWithCardExpr(call.Args[0]) {
				t.Errorf("%s:%d: %s call must tag its ledger source with withCard(ctx, ...)", name, pos.Line, sel.Sel.Name)
			}
		case "deliver":
			// Service.deliver is allowed only for NotifyDone (which deliverCard maps to agent_done).
			if len(call.Args) == 0 || !isNotifyDoneExpr(call.Args[0]) {
				t.Errorf("%s:%d: deliver call must use deliverCard(source, ...) unless Notification.Kind is assistantwire.NotifyDone", name, pos.Line)
			}
		}
		return true
	})
}

// isHostExpr says whether expr is a component's Host: c.host.
func isHostExpr(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "host"
}

func isWithCardExpr(expr ast.Expr) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	id, ok := call.Fun.(*ast.Ident)
	return ok && id.Name == "withCard"
}

func isNotifyDoneExpr(expr ast.Expr) bool {
	lit, ok := expr.(*ast.CompositeLit)
	if !ok {
		return false
	}
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		k, ok := kv.Key.(*ast.Ident)
		if !ok || k.Name != "Kind" {
			continue
		}
		sel, ok := kv.Value.(*ast.SelectorExpr)
		if ok && sel.Sel.Name == "NotifyDone" {
			return true
		}
	}
	return false
}
