package memorybridge

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	receiptPrefix    = "memory.feedback.topic_decisions.v1."
	receiptRetention = 30 * 24 * time.Hour
	receiptMaxRows   = 128
)

func receiptKey(conversationID string) string {
	return receiptPrefix + digest("receipt", conversationID)[:32]
}

func (s *Service) loadReceipts(ctx context.Context, conversationID string) (map[string]string, error) {
	if s.receipts == nil {
		return nil, ErrAuditUnavailable
	}
	book := map[string]string{}
	found, err := s.receipts.Setting(ctx, receiptKey(conversationID), &book)
	if err != nil {
		return nil, errors.Join(ErrAuditUnavailable, err)
	}
	if !found {
		return map[string]string{}, nil
	}
	if book == nil {
		book = map[string]string{}
	}
	return book, nil
}

func (s *Service) saveReceipts(ctx context.Context, conversationID string, book map[string]string) error {
	if s.receipts == nil {
		return ErrAuditUnavailable
	}
	s.pruneReceipts(book, s.now())
	if err := s.receipts.PutSetting(ctx, receiptKey(conversationID), book); err != nil {
		return errors.Join(ErrAuditUnavailable, err)
	}
	return nil
}

func doneReceipt(value string) bool {
	parts := strings.Split(value, "|")
	return len(parts) >= 3 && parts[0] == "v1" && parts[2] == "done"
}

func receiptValue(at time.Time, state string, accepted, deduped int) string {
	return "v1|" + strconv.FormatInt(at.Unix(), 10) + "|" + state + "|" +
		strconv.Itoa(accepted) + "|" + strconv.Itoa(deduped)
}

func receiptUnix(value string) (int64, bool) {
	parts := strings.Split(value, "|")
	if len(parts) < 3 || parts[0] != "v1" {
		return 0, false
	}
	at, err := strconv.ParseInt(parts[1], 10, 64)
	return at, err == nil
}

func (s *Service) pruneReceipts(book map[string]string, now time.Time) {
	type row struct {
		key string
		at  int64
	}
	rows := make([]row, 0, len(book))
	for key, value := range book {
		at, ok := receiptUnix(value)
		if !ok || now.Sub(time.Unix(at, 0)) > receiptRetention {
			delete(book, key)
			continue
		}
		rows = append(rows, row{key: key, at: at})
	}
	if len(rows) <= receiptMaxRows {
		return
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].at == rows[j].at {
			return rows[i].key < rows[j].key
		}
		return rows[i].at < rows[j].at
	})
	for _, old := range rows[:len(rows)-receiptMaxRows] {
		delete(book, old.key)
	}
}
