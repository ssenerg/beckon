package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// regEntry is one live session in Claude Code's own registry,
// ~/.claude/sessions/<pid>.json, kept for desktop and terminal sessions alike.
type regEntry struct {
	PID         int    `json:"pid"`
	SessionID   string `json:"sessionId"`
	Cwd         string `json:"cwd"`
	Kind        string `json:"kind"` // interactive, bg
	Entrypoint  string `json:"entrypoint"`
	HostSession string `json:"hostSessionId"`
	Name        string `json:"name"`
	Status      string `json:"status"`          // busy, idle
	StatusAt    int64  `json:"statusUpdatedAt"` // unix ms
	TTY         string `json:"-"`
}

type registry struct {
	sub map[string]bool // desktop session id → started from another session
	tty map[int]string
}

func newRegistry() *registry { return &registry{sub: map[string]bool{}, tty: map[int]string{}} }

// read lists Claude's live sessions: the ones to show, and the ids of
// sub-sessions (started by another session, or background jobs) to ignore.
func (r *registry) read() (show []regEntry, skip []string) {
	files, _ := filepath.Glob(filepath.Join(claudeDir(), "sessions", "*.json"))
	for _, f := range files {
		var e regEntry
		b, err := os.ReadFile(f)
		if err != nil || json.Unmarshal(b, &e) != nil || e.SessionID == "" || e.PID <= 0 {
			continue
		}
		// shortcut: a recycled pid keeps a dead session listed until Claude prunes its file.
		if syscall.Kill(e.PID, 0) == syscall.ESRCH {
			continue
		}
		if e.Kind == "bg" || strings.HasPrefix(e.Entrypoint, "sdk") || r.isSub(e.HostSession) {
			skip = append(skip, e.SessionID)
			continue
		}
		if e.HostSession == "" {
			e.TTY = r.ttyOf(e.PID)
		}
		show = append(show, e)
	}
	return show, skip
}

// isSub reports whether a desktop session sits under another one in the
// desktop app's sidebar: one started from a session, a /btw side chat, or a
// fork of either.
func (r *registry) isSub(id string) bool { return r.subOf(id, 0) }

func (r *registry) subOf(id string, depth int) bool {
	if id == "" || depth > 10 {
		return false
	}
	if v, ok := r.sub[id]; ok {
		return v
	}
	home, _ := os.UserHomeDir()
	files, _ := filepath.Glob(filepath.Join(home, "Library", "Application Support", "Claude", "claude-code-sessions", "*", "*", id+".json"))
	var d struct {
		SpawnedFrom *struct {
			UserFork bool `json:"userFork"`
			Btw      bool `json:"btw"`
		} `json:"spawnedFrom"`
		ForkedFrom string `json:"forkedFromSessionId"`
	}
	if len(files) == 0 {
		return false // not written yet: ask again next time
	}
	b, err := os.ReadFile(files[0])
	if err != nil || json.Unmarshal(b, &d) != nil {
		return false
	}
	sub := false
	switch {
	case d.SpawnedFrom != nil:
		sub = !d.SpawnedFrom.UserFork || d.SpawnedFrom.Btw // a fork you made yourself stays top level
	case d.ForkedFrom != "":
		sub = r.subOf(d.ForkedFrom, depth+1) // a fork sits where its source sat
	}
	r.sub[id] = sub
	return sub
}

func (r *registry) ttyOf(pid int) string {
	if t, ok := r.tty[pid]; ok {
		return t
	}
	t := ""
	if out, err := exec.Command("ps", "-o", "tty=", "-p", strconv.Itoa(pid)).Output(); err == nil {
		if s := strings.TrimSpace(string(out)); strings.HasPrefix(s, "ttys") {
			t = "/dev/" + s
		}
	}
	r.tty[pid] = t
	return t
}

// projectName names a session's repository: worktrees and subfolders count as their repo.
func projectName(cwd string) string {
	if i := strings.Index(cwd, "/.claude/worktrees/"); i >= 0 {
		cwd = cwd[:i]
	}
	for d := cwd; d != "/" && d != "."; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return filepath.Base(d)
		}
	}
	return filepath.Base(cwd)
}

// transcriptOf finds a session's transcript; session ids are unique across projects.
func transcriptOf(id string) string {
	m, _ := filepath.Glob(filepath.Join(claudeDir(), "projects", "*", id+".jsonl"))
	if len(m) == 0 {
		return ""
	}
	return m[0]
}
