package main

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func sockPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".beckon.sock")
}

// hook forwards one Claude Code hook event (JSON on stdin) to the running app.
// It prints nothing and always exits 0, so it can never disturb a session:
// if Beckon is not running, the event is dropped.
func hook() {
	var ev Event
	if json.NewDecoder(io.LimitReader(os.Stdin, 8<<20)).Decode(&ev) != nil || ev.SessionID == "" {
		return
	}
	if ev.Name == "PostToolUse" {
		ev.ToolInput = nil // can be a whole file; the app only needs the tool name
	}
	ev.Where = Where{
		Entrypoint:  os.Getenv("CLAUDE_CODE_ENTRYPOINT"),
		HostSession: os.Getenv("CLAUDE_CODE_HOST_SESSION_ID"),
		TermProgram: os.Getenv("TERM_PROGRAM"),
		Bundle:      os.Getenv("__CFBundleIdentifier"),
	}
	if _, id, ok := strings.Cut(os.Getenv("ITERM_SESSION_ID"), ":"); ok && os.Getenv("TMUX") == "" {
		ev.Where.ITerm = id
	}
	if ev.Where.TermProgram == "Apple_Terminal" {
		if out, err := exec.Command("ps", "-o", "tty=", "-p", strconv.Itoa(os.Getppid())).Output(); err == nil {
			if tty := strings.TrimSpace(string(out)); strings.HasPrefix(tty, "ttys") {
				ev.Where.TTY = "/dev/" + tty
			}
		}
	}
	c, err := net.DialTimeout("unix", sockPath(), 300*time.Millisecond)
	if err != nil {
		return
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Second))
	json.NewEncoder(c).Encode(ev)
}
