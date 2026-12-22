package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/hub/push/rules"
	"github.com/nwverse/persona/server/internal/hub/pushburst"
)

// BaseSettingKey, LayerSettingKey and ExtensionSourcePrefix are the persisted grading names and owner namespace.
const (
	BaseSettingKey        = "hub.push_grading"
	LayerSettingKey       = "hub.push_grading_layer"
	ExtensionSourcePrefix = "extension:"
	SwitchSettingKey      = "hub.ln_mode"
)

// ErrLayerTaken reports a different manager/source owns the singleton layer.
var ErrLayerTaken = errors.New("layer_taken")

// GradingStore is the narrow settings and versioned-write seam used by the grading store adapter.
type GradingStore interface {
	Settings(ctx context.Context, keys []string) (map[string]json.RawMessage, error)
	PutPushGradingBase(ctx context.Context, baseKey, layerKey, mirrorKey string, value any) error
	SetPushGradingSwitch(ctx context.Context, baseKey, mirrorKey string, enabled bool) error
	PutPushGradingLayer(ctx context.Context, baseKey, layerKey, mirrorKey, manager, source string, value any, out any) (bool, error)
	DeletePushGradingLayer(ctx context.Context, baseKey, layerKey, mirrorKey, manager, source string, revision int64) (bool, error)
	ClearPushGradingLayer(ctx context.Context, layerKey, manager, source string) (bool, error)
	PrunePushGradingLayer(ctx context.Context, layerKey, manager string, keepSources []string) (bool, error)
}

func ReadSnapshot(ctx context.Context, store GradingStore) (rules.Snapshot, error) {
	values, err := store.Settings(ctx, []string{BaseSettingKey, LayerSettingKey})
	if err != nil {
		return rules.Snapshot{}, err
	}
	var snapshot rules.Snapshot
	if raw, ok := values[BaseSettingKey]; ok {
		base, err := pushburst.ParseConfig(raw)
		if err != nil {
			return rules.Snapshot{}, fmt.Errorf("read push grading base: %w", err)
		}
		if err := base.Validate(false); err != nil {
			return rules.Snapshot{}, err
		}
		snapshot.Base = &base
	}
	if raw, ok := values[LayerSettingKey]; ok {
		var layer rules.Layer
		if err := json.Unmarshal(raw, &layer); err != nil {
			return rules.Snapshot{}, fmt.Errorf("read push grading layer: %w", err)
		}
		if !ValidOwner(layer.Manager, layer.Source) || layer.Revision < 1 || layer.UpdatedAt.IsZero() {
			return rules.Snapshot{}, errors.New("read push grading layer: invalid ownership metadata")
		}
		if err := layer.Config.Validate(true); err != nil {
			return rules.Snapshot{}, err
		}
		snapshot.Layer = &layer
	}
	if snapshot.Layer == nil {
		snapshot.Effective = pushburst.Resolve(snapshot.Base, nil, "")
	} else {
		snapshot.Effective = pushburst.Resolve(snapshot.Base, &snapshot.Layer.Config, snapshot.Layer.Source)
	}
	return snapshot, nil
}

func WriteLayer(ctx context.Context, store GradingStore, layer rules.Layer) (rules.Layer, error) {
	if !ValidOwner(layer.Manager, layer.Source) {
		return rules.Layer{}, errors.New("push grading layer has no authenticated owner")
	}
	layer.Manager = strings.TrimSpace(layer.Manager)
	if err := layer.Config.Validate(true); err != nil {
		return rules.Layer{}, err
	}
	// The database increments this on a same-owner renewal. Starting at one also
	// makes the first claim's persisted revision explicit.
	layer.Revision = 1
	if layer.UpdatedAt.IsZero() {
		layer.UpdatedAt = time.Now().UTC()
	} else {
		layer.UpdatedAt = layer.UpdatedAt.UTC()
	}
	var stored rules.Layer
	ok, err := store.PutPushGradingLayer(ctx, BaseSettingKey, LayerSettingKey, SwitchSettingKey, layer.Manager, layer.Source, layer, &stored)
	if err != nil {
		return rules.Layer{}, err
	}
	if !ok {
		return rules.Layer{}, ErrLayerTaken
	}
	return stored, nil
}

func DeleteLayer(ctx context.Context, store GradingStore, manager, source string, revision int64) (bool, error) {
	if !ValidOwner(manager, source) || revision < 0 {
		return false, errors.New("push grading layer delete needs an exact owner")
	}
	manager = strings.TrimSpace(manager)
	return store.DeletePushGradingLayer(ctx, BaseSettingKey, LayerSettingKey, SwitchSettingKey, manager, source, revision)
}

func ClearLayer(ctx context.Context, store GradingStore, manager, source string) (bool, error) {
	manager = strings.TrimSpace(manager)
	source = strings.TrimSpace(source)
	if source != "" && (!strings.HasPrefix(source, ExtensionSourcePrefix) || len(source) == len(ExtensionSourcePrefix)) {
		return false, errors.New("push grading layer clear has an invalid extension source")
	}
	return store.ClearPushGradingLayer(ctx, LayerSettingKey, manager, source)
}

func PruneLayer(ctx context.Context, store GradingStore, manager string, activeExtensions []string) (bool, error) {
	manager = strings.TrimSpace(manager)
	if manager == "" {
		return false, errors.New("push grading layer prune needs a manager")
	}
	keepSources := make([]string, 0, len(activeExtensions))
	for _, ext := range activeExtensions {
		if src := ExtensionSource(ext); src != "" {
			keepSources = append(keepSources, src)
		}
	}
	return store.PrunePushGradingLayer(ctx, LayerSettingKey, manager, keepSources)
}

func WriteBase(ctx context.Context, store GradingStore, base pushburst.GradingConfig) error {
	if err := base.Validate(false); err != nil {
		return err
	}
	return store.PutPushGradingBase(ctx, BaseSettingKey, LayerSettingKey, SwitchSettingKey, base)
}

// ExtensionSource namespaces an extension id as an attribution source.
func ExtensionSource(ext string) string {
	ext = strings.TrimSpace(ext)
	if ext == "" {
		return ""
	}
	return ExtensionSourcePrefix + ext
}

// ValidOwner reports whether a persisted layer has an authenticated manager and extension source.
func ValidOwner(manager, source string) bool {
	return strings.TrimSpace(manager) != "" && strings.HasPrefix(source, ExtensionSourcePrefix) && len(source) > len(ExtensionSourcePrefix)
}
