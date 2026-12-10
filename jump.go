package main

import (
	"errors"
	"net/url"
	"os/exec"
	"strings"
)

// Both scripts select the tab whose tty matches and print "ok". They never
// launch a terminal that isn't running.
const itermScript = `on run argv
	if application "iTerm2" is not running then return "no"
	tell application "iTerm2"
		repeat with w in windows
			repeat with t in tabs of w
				repeat with s in sessions of t
					if tty of s is (item 1 of argv) then
						select w
						select t
						select s
						activate
						return "ok"
					end if
				end repeat
			end repeat
		end repeat
	end tell
	return "no"
end run`

const terminalScript = `on run argv
	if application "Terminal" is not running then return "no"
	tell application "Terminal"
		repeat with w in windows
			repeat with t in tabs of w
				if tty of t is (item 1 of argv) then
					set selected of t to true
					set index of w to 1
					activate
					return "ok"
				end if
			end repeat
		end repeat
	end tell
	return "no"
end run`

// jump brings the desktop-app session or the terminal tab of a Claude session to the front.
// Values are passed as arguments, never spliced into a script or shell.
func jump(w Where) error {
	if strings.HasPrefix(w.HostSession, "local_") {
		return exec.Command("open", "claude://claude.ai/epitaxy/"+url.PathEscape(w.HostSession)).Run()
	}
	if w.TTY != "" {
		scripts := []string{itermScript, terminalScript}
		if w.TermProgram == "Apple_Terminal" {
			scripts = scripts[1:]
		}
		for _, s := range scripts {
			if out, _ := exec.Command("osascript", "-e", s, w.TTY).Output(); strings.TrimSpace(string(out)) == "ok" {
				return nil
			}
		}
	}
	if w.Bundle != "" {
		// shortcut: VS Code, Ghostty, Warp and tmux only get their app raised, not the exact tab.
		return exec.Command("open", "-b", w.Bundle).Run()
	}
	return errors.New("beckon does not know where this session runs")
}
