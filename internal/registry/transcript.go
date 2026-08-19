package registry

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Usage is what the transcript yields for the status bar: total output
// tokens this session, the current context size (the last main-loop API
// call's input side), and the model that call ran on.
type Usage struct {
	OutTokens int64
	CtxTokens int64
	Model     string
}

// maxReadPerPoll bounds one tail step so a huge pre-existing transcript is
// digested over a few polls instead of stalling one.
const maxReadPerPoll = 4 << 20

type tailState struct {
	offset int64
	usage  Usage
}

// Tailer incrementally reads Claude Code's append-only transcript JSONL
// files by byte offset — the CLI's own pattern for following them. Like the
// session registry, this is optional enrichment: any failure yields zeros.
type Tailer struct {
	projectsDir string
	sessions    map[string]*tailState
}

func NewTailer(projectsDir string) *Tailer {
	return &Tailer{projectsDir: projectsDir, sessions: make(map[string]*tailState)}
}

// TranscriptPath maps (cwd, sessionId) onto the transcript file: project
// directories are the absolute cwd with every '/' replaced by '-'.
func (t *Tailer) TranscriptPath(cwd, sessionID string) string {
	if t.projectsDir == "" || cwd == "" || sessionID == "" {
		return ""
	}
	return filepath.Join(t.projectsDir, strings.ReplaceAll(cwd, "/", "-"), sessionID+".jsonl")
}

// Usage advances the tail for one session and returns its running totals.
func (t *Tailer) Usage(cwd, sessionID string) Usage {
	path := t.TranscriptPath(cwd, sessionID)
	if path == "" {
		return Usage{}
	}
	st, ok := t.sessions[sessionID]
	if !ok {
		st = &tailState{}
		t.sessions[sessionID] = st
	}

	f, err := os.Open(path)
	if err != nil {
		return st.usage
	}
	defer func() { _ = f.Close() }()

	if _, err := f.Seek(st.offset, 0); err != nil {
		return st.usage
	}
	buf := make([]byte, maxReadPerPoll)
	n, _ := f.Read(buf)
	if n <= 0 {
		return st.usage
	}
	chunk := buf[:n]
	// Only complete lines advance the offset; a torn tail is re-read next poll.
	last := bytes.LastIndexByte(chunk, '\n')
	if last < 0 {
		return st.usage
	}
	chunk = chunk[:last+1]
	st.offset += int64(len(chunk))

	for _, line := range bytes.Split(chunk, []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		var rec struct {
			Type        string `json:"type"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				Model string `json:"model"`
				Usage struct {
					InputTokens        int64 `json:"input_tokens"`
					OutputTokens       int64 `json:"output_tokens"`
					CacheReadInput     int64 `json:"cache_read_input_tokens"`
					CacheCreationInput int64 `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &rec) != nil || rec.Type != "assistant" {
			continue
		}
		u := rec.Message.Usage
		st.usage.OutTokens += u.OutputTokens
		// Context size and model reflect the latest top-level call; subagent
		// (sidechain) calls have their own contexts and may run other models.
		if !rec.IsSidechain {
			if in := u.InputTokens + u.CacheReadInput + u.CacheCreationInput; in > 0 {
				st.usage.CtxTokens = in
			}
			if rec.Message.Model != "" {
				st.usage.Model = rec.Message.Model
			}
		}
	}
	return st.usage
}

// Forget drops tail state for sessions no longer hosted.
func (t *Tailer) Forget(sessionID string) {
	delete(t.sessions, sessionID)
}
