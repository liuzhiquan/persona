package recordingext

import (
	"context"

	"github.com/nwverse/persona/server/extensions/recording/docwriter"
	"github.com/nwverse/persona/server/extensions/recording/materialalgo"
)

// docStore optional capabilities. Isolated tests build runtimeApp with only a
// minimal recordingDocs fake; each helper degrades to a classified error when
// the real docwriter.Service is absent.

func (a *runtimeApp) readLiveDoc(ctx context.Context, id string) (docwriter.Live, error) {
	st, ok := a.docs.(interface {
		ReadLiveDoc(context.Context, string) (docwriter.Live, error)
	})
	if !ok || st == nil {
		return docwriter.Live{}, docwriter.ErrNotFound
	}
	return st.ReadLiveDoc(ctx, id)
}

func (a *runtimeApp) setAsks(ctx context.Context, id string, asks []docwriter.LiveAsk) (docwriter.Live, error) {
	st, ok := a.docs.(interface {
		SetAsks(context.Context, string, []docwriter.LiveAsk) (docwriter.Live, error)
	})
	if !ok || st == nil {
		return docwriter.Live{}, docwriter.ErrNotFound
	}
	return st.SetAsks(ctx, id, asks)
}

func (a *runtimeApp) replaceAsk(ctx context.Context, id string, ask docwriter.LiveAsk) (docwriter.Live, error) {
	st, ok := a.docs.(interface {
		ReplaceAsk(context.Context, string, docwriter.LiveAsk) (docwriter.Live, error)
	})
	if !ok || st == nil {
		return docwriter.Live{}, docwriter.ErrNotFound
	}
	return st.ReplaceAsk(ctx, id, ask)
}

func (a *runtimeApp) updateAsk(ctx context.Context, id, askID string, fn func(*docwriter.LiveAsk) error) (docwriter.Live, error) {
	st, ok := a.docs.(interface {
		UpdateAsk(context.Context, string, string, func(*docwriter.LiveAsk) error) (docwriter.Live, error)
	})
	if !ok || st == nil {
		return docwriter.Live{}, docwriter.ErrNotFound
	}
	return st.UpdateAsk(ctx, id, askID, fn)
}

func (a *runtimeApp) readMeta(ctx context.Context, id string) (*docwriter.Meta, error) {
	st, ok := a.docs.(interface {
		ReadMeta(context.Context, string) (*docwriter.Meta, error)
	})
	if !ok || st == nil {
		return nil, docwriter.ErrNotFound
	}
	return st.ReadMeta(ctx, id)
}

func (a *runtimeApp) readSegments(ctx context.Context, id string) ([]docwriter.Segment, error) {
	st, ok := a.docs.(interface {
		ReadSegments(context.Context, string) ([]docwriter.Segment, error)
	})
	if !ok || st == nil {
		return nil, docwriter.ErrNotFound
	}
	return st.ReadSegments(ctx, id)
}

func (a *runtimeApp) appendHandoff(ctx context.Context, id string, h docwriter.HandoffRecord) ([]docwriter.HandoffRecord, error) {
	st, ok := a.docs.(interface {
		AppendMeetingHandoff(context.Context, string, docwriter.HandoffRecord) ([]docwriter.HandoffRecord, error)
	})
	if !ok || st == nil {
		return nil, docwriter.ErrNotFound
	}
	return st.AppendMeetingHandoff(ctx, id, h)
}

func (a *runtimeApp) photosForRoom(ctx context.Context, id string) ([]materialalgo.Photo, []materialalgo.PhotoRef, error) {
	st, ok := a.docs.(interface {
		PhotosForRoom(context.Context, string) ([]materialalgo.Photo, []materialalgo.PhotoRef, error)
	})
	if !ok || st == nil {
		return nil, nil, docwriter.ErrNotFound
	}
	return st.PhotosForRoom(ctx, id)
}

func (a *runtimeApp) photoSending(ctx context.Context, id string, n int) error {
	st, ok := a.docs.(interface {
		PhotoSending(context.Context, string, int) error
	})
	if !ok || st == nil {
		return docwriter.ErrNotFound
	}
	return st.PhotoSending(ctx, id, n)
}

func (a *runtimeApp) photoForwarded(ctx context.Context, id string, n int) error {
	st, ok := a.docs.(interface {
		PhotoForwarded(context.Context, string, int) error
	})
	if !ok || st == nil {
		return docwriter.ErrNotFound
	}
	return st.PhotoForwarded(ctx, id, n)
}

func (a *runtimeApp) photoWithdrawn(ctx context.Context, id string, n int) error {
	st, ok := a.docs.(interface {
		PhotoWithdrawn(context.Context, string, int) error
	})
	if !ok || st == nil {
		return docwriter.ErrNotFound
	}
	return st.PhotoWithdrawn(ctx, id, n)
}

func (a *runtimeApp) photoImage(ctx context.Context, id string, n int) (string, []byte, error) {
	st, ok := a.docs.(interface {
		PhotoImage(context.Context, string, int) (string, []byte, error)
	})
	if !ok || st == nil {
		return "", nil, docwriter.ErrPhotoNotFound
	}
	return st.PhotoImage(ctx, id, n)
}

func (a *runtimeApp) mediaRevs(ctx context.Context, id string) (photos, artifacts int64) {
	reader, ok := a.docs.(mediaRevisionReader)
	if !ok || reader == nil {
		return 0, 0
	}
	return reader.MediaRevs(ctx, id)
}
