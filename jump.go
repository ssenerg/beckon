package main

import (
	"errors"
	"net/url"
	"os/exec"
	"strings"
)

const itermScript = `on run argv
	tell application "iTerm2"
		repeat with w in windows
			repeat with t in tabs of w
				repeat with s in sessions of t
					if unique id of s is (item 1 of argv) then
						select w
						select t
						select s
						activate
						return
					end if
				end repeat
			end repeat
		end repeat
	end tell
end run`

const terminalScript = `on run argv
	tell application "Terminal"
		repeat with w in windows
			repeat with t in tabs of w
				if tty of t is (item 1 of argv) then
					set selected of t to true
					set index of w to 1
					activate
					return
				end if
			end repeat
		end repeat
	end tell
end run`

// jump brings the window, tab or desktop-app session of a Claude session to the front.
// Values are passed as arguments, never spliced into a script or shell.
func jump(w Where) error {
	switch {
	case strings.HasPrefix(w.HostSession, "local_"):
		return exec.Command("open", "claude://claude.ai/epitaxy/"+url.PathEscape(w.HostSession)).Run()
	case w.ITerm != "":
		return exec.Command("osascript", "-e", itermScript, w.ITerm).Run()
	case w.TTY != "" && w.TermProgram == "Apple_Terminal":
		return exec.Command("osascript", "-e", terminalScript, w.TTY).Run()
	case w.Bundle != "":
		// shortcut: other terminals (VS Code, Ghostty, Warp, tmux) only get their app raised, not the exact tab.
		return exec.Command("open", "-b", w.Bundle).Run()
	}
	return errors.New("beckon does not know where this session runs")
}
