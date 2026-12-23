package extwire

// Personal-todos item reads use todos.read. Item create/edit and the idempotent source command use todos.write;
// destructive, scheduling, delegation and module-admin routes stay full-credential only (#34745).

func init() {
	addRouteScopes(map[string]string{
		"GET /api/v1/modules/personal-todos/items":        ScopeTodosRead,
		"POST /api/v1/modules/personal-todos/items":       ScopeTodosWrite,
		"PATCH /api/v1/modules/personal-todos/items/{id}": ScopeTodosWrite,
		"POST /api/v1/modules/personal-todos/from-source": ScopeTodosWrite,
	})
}
