package docwriter

import (
	"context"
	"errors"

	"github.com/nwverse/persona/sdk/go/kbdoc"
	"github.com/nwverse/persona/server/extensions/recording/kbport"
)

// auxStore is the optional capability of a kbport.Store that reads and CAS-writes
// the controlled auxiliary documents (live.json, hub_segments.json,
// speaker_turns.json). The production kbport.Client satisfies it; a store
// without it fails closed instead of pretending an in-memory projection is
// durable.
type auxStore interface {
	kbport.Store
	AuxRead(ctx context.Context, id, file string) (bool, []byte, string, error)
	AuxWrite(ctx context.Context, id, file string, data []byte, expectedSHA string, createOnly bool) (string, int, error)
}

// auxCommitter is the optional atomic commit-group capability that applies
// AuxChange entries together with a public kbdoc.Commit.
type auxCommitter interface {
	CommitWithAux(ctx context.Context, commit kbdoc.Commit, aux []kbport.AuxChange) (kbdoc.CommitReceipt, error)
}

func (s *Service) aux() (auxStore, error) {
	st, ok := s.store.(auxStore)
	if !ok {
		return nil, ErrLiveLogUnavailable
	}
	return st, nil
}

// commitWithAuxRetry drives one commit group that may carry auxiliary changes.
// It mirrors commitWithRetry: a CAS conflict re-plans against the newest state;
// a transient unavailable error resends the identical group (the Core journal
// and the aux ExpectedDigest CAS make a replay safe) and then re-plans on the
// conflict a landed first attempt would produce.
func (s *Service) commitWithAuxRetry(ctx context.Context, key string,
	plan func(attempt int) (kbdoc.Commit, []kbport.AuxChange, error),
) (receipt kbdoc.CommitReceipt, aux []kbport.AuxChange, err error) {
	committer, ok := s.store.(auxCommitter)
	if !ok {
		return kbdoc.CommitReceipt{}, nil, ErrLiveLogUnavailable
	}
	var (
		commit  kbdoc.Commit
		lastErr error
	)
	resend := false
	for attempt := 1; attempt <= s.casAttempts; attempt++ {
		if attempt == 1 || !resend {
			commit, aux, err = plan(attempt)
			if err != nil {
				return kbdoc.CommitReceipt{}, nil, err
			}
			if key != "" && commit.IdempotencyKey == "" {
				commit.IdempotencyKey = key
			}
			resend = false
		}
		receipt, err = committer.CommitWithAux(ctx, commit, aux)
		if err == nil {
			return receipt, aux, nil
		}
		lastErr = err
		if conflictField(err) == "idempotency_key" {
			return kbdoc.CommitReceipt{}, nil, fmtIdempotencyConflict(err)
		}
		if ctx.Err() != nil {
			return kbdoc.CommitReceipt{}, nil, ctx.Err()
		}
		switch {
		case kbdoc.ErrorCodeOf(err) == kbdoc.CodeUnavailable:
			resend = attempt < s.casAttempts
			if !resend {
				return kbdoc.CommitReceipt{}, nil, err
			}
		case isCASConflict(err):
			resend = false
		default:
			return kbdoc.CommitReceipt{}, nil, err
		}
	}
	if isCASConflict(lastErr) {
		return kbdoc.CommitReceipt{}, nil, errors.Join(ErrConflictExhausted, lastErr)
	}
	return kbdoc.CommitReceipt{}, nil, lastErr
}
