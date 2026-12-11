# Beckon

A small macOS menu bar app that tells you when a Claude Code session is **blocked on you**, and nothing else. Click the notification and you land in that session: the Claude desktop app session, or the exact iTerm2 / Terminal tab.

Claude's built-in notifications also fire when a session has merely gone idle, which trains you to ignore them. Beckon notifies only when Claude cannot continue without you:

| Signal | Source |
|---|---|
| A permission prompt is waiting | `PermissionRequest` hook, `Notification` hook (`permission_prompt`, `elicitation_dialog`) |
| Claude asked you a question or wants plan approval | `PreToolUse` on `AskUserQuestion`, `ExitPlanMode`, the desktop app's "New session / Do it here" offer |
| Claude ended its turn blocked on you | `Stop` hook reads the last line of Claude's final message: `Needs you: …` (a rule Beckon adds to your global `~/.claude/CLAUDE.md`) |

It ignores idle pings (`idle_prompt`), finished turns, headless runs (`claude -p`, Agent SDK), background jobs, and sub-sessions: sessions another session started, `/btw` side chats, and forks of those (the ones the desktop app nests under a parent). A block must last 2 seconds before you're notified, so permission requests that auto mode approves at once never reach you. When you answer, its notification is removed from Notification Center. If you haven't answered after 10 minutes, Beckon reminds you once. When Beckon starts, it reads each session's transcript, so a question, plan or "Needs you:" that was already waiting is caught too.

The menu bar icon is a call: faint while all is quiet, solid with a count when sessions are waiting on you. Click it, or press ⌥⌘B anywhere, for the panel. The panel is as tall as its list and shows every open session (waiting on you first, then working, then idle); click a session or use the arrow keys and Return to go to it. Right-click the icon to quit.

## Install

Needs Go and Xcode (its `actool` compiles the app icon).

```bash
make install
```

This builds `Beckon.app`, copies it to `~/Applications`, adds Beckon's hooks to `~/.claude/settings.json` and its rule to `~/.claude/CLAUDE.md` (backups are saved as `*.bak-beckon`; your other settings and their order are kept), adds it to Login Items so it starts with your Mac, then starts it. Allow notifications when macOS asks, and allow Beckon to control iTerm2 / Terminal the first time you click a terminal session.

The app is signed with your Apple Development identity if you have one (override with `make install SIGN=…`), otherwise ad-hoc. If notifications never show, check `~/Library/Logs/Beckon.log`: `notifications allowed=false` means macOS has Beckon switched off. Turn it on in System Settings → Notifications → Beckon.

Then turn off Claude's own notifications (desktop app settings, and `preferredNotifChannel` in the CLI).

```bash
make uninstall
```

removes the hooks, the CLAUDE.md rule, the login item and the app.

## How it works

One binary does both jobs. The app reads Claude Code's live session list (`~/.claude/sessions/*.json`) every 2 seconds, so every open session shows up, even an idle one or one busy in a long command, and ended ones go away. It reads the desktop app's session records to leave sub-sessions out. Claude Code runs `beckon hook` (async, so it never slows a session) for each hook event; it adds where the session lives (`CLAUDE_CODE_HOST_SESSION_ID` for desktop sessions, `ITERM_SESSION_ID`, the Terminal tty, or the host app's bundle id) and sends the event over `~/.beckon.sock`. The app keeps each session's state, and on click opens `claude://claude.ai/epitaxy/<session>` or selects the terminal tab by its tty via AppleScript. The app and menu bar icons are drawn in `icon.go`; `make` renders them.

## Limits

- macOS only.
- VS Code, Ghostty, Warp and tmux sessions: the app is raised, not the exact tab.
- A permission prompt that was already open when Beckon started is caught only on the session's next event.
- While Beckon runs, ⌥⌘B is Beckon's, so an app that uses ⌥⌘B itself won't get it.
