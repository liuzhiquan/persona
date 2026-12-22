package kb

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"time"
)

var (
	ErrReplayPayloadConflict = errors.New("kb_update: same op_id with different payload")
	ErrReplayCorruptReceipt  = errors.New("kb_update: corrupt op_id receipt")
	errReplayLegacyReceipt   = errors.New("kb_update: existing op_id receipt cannot verify field presence; inspect the recorded operation before retrying")
)

const opReplayDir = "replay"
const (
	opReplayVersionWithBindings = 2
	opReplayVersion             = 3
	// Only a pending redirect needs a reader that understands AppendSlug.
	opReplayPendingRedirect = 4
)
const replayLogMarker = " <!-- kb-op:"

type opReplayEntry struct {
	Version       int                  `json:"version,omitempty"`
	Payload       string               `json:"payload_sum"`
	ProjectTarget *replayProjectTarget `json:"project_target,omitempty"`
	ProjectLinks  *replayProjectLinks  `json:"project_links,omitempty"`
	Summary       *replaySummaryIntent `json:"summary,omitempty"`
	Completed     bool                 `json:"completed"`
	Result        string               `json:"result,omitempty"`
	Error         string               `json:"error,omitempty"`
	ErrorCode     string               `json:"error_code,omitempty"`
}

type replayProjectTarget struct {
	Slug               string       `json:"slug"`
	MustExist          bool         `json:"must_exist,omitempty"`
	AppendSlug         string       `json:"append_slug,omitempty"`
	Parent             *string      `json:"parent,omitempty"`
	MilestoneID        string       `json:"milestone_id,omitempty"`
	RemovedMilestoneID string       `json:"removed_milestone_id,omitempty"`
	Milestones         *[]Milestone `json:"milestones,omitempty"`
}

type replayProjectLinks struct {
	Add    []string `json:"add"`
	Remove []string `json:"remove"`
	Allow  []string `json:"allow"`
}

var opReplayErrorCodes = map[string]error{
	"not_found":              ErrNotFound,
	"conflict":               ErrConflict,
	"read_only":              ErrReadOnly,
	"reference_only":         ErrReferenceOnly,
	"invalid_profile":        ErrInvalidProfile,
	"invalid_project_source": ErrInvalidProjectSource,
	"fuzzy_id":               ErrFuzzyRefused,
	"identity_missing":       ErrPersonIdentityMissing,
	"identity_unavailable":   ErrPersonIdentityUnavailable,
	"identity_conflict":      ErrHandleConflictsExistingPerson,
}

type opReplayError struct {
	text  string
	cause error
}

func (err opReplayError) Error() string { return err.text }
func (err opReplayError) Unwrap() error { return err.cause }

func opReplayErrorCode(err error) string {
	var treeErr *TreeError
	if errors.As(err, &treeErr) {
		return "tree:" + treeErr.Code
	}
	for code, cause := range opReplayErrorCodes {
		if errors.Is(err, cause) {
			return code
		}
	}
	return ""
}

func (receipt opReplayEntry) replayError() error {
	if receipt.Error == "" {
		return nil
	}
	if treeCode, ok := strings.CutPrefix(receipt.ErrorCode, "tree:"); ok {
		detail, _ := strings.CutPrefix(receipt.Error, treeCode+": ")
		if receipt.Error == treeCode {
			detail = ""
		}
		return &TreeError{Code: treeCode, Detail: detail}
	}
	if cause := opReplayErrorCodes[receipt.ErrorCode]; cause != nil {
		if cause.Error() == receipt.Error {
			return cause
		}
		return opReplayError{text: receipt.Error, cause: cause}
	}
	return errors.New(receipt.Error)
}

func opIDReceiptSum(opID string) string {
	sum := sha256.Sum256([]byte(opID))
	return hex.EncodeToString(sum[:])
}

func (s *Store) replayPath(opID string) string {
	return filepath.Join(s.Dir, opReplayDir, opIDReceiptSum(opID)+".json")
}

func withoutReplayLogMarker(line string) string {
	index := strings.LastIndex(line, replayLogMarker)
	if index < 0 || !strings.HasPrefix(line, "- ") {
		return line
	}
	content := strings.TrimSuffix(line, "\r")
	marker, found := strings.CutSuffix(content[index+len(replayLogMarker):], " -->")
	if !found || len(marker) != sha256.Size*2 {
		return line
	}
	if _, err := hex.DecodeString(marker); err != nil {
		return line
	}
	return line[:index] + line[len(content):]
}

func keyedProjectLogRecord(source, line, opID string) string {
	return fmt.Sprintf(" · %s · %s%s%s -->", oneLine(source), oneLine(line), replayLogMarker, opIDReceiptSum(opID))
}

func hasKeyedProjectLog(raw []byte, record string) bool {
	tail := []byte(record)
	for line := range bytes.SplitSeq(raw, []byte{'\n'}) {
		if len(line) > 18 && bytes.HasPrefix(line, []byte("- ")) && bytes.Equal(bytes.TrimSuffix(line[18:], []byte{'\r'}), tail) {
			return true
		}
	}
	return false
}

func appendKeyedProjectLog(path, header, timestamp, record string) (bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if hasKeyedProjectLog(raw, record) {
		return false, nil
	}
	if len(raw) == 0 {
		raw = []byte(header)
	} else if raw[len(raw)-1] != '\n' {
		raw = append(raw, '\n')
	}
	raw = append(raw, "- "+timestamp+record+"\n"...)
	return true, archiveWrite(path, raw)
}

func saveOpReplay(path string, receipt opReplayEntry) error {
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	return archiveWrite(path, raw)
}

func replayPayload(kind, id string, update UserUpdate) (string, error) {
	empty := replayEmptyLists(nil, "", reflect.ValueOf(update))
	canonical, err := json.Marshal(struct {
		Kind   string
		ID     string
		Update UserUpdate
		Empty  []string
	}{kind, id, update, empty})
	if err != nil {
		return "", err
	}
	return evidenceHash(canonical), nil
}

func replayEmptyLists(out []string, path string, value reflect.Value) []string {
	switch value.Kind() {
	case reflect.Pointer:
		if !value.IsNil() {
			return replayEmptyLists(out, path, value.Elem())
		}
	case reflect.Struct:
		for index := range value.NumField() {
			field := value.Type().Field(index)
			if field.IsExported() && field.Tag.Get("json") != "-" {
				out = replayEmptyLists(out, path+"/"+field.Name, value.Field(index))
			}
		}
	case reflect.Slice:
		if !value.IsNil() && value.Len() == 0 {
			out = append(out, path)
		}
		for index := range value.Len() {
			out = replayEmptyLists(out, fmt.Sprintf("%s/%d", path, index), value.Index(index))
		}
	}
	return out
}

func (e *Engine) replayUserUpdate(kind, id string, update UserUpdate) (string, error) {
	payload, err := replayPayload(kind, id, update)
	if err != nil {
		return "", err
	}
	path := e.Store.replayPath(update.OpID)
	var receipt opReplayEntry
	exists, err := readRegularJSONStrict(path, &receipt)
	if err != nil {
		if isReplayIOError(err) {
			return "", err
		}
		return "", ErrReplayCorruptReceipt
	}
	var updateErr error
	if exists {
		digest, parseErr := hex.DecodeString(receipt.Payload)
		if parseErr != nil || len(digest) != sha256.Size ||
			(!receipt.Completed && (receipt.Result != "" || receipt.Error != "" || receipt.ErrorCode != "")) ||
			receipt.Completed && receipt.Result == "" && receipt.Error == "" ||
			receipt.ErrorCode != "" && receipt.Error == "" {
			return "", ErrReplayCorruptReceipt
		}
		if receipt.Version == 0 {
			return "", errReplayLegacyReceipt
		}
		switch receipt.Version {
		case opReplayVersion, opReplayVersionWithBindings:
		case opReplayPendingRedirect:
			if receipt.Completed || receipt.ProjectTarget == nil || receipt.ProjectTarget.AppendSlug == "" {
				return "", ErrReplayCorruptReceipt
			}
		default:
			return "", ErrReplayCorruptReceipt
		}
		if receipt.Payload != payload {
			return "", ErrReplayPayloadConflict
		}
		if receipt.Completed {
			return receipt.Result, receipt.replayError()
		}
		if !receipt.hasReplayBindings(kind, update) {
			return "", ErrReplayCorruptReceipt
		}
		if kind == KindProject && update.Create != nil && !*update.Create && !receipt.ProjectTarget.MustExist {
			return "", ErrReplayCorruptReceipt
		}
		// Upgrade a prior writer's pending redirect before attempting any
		// further work. Older readers ignore AppendSlug on version 3.
		if kind == KindProject && receipt.ProjectTarget.AppendSlug != "" && receipt.Version != opReplayPendingRedirect {
			receipt.Version = opReplayPendingRedirect
			if err := saveOpReplay(path, receipt); err != nil {
				return "", fmt.Errorf("upgrade pending project log destination: %w", err)
			}
		}
	} else {
		if err := e.pinExistingProject(kind, id, &update); err != nil {
			return "", err
		}
		receipt.Version, receipt.Payload = opReplayVersion, payload
		if kind == KindProject {
			receipt.ProjectTarget, updateErr = e.bindReplayProject(id, update)
		} else {
			receipt.ProjectLinks = e.bindReplayProjectLinks(update)
		}
		if updateErr == nil {
			if err := e.Store.saveInitialReplay(path, kind, id, update.Summary, &receipt); err != nil {
				return "", fmt.Errorf("reserve op_id: %w", err)
			}
		}
	}
	var result string
	if updateErr == nil {
		recoverLog := exists && kind == KindProject && receipt.ProjectTarget.MustExist && update.projectLogOnly()
		update.replayReceipt = &receipt
		update.projectTarget = receipt.ProjectTarget
		if target := receipt.ProjectTarget; target != nil {
			update.Parent, update.Milestones = target.Parent, target.Milestones
			if recoverLog && target.AppendSlug != "" {
				update.projectTarget = &replayProjectTarget{Slug: target.AppendSlug, MustExist: true}
			}
		}
		if links := receipt.ProjectLinks; links != nil {
			update.Projects, update.RemoveProjects, update.AllowProjects = links.Add, links.Remove, links.Allow
		}
		update.replayPrimaryApplied, updateErr = e.Store.primaryReplayApplied(kind, id, update)
		if recoverLog && updateErr == nil && !update.replayPrimaryApplied {
			target, err := e.Store.pendingAppendTarget(update)
			if err != nil {
				return "", err
			}
			if target.Slug != update.projectTarget.Slug {
				// A split can remove the route to the log before the final
				// receipt is saved. Reserve the destination before writing
				// there, retaining the original slug as the operation result.
				receipt.ProjectTarget.AppendSlug = target.Slug
				receipt.Version = opReplayPendingRedirect
				if err := saveOpReplay(path, receipt); err != nil {
					return "", fmt.Errorf("reserve project log destination: %w", err)
				}
				update.projectTarget = target
				update.replayPrimaryApplied, updateErr = e.Store.primaryReplayApplied(kind, id, update)
			}
		}
		if updateErr == nil {
			result, updateErr = e.applyUserLocked(kind, id, update)
			if recoverLog && updateErr == nil {
				result = receipt.ProjectTarget.Slug
			}
		}
	}
	if isReplayIOError(updateErr) {
		return result, updateErr
	}
	receipt.Completed, receipt.Result = true, result
	if receipt.Version == opReplayPendingRedirect {
		// All readers can return the completed result without routing a write.
		receipt.Version = opReplayVersion
	}
	if updateErr != nil {
		receipt.Error = updateErr.Error()
		receipt.ErrorCode = opReplayErrorCode(updateErr)
	}
	if err := saveOpReplay(path, receipt); err != nil {
		return "", fmt.Errorf("save op_id result: %w", err)
	}
	return result, updateErr
}

// Never redirect edits to project fields or links onto a merge destination.
func (u UserUpdate) projectLogOnly() bool {
	if u.createsEntity() || u.Log == "" {
		return false
	}
	u.Log, u.Source, u.OpID = "", "", ""
	u.Create, u.LockLists, u.SensitiveCategories, u.NotOwner = nil, nil, nil, false
	return reflect.ValueOf(u).IsZero()
}

// A crash can leave the line durable before its project metadata. Merging
// copies the line, but a split removes the copy. Finish the metadata on the
// project that owns the line rather than moving the reservation to a copy.
func (s *Store) pendingAppendTarget(update UserUpdate) (*replayProjectTarget, error) {
	from := update.projectTarget
	chain, err := s.replayMergeChain(from)
	if err != nil || len(chain) == 1 {
		return from, err
	}
	record := keyedProjectLogRecord(cmp.Or(update.Source, "Persona"), update.Log, update.OpID)
	owned, err := s.hasReplayLine(from.Slug, record)
	if err != nil {
		return nil, err
	}
	if !owned {
		return &replayProjectTarget{Slug: chain[len(chain)-1], MustExist: true}, nil
	}
	// Merge could only copy categories already present in the metadata.
	// Mark the live copy first, then intermediate copies, before finishing
	// the original operation. A failed write leaves the receipt pending.
	if cats := normalizeSensitiveCategories(update.SensitiveCategories); len(cats) > 0 {
		for i := len(chain) - 1; i > 0; i-- {
			if err := s.protectReplayCopy(chain[i], record, cats); err != nil {
				return nil, err
			}
		}
	}
	return from, nil
}

func (s *Store) hasReplayLine(slug, record string) (bool, error) {
	s.lockArchive()
	defer s.unlockArchive()
	raw, _, err := readRegularFileStrict(s.path(KindProject, slug, "log.md"))
	return hasKeyedProjectLog(raw, record), err
}

func (s *Store) protectReplayCopy(slug, record string, cats []string) (err error) {
	found, err := s.hasReplayLine(slug, record)
	if err != nil || !found {
		return err
	}
	// Preserve other fields, including pending operation markers.
	s.metaMu.Lock()
	changed := false
	defer func() {
		s.metaMu.Unlock()
		if changed && err == nil {
			s.notify(KindProject, slug, "metadata")
		}
	}()
	path := s.entityPath(KindProject, slug)
	var fields map[string]json.RawMessage
	ok, err := readRegularJSONStrict(path, &fields)
	if err != nil {
		return err
	}
	var id string
	var current []string
	if !ok || json.Unmarshal(fields["slug"], &id) != nil || id != slug ||
		fields["sensitive_categories"] != nil && json.Unmarshal(fields["sensitive_categories"], &current) != nil {
		return ErrReplayCorruptReceipt
	}
	merged := addUnique(current, cats...)
	if len(merged) == len(current) {
		return nil
	}
	slices.Sort(merged)
	fields["sensitive_categories"], _ = json.Marshal(merged)
	changed = true
	return writeJSON(path, fields)
}

// Follow only stored merge links under applyMu. Looking up a name or alias
// could select an unrelated project. Leave broken chains pending.
func (s *Store) replayMergeChain(original *replayProjectTarget) ([]string, error) {
	seen := make(map[string]bool)
	var chain []string
	for slug := original.Slug; slug != "" && !seen[slug] && SafeID(slug) == slug; {
		seen[slug] = true
		p, found, err := s.ProjectStrict(slug)
		if err != nil {
			return nil, err
		}
		if !found || p.Slug != slug {
			return nil, ErrNotFound
		}
		chain = append(chain, slug)
		if p.Live() {
			return chain, nil
		}
		slug = p.MergedInto
	}
	return nil, ErrNotFound
}

func isReplayIOError(err error) bool {
	var pathErr *fs.PathError
	var linkErr *os.LinkError
	var syscallErr *os.SyscallError
	var errno syscall.Errno
	return errors.As(err, &pathErr) || errors.As(err, &linkErr) || errors.As(err, &syscallErr) ||
		errors.As(err, &errno) || errors.Is(err, io.ErrShortWrite)
}

// bindReplayProject freezes alias resolution before the first mutation of a keyed project update.
func (e *Engine) bindReplayProject(id string, update UserUpdate) (*replayProjectTarget, error) {
	if update.Unmerge || update.MergeInto != "" {
		return nil, errors.New("kb_update: merge and unmerge do not accept op_id")
	}
	if err := validateEntityInit(KindProject, id, update); err != nil {
		return nil, err
	}
	target := update.projectTarget
	if target == nil {
		var err error
		target, err = e.resolveReplayProject(id, update.Name)
		if err != nil {
			return nil, err
		}
	}
	if update.Parent != nil {
		want := strings.TrimSpace(*update.Parent)
		if want == "" {
			target.Parent = new("")
		} else {
			parent, err := e.findReplayProject(want)
			if err != nil {
				return nil, err
			}
			if parent == nil || !parent.Live() || parent.Status == "ignored" {
				return nil, &TreeError{Code: CodeParentNotFound, Detail: want}
			}
			target.Parent = new(parent.Slug)
		}
	}
	if update.Milestones != nil && update.Milestone != nil {
		return nil, &TreeError{Code: CodeMilestoneInvalid, Detail: "send milestones or milestone, not both"}
	}
	if update.Milestones != nil {
		allocated, err := editMilestones(nil, update.Milestones, nil, "", time.Now())
		if err != nil {
			return nil, err
		}
		if allocated == nil {
			allocated = []Milestone{}
		}
		target.Milestones = &allocated
	}
	if replayCreatesMilestone(update) {
		target.MilestoneID = "m" + opIDReceiptSum(update.OpID)
	}
	if update.Milestone != nil && update.Milestone.Remove {
		id := update.Milestone.ID
		if id == "" {
			return nil, &TreeError{Code: CodeMilestoneInvalid, Detail: "remove needs the milestone's id"}
		}
		project, found, err := e.Store.ProjectStrict(target.Slug)
		if err != nil {
			return nil, err
		}
		if !found || milestoneIndex(project.Milestones, id) < 0 {
			return nil, &TreeError{Code: CodeMilestoneNotFound, Detail: id}
		}
		target.RemovedMilestoneID = id
	}
	return target, nil
}

func (e *Engine) resolveReplayProject(id, name string) (*replayProjectTarget, error) {
	project, err := e.findReplayProject(id)
	if err != nil {
		return nil, err
	}
	if project != nil {
		return &replayProjectTarget{Slug: project.Slug, MustExist: true}, nil
	}
	slug := Slug(cmp.Or(name, id))
	if slug == "" {
		return nil, errors.New("a project needs a name")
	}
	if _, found, err := e.Store.ProjectStrict(slug); err != nil {
		return nil, err
	} else if found {
		return nil, fmt.Errorf("%w: a project with this name already exists; use its id", ErrInvalidProjectSource)
	}
	return &replayProjectTarget{Slug: slug}, nil
}

func (e *Engine) findReplayProject(id string) (*Project, error) {
	if id != "" && SafeID(id) == id {
		project, found, err := e.Store.ProjectStrict(id)
		if err != nil {
			return nil, err
		}
		if found {
			return project, nil
		}
	}
	lookup, err := e.projectLookup(true)
	if err != nil {
		return nil, err
	}
	return lookup.Find(id), nil
}

func (e *Engine) bindReplayProjectLinks(update UserUpdate) *replayProjectLinks {
	if !hasReplayProjectLinks(update) {
		return nil
	}
	bind := func(ids []string) []string {
		return slices.DeleteFunc(slices.Clone(ids), func(id string) bool {
			return id == "" || SafeID(id) != id
		})
	}
	add := slices.DeleteFunc(bind(update.Projects), func(id string) bool {
		_, err := os.Lstat(e.Store.entityPath(KindProject, id))
		return errors.Is(err, os.ErrNotExist)
	})
	return &replayProjectLinks{Add: add, Remove: bind(update.RemoveProjects), Allow: bind(update.AllowProjects)}
}

func hasReplayProjectLinks(update UserUpdate) bool {
	return update.Projects != nil || update.RemoveProjects != nil || update.AllowProjects != nil
}

func replayCreatesMilestone(update UserUpdate) bool {
	return update.Milestone != nil && update.Milestone.ID == "" && !update.Milestone.Remove
}

func (receipt opReplayEntry) hasReplayBindings(kind string, update UserUpdate) bool {
	if target := receipt.ProjectTarget; target != nil && target.AppendSlug != "" {
		if kind != KindProject || !target.MustExist || SafeID(target.AppendSlug) != target.AppendSlug || !update.projectLogOnly() {
			return false
		}
	}
	if kind != KindProject {
		return (receipt.ProjectLinks != nil) == hasReplayProjectLinks(update)
	}
	target := receipt.ProjectTarget
	removing := update.Milestone != nil && update.Milestone.Remove
	return target != nil && target.Slug != "" && SafeID(target.Slug) == target.Slug &&
		(target.Parent != nil) == (update.Parent != nil) &&
		(target.Parent == nil || SafeID(*target.Parent) == *target.Parent) &&
		(target.Milestones != nil) == (update.Milestones != nil) &&
		(target.MilestoneID != "") == replayCreatesMilestone(update) &&
		(target.RemovedMilestoneID == "" && !removing ||
			removing && target.MustExist && target.RemovedMilestoneID != "" && target.RemovedMilestoneID == update.Milestone.ID)
}
