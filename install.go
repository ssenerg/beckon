package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Hooks Beckon listens to. SessionStart and idle notifications are left out on purpose.
var hookSpec = []struct{ event, matcher string }{
	{"UserPromptSubmit", ""},
	{"PreToolUse", "AskUserQuestion|ExitPlanMode|mcp__ccd_session__start_session"},
	{"PermissionRequest", ""},
	{"PostToolUse", ""},
	{"Notification", "permission_prompt|elicitation_dialog"},
	{"Stop", ""},
	{"StopFailure", ""},
	{"SessionEnd", ""},
}

const (
	mdStart = "<!-- beckon:start -->"
	mdEnd   = "<!-- beckon:end -->"
	mdBlock = mdStart + `
## Tell the user when you need them

The user is notified only when a session truly waits on them. Permission prompts and AskUserQuestion are caught automatically; anything else is read from the last line of your final message.

- When you end your turn blocked on the user (you need an answer, a decision, an approval, or a manual step before you can go on), make the last line of your final message ` + "`Needs you: <what you need, in under 80 characters>`" + `.
- Leave it out when the work is done, when a follow-up is optional, or when you only suggest next steps. A false alarm trains the user to ignore it.
` + mdEnd
)

func claudeDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

func install() error   { return setup(true) }
func uninstall() error { return setup(false) }

func setup(on bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	settings := filepath.Join(claudeDir(), "settings.json")
	if err := edit(settings, func(b []byte) ([]byte, error) { return setHooks(b, "'"+exe+"' hook", on) }); err != nil {
		return err
	}
	md := filepath.Join(claudeDir(), "CLAUDE.md")
	if err := edit(md, func(b []byte) ([]byte, error) { return setBlock(b, on), nil }); err != nil {
		return err
	}
	verb := "Removed Beckon from"
	if on {
		verb = "Beckon is wired into"
	}
	fmt.Printf("%s %s and %s (backups: *.bak-beckon).\nRunning sessions pick up the hooks on their next turn; the CLAUDE.md rule applies to new sessions.\n", verb, settings, md)
	if err := setLoginItem(on); err != nil {
		return fmt.Errorf("login item: %w", err)
	}
	return nil
}

// setLoginItem adds Beckon to (or removes it from) System Settings → Login Items.
func setLoginItem(on bool) error {
	auto := application.New(application.Options{Name: "Beckon", LogLevel: slog.LevelError}).Autostart
	if !on {
		return auto.Disable()
	}
	if err := auto.Enable(); err != nil {
		return err
	}
	st, err := auto.Status()
	if err == nil {
		fmt.Printf("Opens at login: %v (%s)\n", st.Enabled, st.Strategy)
	}
	return err
}

// edit rewrites a file through fn, keeping a backup and replacing it atomically.
func edit(path string, fn func([]byte) ([]byte, error)) error {
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	b, err := fn(old)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if bytes.Equal(b, old) {
		return nil
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
		if err := os.WriteFile(path+".bak-beckon", old, mode); err != nil {
			return err
		}
	}
	tmp := path + ".beckon-tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// setHooks adds (on) or removes Beckon's hook groups, keeping every other key and its order.
func setHooks(b []byte, command string, on bool) ([]byte, error) {
	if len(bytes.TrimSpace(b)) == 0 {
		b = []byte("{}")
	}
	top, err := parseObj(b)
	if err != nil {
		return nil, err
	}
	hooks := obj{}
	if raw := top.get("hooks"); raw != nil {
		if hooks, err = parseObj(raw); err != nil {
			return nil, fmt.Errorf("hooks: %w", err)
		}
	}
	for _, h := range hookSpec {
		var groups []json.RawMessage
		if raw := hooks.get(h.event); raw != nil {
			if err := json.Unmarshal(raw, &groups); err != nil {
				return nil, fmt.Errorf("hooks.%s: %w", h.event, err)
			}
		}
		kept := groups[:0]
		for _, g := range groups {
			if !isBeckon(g) {
				kept = append(kept, g)
			}
		}
		if on {
			g := map[string]any{"hooks": []map[string]any{{"type": "command", "command": command, "async": true, "timeout": 5}}}
			if h.matcher != "" {
				g["matcher"] = h.matcher
			}
			kept = append(kept, mustJSON(g))
		}
		if len(kept) == 0 {
			hooks.del(h.event)
		} else {
			hooks.set(h.event, mustJSON(kept))
		}
	}
	if len(hooks) == 0 {
		top.del("hooks")
	} else {
		top.set("hooks", hooks.raw())
	}
	var out bytes.Buffer
	if err := json.Indent(&out, top.raw(), "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

func isBeckon(group json.RawMessage) bool {
	var g struct{ Hooks []struct{ Command string } }
	_ = json.Unmarshal(group, &g)
	for _, h := range g.Hooks {
		if strings.Contains(h.Command, "beckon") && strings.HasSuffix(h.Command, " hook") {
			return true
		}
	}
	return false
}

// setBlock adds (on) or removes Beckon's section of CLAUDE.md.
func setBlock(b []byte, on bool) []byte {
	s := string(b)
	if i := strings.Index(s, mdStart); i >= 0 {
		if j := strings.Index(s[i:], mdEnd); j >= 0 {
			s = strings.TrimRight(s[:i], "\n") + s[i+j+len(mdEnd):]
		}
	}
	s = strings.TrimRight(s, "\n")
	if on {
		if s != "" {
			s += "\n\n"
		}
		s += mdBlock
	}
	if s == "" {
		return nil
	}
	return []byte(s + "\n")
}

// obj is a JSON object that keeps its key order, so editing settings.json
// does not reshuffle the user's file.
type obj []struct {
	k string
	v json.RawMessage
}

func parseObj(b []byte) (obj, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("not a JSON object")
	}
	var o obj
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		o.set(t.(string), v)
	}
	return o, nil
}

func (o obj) get(k string) json.RawMessage {
	for _, f := range o {
		if f.k == k {
			return f.v
		}
	}
	return nil
}

func (o *obj) set(k string, v json.RawMessage) {
	for i := range *o {
		if (*o)[i].k == k {
			(*o)[i].v = v
			return
		}
	}
	*o = append(*o, struct {
		k string
		v json.RawMessage
	}{k, v})
}

func (o *obj) del(k string) {
	for i := range *o {
		if (*o)[i].k == k {
			*o = append((*o)[:i], (*o)[i+1:]...)
			return
		}
	}
}

func (o obj) raw() json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(mustJSON(f.k))
		b.WriteByte(':')
		json.Compact(&b, f.v)
	}
	b.WriteByte('}')
	return b.Bytes()
}

func mustJSON(v any) json.RawMessage {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false) // keep "2>/dev/null" readable in settings.json
	if err := e.Encode(v); err != nil {
		panic(err)
	}
	return bytes.TrimSpace(b.Bytes())
}
