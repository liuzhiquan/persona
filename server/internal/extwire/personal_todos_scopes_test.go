package extwire

import "testing"

// Personal-todos item creation/edit and the source-idempotent command are open to a scoped extension's todos.write;
// destructive, scheduling, restore and module-admin routes stay owner-only.
func TestPersonalTodoWriteScopes(t *testing.T) {
	t.Parallel()
	items := "/api/v1/modules/personal-todos/items"
	want := map[string]string{
		"GET " + items:             ScopeTodosRead,
		"POST " + items:            ScopeTodosWrite,
		"PATCH " + items + "/{id}": ScopeTodosWrite,
		"POST /api/v1/modules/personal-todos/from-source": ScopeTodosWrite,
	}
	for route, scope := range want {
		if got := RouteScopes[route]; got != scope {
			t.Errorf("%s scope = %q, want %q", route, got, scope)
		}
	}
	for _, route := range []string{
		"DELETE " + items + "/{id}",
		"PUT " + items + "/{id}/someday",
		"DELETE " + items + "/{id}/someday",
		"PUT " + items + "/{id}/restored",
	} {
		if scope := RouteScopes[route]; scope != "" {
			t.Errorf("%s unexpectedly opens to extension scope %q", route, scope)
		}
	}
}
