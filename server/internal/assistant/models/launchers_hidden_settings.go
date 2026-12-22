package models

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nwverse/persona/server/internal/i18n"
)

var errHiddenLauncherName = i18n.Err("assistant-models_launchers.err_hidden_name")

func normalizeHiddenLauncherName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || !managedLauncherName.MatchString(name) {
		return "", errHiddenLauncherName
	}
	return name, nil
}

// updateHiddenLauncher is the single write path for HTTP and persona_settings. The lock covers the fresh read and
// write so concurrent hides, restores and imports cannot lose one another's names. Invalidation follows every
// successful call, including an idempotent one, as it did in the HTTP routes.
func (c *Component) updateHiddenLauncher(ctx context.Context, rawName string, hide bool) error {
	name, err := normalizeHiddenLauncherName(rawName)
	if err != nil {
		return err
	}
	c.models.Mu.Lock()
	hidden, err := c.readHiddenLaunchers(ctx)
	if err == nil {
		next := slices.Clone(hidden)
		if hide {
			if !slices.Contains(hidden, name) {
				next = append(next, name)
				err = c.PutSetting(ctx, LaunchersHiddenKey, next)
			}
		} else {
			next = slices.DeleteFunc(next, func(saved string) bool { return saved == name })
			err = c.PutSetting(ctx, LaunchersHiddenKey, next)
		}
	}
	c.models.Mu.Unlock()
	if err != nil {
		return err
	}
	c.InvalidateLauncherListCache("")
	return nil
}

// LaunchersHiddenProposal is a validated launcher visibility change waiting for owner approval.
type LaunchersHiddenProposal struct {
	summary string
	before  string
	after   string
	apply   func(context.Context) (string, error)
}

func (p *LaunchersHiddenProposal) Summary() string       { return p.summary }
func (p *LaunchersHiddenProposal) PreviewBefore() string { return p.before }
func (p *LaunchersHiddenProposal) PreviewAfter() string  { return p.after }

// ApplyFunc is nil for an idempotent no-op, so the ordinary settings flow returns without an approval card.
func (p *LaunchersHiddenProposal) ApplyFunc() func(context.Context) (string, error) { return p.apply }

// GetLaunchersHiddenSetting returns launchers.hidden as a JSON array, including an empty array when it is unset.
func (c *Component) GetLaunchersHiddenSetting(ctx context.Context) (string, error) {
	hidden, err := c.readHiddenLaunchers(ctx)
	if err != nil {
		return "", err
	}
	if hidden == nil {
		hidden = []string{}
	}
	raw, err := json.MarshalIndent(hidden, "", "  ")
	return string(raw), err
}

// PrepareLaunchersHiddenSetting validates one add (hide) or remove (restore) without writing anything.
func (c *Component) PrepareLaunchersHiddenSetting(ctx context.Context, action string, raw json.RawMessage) (*LaunchersHiddenProposal, error) {
	if action != "add" && action != "remove" {
		return nil, fmt.Errorf("%s does not take %q (it takes get, add, remove)", LaunchersHiddenKey, action)
	}
	var input string
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, errors.New("launcher name must be a JSON string")
	}
	name, err := normalizeHiddenLauncherName(input)
	if err != nil {
		return nil, err
	}
	c.models.Mu.Lock()
	hidden, err := c.readHiddenLaunchers(ctx)
	if err == nil && action == "add" {
		var managed []StoredLauncher
		managed, err = c.ReadStoredLaunchers(ctx)
		if err == nil && slices.ContainsFunc(managed, func(l StoredLauncher) bool { return l.Name == name }) {
			err = i18n.Err("assistant-models_launchers.err_hidden_managed", i18n.Args{"name": name})
		}
	}
	c.models.Mu.Unlock()
	if err != nil {
		return nil, err
	}
	hide := action == "add"
	isHidden := slices.Contains(hidden, name)
	verb, state := "Restore", "visible"
	if hide {
		verb, state = "Hide", "hidden"
	}
	if isHidden == hide {
		return &LaunchersHiddenProposal{summary: fmt.Sprintf("Launcher %q is already %s.", name, state)}, nil
	}
	after := slices.Clone(hidden)
	if hide {
		after = append(after, name)
	} else {
		after = slices.DeleteFunc(after, func(saved string) bool { return saved == name })
	}
	beforeJSON, _ := json.Marshal(hidden)
	afterJSON, _ := json.Marshal(after)
	summary := fmt.Sprintf("%s launcher %q in launcher lists and new-session pickers.", verb, name)
	if hide {
		summary += " Existing tasks that explicitly use it can keep running."
	}
	return &LaunchersHiddenProposal{
		summary: summary,
		before:  string(beforeJSON),
		after:   string(afterJSON),
		apply: func(ctx context.Context) (string, error) {
			if err := c.updateHiddenLauncher(ctx, name, hide); err != nil {
				return "", err
			}
			past := "Restored"
			if hide {
				past = "Hidden"
			}
			return fmt.Sprintf("%s launcher %q.", past, name), nil
		},
	}, nil
}
