package hub

import (
	"context"
	"errors"

	"github.com/nwverse/persona/server/internal/db"
	pushapp "github.com/nwverse/persona/server/internal/hub/push/app"
	"github.com/nwverse/persona/server/internal/hub/push/rules"
)

const (
	pushGradingBaseSettingKey        = pushapp.BaseSettingKey
	pushGradingLayerSettingKey       = pushapp.LayerSettingKey
	pushGradingExtensionSourcePrefix = pushapp.ExtensionSourcePrefix
)

type pushGradingLayer = rules.Layer
type pushGradingSnapshot = rules.Snapshot

var errPushGradingLayerTaken = pushapp.ErrLayerTaken

type pushGradingStoreAPI = pushapp.GradingStore

var _ pushGradingStoreAPI = (*db.DB)(nil)

func pushGradingStore(store Store) (pushGradingStoreAPI, error) {
	if store == nil {
		return nil, errors.New("push grading storage is not available")
	}
	storeAPI, ok := store.(pushGradingStoreAPI)
	if !ok {
		return nil, errors.New("push grading storage does not support layer ownership")
	}
	return storeAPI, nil
}

func pushGradingExtensionSource(ext string) string { return pushapp.ExtensionSource(ext) }

func validPushGradingOwner(manager, source string) bool { return pushapp.ValidOwner(manager, source) }

func readPushGradingSnapshot(ctx context.Context, store Store) (pushGradingSnapshot, error) {
	s, err := pushGradingStore(store)
	if err != nil {
		return pushGradingSnapshot{}, err
	}
	return pushapp.ReadSnapshot(ctx, s)
}
func writePushGradingLayer(ctx context.Context, store Store, layer pushGradingLayer) (pushGradingLayer, error) {
	s, err := pushGradingStore(store)
	if err != nil {
		return pushGradingLayer{}, err
	}
	return pushapp.WriteLayer(ctx, s, layer)
}
func deletePushGradingLayer(ctx context.Context, store Store, manager, source string, revision int64) (bool, error) {
	s, err := pushGradingStore(store)
	if err != nil {
		return false, err
	}
	return pushapp.DeleteLayer(ctx, s, manager, source, revision)
}
func clearPushGradingLayer(ctx context.Context, store Store, manager, source string) (bool, error) {
	s, err := pushGradingStore(store)
	if err != nil {
		return false, err
	}
	return pushapp.ClearLayer(ctx, s, manager, source)
}
func prunePushGradingLayer(ctx context.Context, store Store, manager string, active []string) (bool, error) {
	s, err := pushGradingStore(store)
	if err != nil {
		return false, err
	}
	return pushapp.PruneLayer(ctx, s, manager, active)
}
func writePushGradingBase(ctx context.Context, store Store, base pushGradingConfig) error {
	s, err := pushGradingStore(store)
	if err != nil {
		return err
	}
	return pushapp.WriteBase(ctx, s, base)
}
