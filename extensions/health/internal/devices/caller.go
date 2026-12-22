package devices

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// HealthSpaceID is the only space this package accepts for tell and tool
// commands. The integration may bind an opaque installation-specific space
// instead through Options.SpaceID; the default keeps standalone tests and the
// canonical Health space on the same contract.
const HealthSpaceID = "health"

// CallerSource is the authenticated origin of a command. It comes from the
// trusted host envelope, never from request arguments.
type CallerSource string

const (
	SourceShortcut    CallerSource = "shortcut"
	SourceWatch       CallerSource = "watch"
	SourceQuickAction CallerSource = "quick_action"
	SourceTool        CallerSource = "extension_tool"
)

func (s CallerSource) valid() bool {
	switch s {
	case SourceShortcut, SourceWatch, SourceQuickAction, SourceTool:
		return true
	default:
		return false
	}
}

// VerifiedCaller is an identity the integration obtained from authenticated
// host context. Its fields are unexported so JSON arguments cannot construct
// or alter a session, space, source or approval. Use BindCaller from the
// trusted adapter after the host has verified the request.
type VerifiedCaller struct {
	installationID string
	spaceID        string
	conversationID string
	source         CallerSource
	locale         string
	approved       bool
	requestID      string
	valid          bool
}

// BindCaller attaches a verified read/call identity. It is a trust boundary:
// only the host integration may call it, after authenticating the installation
// and resolving the Health space binding. The conversation is optional for
// space-level calls; when present it is used only to cross-check the envelope,
// never to choose a tell destination.
func BindCaller(installationID, spaceID, conversationID string, source CallerSource) (VerifiedCaller, error) {
	installationID = strings.TrimSpace(installationID)
	spaceID = strings.TrimSpace(spaceID)
	if !validRoutingValue(installationID, 128) || !validRoutingValue(spaceID, 128) || !source.valid() {
		return VerifiedCaller{}, ErrUnverifiedCaller
	}
	if conversationID != "" && !validRoutingValue(conversationID, 128) {
		return VerifiedCaller{}, ErrUnverifiedCaller
	}
	return VerifiedCaller{
		installationID: installationID,
		spaceID:        spaceID,
		conversationID: conversationID,
		source:         source,
		valid:          true,
	}, nil
}

// BindApprovedCaller attaches the one approved write request ID. The host
// calls mcp_tools.do only after the owner confirms the exact arguments; this
// value records that trusted fact. Tool arguments cannot set it.
func BindApprovedCaller(installationID, spaceID, conversationID string, source CallerSource, requestID string) (VerifiedCaller, error) {
	caller, err := BindCaller(installationID, spaceID, conversationID, source)
	if err != nil {
		return VerifiedCaller{}, err
	}
	requestID = strings.TrimSpace(requestID)
	if !validRoutingValue(requestID, 128) {
		return VerifiedCaller{}, ErrApproval
	}
	caller.approved = true
	caller.requestID = requestID
	return caller, nil
}

// InstallationID returns the authenticated installation binding.
func (c VerifiedCaller) InstallationID() string { return c.installationID }

// SpaceID returns the verified space binding.
func (c VerifiedCaller) SpaceID() string { return c.spaceID }

// ConversationID returns the verified conversation, if any.
func (c VerifiedCaller) ConversationID() string { return c.conversationID }

// Source returns the authenticated command origin.
func (c VerifiedCaller) Source() CallerSource { return c.source }

// WithLocale attaches the owner/request locale selected by the trusted host.
// It affects localized approval copy only; tool arguments cannot set it.
func (c VerifiedCaller) WithLocale(locale string) VerifiedCaller {
	c.locale = normalizeLocale(locale)
	return c
}

func (c VerifiedCaller) check(spaceID, installationID string) error {
	if !c.valid {
		return ErrUnverifiedCaller
	}
	if spaceID != "" && c.spaceID != spaceID {
		return ErrSpaceMismatch
	}
	if installationID != "" && c.installationID != installationID {
		return ErrSpaceMismatch
	}
	return nil
}

func checkConversation(caller VerifiedCaller, envelopeConversation string) error {
	envelopeConversation = strings.TrimSpace(envelopeConversation)
	if envelopeConversation == "" {
		return nil
	}
	if caller.conversationID == "" || caller.conversationID != envelopeConversation {
		return ErrSessionMismatch
	}
	return nil
}

func cleanTellText(text string) (string, error) {
	if !utf8.ValidString(text) {
		return "", ErrInvalidQuery
	}
	text = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text))
	if text == "" || len(text) > 8<<10 {
		return "", ErrInvalidQuery
	}
	return text, nil
}
