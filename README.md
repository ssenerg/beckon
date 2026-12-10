# Beckon

A small macOS menu bar app that tells you when a Claude Code session is **blocked on you**, and nothing else. Click the notification and you land in that session: the Claude desktop app session, or the exact iTerm2 / Terminal tab.

Claude's built-in notifications also fire when a session has merely gone idle, which trains you to ignore them. Beckon notifies only when Claude cannot continue without you:

| Signal | Source |
|---|---|
| A permission prompt is waiting | `PermissionRequest` hook, `Notification` hook (`permission_prompt`, `elicitation_dialog`) |
| Claude asked you a question or wants plan approval | `PreToolUse` on `AskUserQuestion`, `ExitPlanMode`, the desktop app's "New session / Do it here" offer |
| Claude ended its turn blocked on you | `Stop` hook reads the last line of Claude's final message: `Needs you: …` (a rule Beckon adds to your global `~/.claude/CLAUDE.md`) |

It ignores idle pings (`idle_prompt`), finished turns, and headless runs (`claude -p`, Agent SDK). A block must last 2 seconds before you're notified, so permission requests that auto mode approves at once never reach you. When you answer, its notification is removed from Notification Center.

The menu bar shows `✻` and the number of sessions waiting on you. Click it for the session panel; right-click to quit.

## Install

Needs Go and Xcode command line tools.

```bash
make install
```

This builds `Beckon.app`, copies it to `~/Applications`, adds Beckon's hooks to `~/.claude/settings.json` and its rule to `~/.claude/CLAUDE.md` (backups are saved as `*.bak-beckon`; your other settings and their order are kept), then starts it. Allow notifications when macOS asks, and allow Beckon to control iTerm2 / Terminal the first time you click a terminal session.

The app is signed with your Apple Development identity if you have one (override with `make install SIGN=…`), otherwise ad-hoc. If notifications never show, check `~/Library/Logs/Beckon.log`: `notifications allowed=false` means macOS has Beckon switched off. Turn it on in System Settings → Notifications → Beckon.

Then turn off Claude's own notifications (desktop app settings, and `preferredNotifChannel` in the CLI).

To start Beckon at login, add it in System Settings → General → Login Items.

```bash
make uninstall
```

removes the hooks, the CLAUDE.md rule and the app.

## How it works

One binary does both jobs. Claude Code runs `beckon hook` (async, so it never slows a session) for each hook event; it adds where the session lives (`CLAUDE_CODE_HOST_SESSION_ID` for desktop sessions, `ITERM_SESSION_ID`, the Terminal tty, or the host app's bundle id) and sends the event over `~/.beckon.sock`. The app keeps each session's state, and on click opens `claude://claude.ai/epitaxy/<session>` or selects the terminal tab via AppleScript.

## Limits

- macOS only.
- VS Code, Ghostty, Warp and tmux sessions: the app is raised, not the exact tab.
- Sessions appear on their first event after Beckon starts; nothing is persisted.
