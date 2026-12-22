package transcript

import (
	"bytes"
	"encoding/json"
	"os"
)

var (
	byteNewline, byteCwdKey, byteTypeUser, byteTypePerm, byteTypeUserMsg = []byte{'\n'}, []byte(`"cwd"`), []byte(`"type":"user"`), []byte(`"type":"permission-mode"`), []byte(`"type":"UserMessage"`)
	byteIsSidechain, byteTeamName, byteAgentName                         = []byte(`"isSidechain"`), []byte(`"teamName"`), []byte(`"agentName"`)
)

// ClaudeLineAgentIntroduced reports whether a Claude Code transcript line belongs to an Agent-introduced session
// (sidechain, team, or named subagent).
func ClaudeLineAgentIntroduced(line []byte) bool {
	if !bytes.Contains(line, byteIsSidechain) && !bytes.Contains(line, byteTeamName) && !bytes.Contains(line, byteAgentName) {
		return false
	}
	var h struct {
		IsSidechain         bool
		TeamName, AgentName string
	}
	return json.Unmarshal(line, &h) == nil && (h.IsSidechain || h.TeamName != "" || h.AgentName != "")
}

// ReadHead reads a transcript's head up to its first prompt, returning the parsed Meta, the first directory its lines
// name (start, since head.Cwd moves with subsequent cwd updates), and whether the transcript was Agent-introduced.
//
// The first prompt is usually in the first 32 KB; Codex rollouts put instructions first so up to 256 KB is read while
// no prompt has turned up. For Claude transcripts whose first prompt sits near the end of 32 KB, ReadHead grows once
// to 64 KB if fewer than 8 complete lines follow so host environment/tool attachments right after the first prompt are
// still observed.
func ReadHead(f *os.File) (head Meta, start string, agentIntroduced bool) {
	buf := make([]byte, 32*1024)
	nr, _ := f.ReadAt(buf, 0)
	for {
		var afterFirst int
		head, start, agentIntroduced, afterFirst = ParseHeadBytes(buf[:nr])
		needMoreAttachments := !head.Codex && head.FirstUser != "" &&
			head.Surface != SurfaceDesktop && head.Surface != SurfaceT3Code &&
			afterFirst < 8 && nr == len(buf) && len(buf) < 64*1024
		if (head.FirstUser != "" && !needMoreAttachments) || nr < len(buf) || len(buf) >= 256*1024 {
			if !head.Codex && !agentIntroduced && nr == len(buf) && bytes.IndexByte(buf[:nr], '\n') < 0 {
				big := make([]byte, 2<<20)
				if bn, _ := f.ReadAt(big, 0); bn > nr {
					line, _, _ := bytes.Cut(big[:bn], byteNewline)
					agentIntroduced = ClaudeLineAgentIntroduced(line)
				}
			}
			break
		}
		buf = make([]byte, len(buf)*2)
		nr, _ = f.ReadAt(buf, 0)
	}
	return head, start, agentIntroduced
}

// ParseHeadBytes parses a prefix of a transcript file up to the first user prompt, plus up to 8 following lines on
// Claude transcripts when looking for structured host attachments (such as T3 Code environment/tool metadata).
func ParseHeadBytes(b []byte) (head Meta, start string, agentIntroduced bool, afterFirst int) {
	for len(b) > 0 {
		var line []byte
		var foundNewline bool
		line, b, foundNewline = bytes.Cut(b, byteNewline)
		if len(line) == 0 {
			continue
		}
		if bytes.Contains(line, byteCwdKey) || bytes.Contains(line, byteTypeUser) ||
			bytes.Contains(line, byteTypePerm) || bytes.Contains(line, byteTypeUserMsg) {
			if !head.Codex && !agentIntroduced && ClaudeLineAgentIntroduced(line) {
				agentIntroduced = true
			}
			ParseLine(0, line, &head)
			if start == "" {
				start = head.Cwd
			}
			if head.FirstUser != "" {
				if !head.Codex && head.Surface != SurfaceDesktop && head.Surface != SurfaceT3Code {
					for len(b) > 0 && afterFirst < 8 {
						var next []byte
						next, b, foundNewline = bytes.Cut(b, byteNewline)
						if len(next) == 0 {
							continue
						}
						// Only count complete lines when deciding whether more head bytes may hold attachments.
						if foundNewline {
							afterFirst++
						}
						if T3CodeClaudeLine(next) {
							head.Surface = SurfaceT3Code
							break
						}
					}
				}
				break
			}
		} else if !head.Codex && head.Surface != SurfaceDesktop && head.Surface != SurfaceT3Code &&
			T3CodeClaudeLine(line) {
			head.Surface = SurfaceT3Code
		}
	}
	return head, start, agentIntroduced, afterFirst
}
