package assistant

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/modelhttp"
)

type modelSourceKey struct{}

func (s *Service) startModelSource(ctx context.Context, p StartParams, main bool) modelhttp.Source {
	if source, ok := ctx.Value(modelSourceKey{}).(modelhttp.Source); ok {
		return source.Safe()
	}
	return models.StartModelSource(main, p.Origin, p.OriginRef, p.Purpose, func(ref string) string {
		if task, ok := s.schedule().ScheduledTask(ctx, ref); ok {
			return task.TodoID
		}
		return ""
	})
}

// conversationModelSource uses manager records, never the message body or launcher name.
func (s *Service) conversationModelSource(ctx context.Context, machine, id string) modelhttp.Source {
	cfg := s.settings(ctx)
	source := modelhttp.Source{Role: "main", Session: id}
	if id == "" {
		return source
	}
	switch {
	case id == cfg.Main && machine == cfg.mainRouteMachine():
		return source
	case s.supervisionRoleOf(ctx, id).IsLeader() && s.sameMachine(machine, s.directionMachine(ctx, cfg, id)):
		source.Role = "leader"
		return source
	case s.isBackgroundCallerOn(ctx, machine, id):
		source.Role = "background"
		return source
	}
	s.origins.mu.Lock()
	var origin, ref string
	originsKnown := s.originsLocked(ctx)
	if originsKnown {
		if o := s.origins.m[id]; o != nil && (o.MachineID == "" || o.MachineID == machine) {
			origin, ref = o.Origin, o.Ref
		}
	}
	s.origins.mu.Unlock()
	c, ok := s.session(ctx, machine, id)
	return models.ClassifyConversationSource(id, originsKnown, origin, ref, func(r string) string {
		if task, ok := s.schedule().ScheduledTask(ctx, r); ok {
			return task.TodoID
		}
		return ""
	}, func() (string, string) {
		todo := s.modelSourceTodo(ctx, machine, id)
		if todo == "" {
			return "", ""
		}
		if task, ok := s.todoNow(todo); ok && task.PlanID != "" {
			if plan, index, err := s.currentPlanAssignment(ctx, task); err == nil {
				return todo, plan.Tasks[index].Schedule
			}
		}
		return todo, ""
	}, ok && !c.Assistant)
}

func (s *Service) modelSourceTodo(ctx context.Context, machine, id string) string {
	if s.ensureTodosLoaded(ctx) != nil {
		return ""
	}
	s.todos.mu.RLock()
	defer s.todos.mu.RUnlock()
	if todo := s.todos.activeBySession[[2]string{machine, id}]; todo != "" {
		return todo
	}
	// A completed task still owns its Agent's subsequent requests until it is reassigned.
	var latest time.Time
	var found string
	for _, todo := range s.todos.todos {
		for _, agent := range todo.Agents {
			if agent.MachineID == machine && agent.SessionID == id && (found == "" || agent.LinkedAt.After(latest) || agent.LinkedAt.Equal(latest) && todo.ID > found) {
				found, latest = todo.ID, agent.LinkedAt
			}
		}
	}
	return found
}
