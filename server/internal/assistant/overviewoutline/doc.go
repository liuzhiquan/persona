// Package overviewoutline serves the Overview's direction question outline (#38708): a tree of groups, subgroups,
// questions and task references per direction, read by direction or as a daily feed in five views (all, unread, read,
// active/blocked, cleared). The owner acknowledges conclusions explicitly, clears and restores items, adds chat
// messages by hand and edits every level; automatic summarization goes through Ingest, which never changes a node the
// owner added or edited. The summarization prompt is the owner's: a global default plus per-direction overrides.
// The assistant root only wires Register to its routing seam and store.
//
//persona:layer application
package overviewoutline
