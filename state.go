package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Event is one Claude Code hook payload, plus where the session runs.
type Event struct {
	SessionID            string          `json:"session_id"`
	Name                 string          `json:"hook_event_name"`
	Cwd                  string          `json:"cwd"`
	TranscriptPath       string          `json:"transcript_path"`
	Prompt               string          `json:"prompt"`
	ToolName             string          `json:"tool_name"`
	ToolInput            json.RawMessage `json:"tool_input,omitempty"`
	NotificationType     string          `json:"notification_type"`
	Message              string          `json:"message"`
	LastAssistantMessage string          `json:"last_assistant_message"`
	Where                Where           `json:"where"` // filled by `beckon hook`
}

// Where says how to bring a session to the front.
type Where struct {
	Entrypoint  string `json:"entrypoint,omitempty"`   // CLAUDE_CODE_ENTRYPOINT: cli, claude-desktop, sdk-…
	HostSession string `json:"host_session,omitempty"` // Claude desktop session id (local_…)
	ITerm       string `json:"iterm,omitempty"`        // iTerm2 session unique id
	TTY         string `json:"tty,omitempty"`          // /dev/ttysNNN, for Terminal.app
	TermProgram string `json:"term_program,omitempty"`
	Bundle      string `json:"bundle,omitempty"` // bundle id of the app the session runs in
}

const (
	Working = "working"
	Needs   = "needs" // Claude is blocked on the user
	Done    = "done"  // turn ended, nothing asked
)

type Session struct {
	ID      string    `json:"id"`
	Project string    `json:"project"`
	Surface string    `json:"surface"`
	Status  string    `json:"status"`
	Reason  string    `json:"reason"` // what Claude needs, while Status is Needs
	Prompt  string    `json:"prompt"` // last thing the user asked, as a label
	Since   time.Time `json:"since"`
	Where   Where     `json:"-"`
	// Tool whose answer or approval we wait on: its PostToolUse clears Needs.
	// "*" means any tool, "" means only the user's next prompt.
	waitTool string
}

type Store struct {
	mu       sync.Mutex
	sessions map[string]*Session
}

func NewStore() *Store { return &Store{sessions: map[string]*Session{}} }

// Apply folds one hook event into the store and reports whether the session
// needed the user before and after it.
func (st *Store) Apply(ev Event) (s Session, was, now bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	x := st.sessions[ev.SessionID]
	if x != nil {
		was = x.Status == Needs
	}
	if ev.Name == "SessionEnd" {
		delete(st.sessions, ev.SessionID)
		if x == nil {
			return Session{ID: ev.SessionID}, was, false
		}
		return *x, was, false
	}
	if x == nil {
		x = &Session{ID: ev.SessionID}
		st.sessions[ev.SessionID] = x
	}
	if ev.Cwd != "" {
		x.Project = filepath.Base(ev.Cwd)
	}
	x.Where = ev.Where
	x.Surface = surface(ev.Where)

	switch ev.Name {
	case "UserPromptSubmit":
		x.Prompt = oneLine(ev.Prompt)
		x.set(Working, "", "")
	case "PreToolUse":
		if r := asks(ev); r != "" {
			x.set(Needs, r, ev.ToolName)
		}
	case "PermissionRequest":
		x.set(Needs, strings.TrimSpace("Allow "+ev.ToolName+"? "+toolSummary(ev.ToolInput)), ev.ToolName)
	case "Notification":
		// idle_prompt ("waiting for your input" after a minute) is the false alarm we drop.
		if (ev.NotificationType == "permission_prompt" || ev.NotificationType == "elicitation_dialog") && !was {
			x.set(Needs, ev.Message, "*")
		}
	case "PostToolUse":
		if !was || x.waitTool == "*" || x.waitTool == ev.ToolName {
			x.set(Working, "", "")
		}
	case "Stop":
		if r := needsLine(ev.LastAssistantMessage); r != "" {
			x.set(Needs, r, "")
		} else {
			x.set(Done, "", "")
		}
	case "StopFailure":
		x.set(Done, "Turn failed", "")
	}
	return *x, was, x.Status == Needs
}

func (x *Session) set(status, reason, tool string) {
	if x.Status != status {
		x.Since = time.Now()
	}
	x.Status, x.Reason, x.waitTool = status, oneLine(reason), tool
}

// StillNeeds reports whether the session has been waiting on the user,
// unchanged, since the given moment.
func (st *Store) StillNeeds(id string, since time.Time) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	x := st.sessions[id]
	return x != nil && x.Status == Needs && x.Since.Equal(since)
}

func (st *Store) Get(id string) (Session, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	x := st.sessions[id]
	if x == nil {
		return Session{}, false
	}
	return *x, true
}

// List returns sessions that need the user first, then the newest.
func (st *Store) List() []Session {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]Session, 0, len(st.sessions))
	for _, x := range st.sessions {
		out = append(out, *x)
	}
	rank := map[string]int{Needs: 0, Working: 1, Done: 2}
	sort.Slice(out, func(i, j int) bool {
		if rank[out[i].Status] != rank[out[j].Status] {
			return rank[out[i].Status] < rank[out[j].Status]
		}
		return out[i].Since.After(out[j].Since)
	})
	return out
}

// asks returns what Claude asks when a PreToolUse event is a question to the user.
func asks(ev Event) string {
	var in struct {
		Questions []struct {
			Question string `json:"question"`
		} `json:"questions"`
		Initiation string `json:"initiation"`
		Title      string `json:"title"`
	}
	_ = json.Unmarshal(ev.ToolInput, &in)
	switch ev.ToolName {
	case "AskUserQuestion":
		if len(in.Questions) > 0 && in.Questions[0].Question != "" {
			return in.Questions[0].Question
		}
		return "Claude has a question"
	case "ExitPlanMode":
		return "Review the plan"
	case "mcp__ccd_session__start_session":
		if in.Initiation == "offer" { // the desktop app waits for "New session" or "Do it here"
			return "New session or here? " + in.Title
		}
	}
	return ""
}

func toolSummary(raw json.RawMessage) string {
	var in struct {
		Command  string `json:"command"`
		FilePath string `json:"file_path"`
		URL      string `json:"url"`
	}
	_ = json.Unmarshal(raw, &in)
	switch {
	case in.Command != "":
		return in.Command
	case in.FilePath != "":
		return filepath.Base(in.FilePath)
	}
	return in.URL
}

var needsRe = regexp.MustCompile(`(?i)^[\s>*_]*needs you[*_]*\s*:[*_\s]*(.+?)[*_\s]*$`)

// needsLine finds the "Needs you: …" line the global CLAUDE.md asks Claude to
// end a blocked turn with. Only the last few lines count.
func needsLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for i, seen := len(lines)-1, 0; i >= 0 && seen < 3; i-- {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		seen++
		if m := needsRe.FindStringSubmatch(lines[i]); m != nil {
			return m[1]
		}
	}
	return ""
}

// lastText returns the text of the final assistant message of the current
// turn, read from the end of a session transcript.
func lastText(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	const tail = 1 << 20
	if fi, err := f.Stat(); err == nil && fi.Size() > tail {
		f.Seek(fi.Size()-tail, io.SeekStart)
	}
	b, _ := io.ReadAll(f)
	lines := bytes.Split(b, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var l struct {
			Type        string `json:"type"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(lines[i], &l) != nil || l.IsSidechain {
			continue
		}
		var blocks []struct{ Type, Text string }
		isBlocks := json.Unmarshal(l.Message.Content, &blocks) == nil
		switch l.Type {
		case "assistant":
			var text []string
			for _, bl := range blocks {
				if bl.Type == "text" {
					text = append(text, bl.Text)
				}
			}
			if len(text) > 0 {
				return strings.Join(text, "\n")
			}
		case "user":
			if !isBlocks || len(blocks) == 0 || blocks[0].Type != "tool_result" {
				return "" // reached the user's prompt: this turn ended without text
			}
		}
	}
	return ""
}

func surface(w Where) string {
	switch {
	case w.HostSession != "":
		return "Desktop"
	case w.TermProgram == "iTerm.app":
		return "iTerm"
	case w.TermProgram == "Apple_Terminal":
		return "Terminal"
	case w.TermProgram != "":
		return w.TermProgram
	}
	return "CLI"
}

func oneLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if r := []rune(s); len(r) > 120 {
		s = string(r[:119]) + "…"
	}
	return s
}
