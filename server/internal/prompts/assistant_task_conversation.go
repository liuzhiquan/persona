package prompts

// RenderTaskConversationContext renders what a task's own conversation is told about its task.
func RenderTaskConversationContext(language, id, title, notes, state string) string {
	return render("assistant/task_conversation_context", struct {
		Language, ID, Title, Notes, State string
	}{language, ContextBody(id), ContextBody(title), ContextBody(notes), state})
}
