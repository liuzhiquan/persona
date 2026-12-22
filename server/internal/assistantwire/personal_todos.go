package assistantwire

// PersonalTodosPath is the module's manager-local route prefix.
const PersonalTodosPath = "/api/v1/modules/personal-todos"

// PersonalTodoFromSourcePath is the idempotent source-command path used by extension confirmation cards.
const PersonalTodoFromSourcePath = PersonalTodosPath + "/from-source"

const RoutePersonalTodoFromSource = "POST " + PersonalTodoFromSourcePath

func init() {
	Routes = append(Routes,
		RoutePersonalTodoFromSource,
		"GET "+PersonalTodosPath+"/items",
		"POST "+PersonalTodosPath+"/items",
		"GET "+PersonalTodosPath+"/items/{id}",
		"PATCH "+PersonalTodosPath+"/items/{id}",
		"DELETE "+PersonalTodosPath+"/items/{id}",
		"PUT "+PersonalTodosPath+"/items/{id}/someday",
		"DELETE "+PersonalTodosPath+"/items/{id}/someday",
		"PUT "+PersonalTodosPath+"/items/{id}/restored",
		"POST "+PersonalTodosPath+"/items/{id}/delegate",
		"GET "+PersonalTodosPath+"/items/{id}/handoff",
		"POST "+PersonalTodosPath+"/items/{id}/handoff",
		"GET "+PersonalTodosPath+"/calendar",
		"POST "+PersonalTodosPath+"/import/reminders",
	)
}
