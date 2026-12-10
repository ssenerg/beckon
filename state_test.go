package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestNeedsLine(t *testing.T) {
	for text, want := range map[string]string{
		"Done.\n\nNeeds you: pick A or B":            "pick A or B",
		"Here it is.\n**Needs you:** approve the PR": "approve the PR",
		"x\nNeeds you: run the migration\n\n":        "run the migration",
		"All done, tests pass.":                      "",
		"This needs you: to know\nmore\nlines\nhere": "", // too far from the end
		"": "",
	} {
		if got := needsLine(text); got != want {
			t.Errorf("needsLine(%q) = %q, want %q", text, got, want)
		}
	}
}

// One session's life: only real blocks need the user, and they clear when answered.
func TestApply(t *testing.T) {
	st := NewStore()
	ev := func(name string, mod func(*Event)) (bool, bool, string) {
		e := Event{SessionID: "s1", Name: name, Cwd: "/src/proj"}
		if mod != nil {
			mod(&e)
		}
		s, was, now := st.Apply(e)
		return was, now, s.Status
	}
	steps := []struct {
		name    string
		mod     func(*Event)
		was     bool
		now     bool
		status  string
		comment string
	}{
		{"UserPromptSubmit", func(e *Event) { e.Prompt = "fix the bug" }, false, false, Working, "prompt starts work"},
		{"Notification", func(e *Event) { e.NotificationType = "idle_prompt" }, false, false, Working, "idle ping is ignored"},
		{"PermissionRequest", func(e *Event) { e.ToolName = "Bash"; e.ToolInput = json.RawMessage(`{"command":"rm -rf dist"}`) }, false, true, Needs, "permission blocks"},
		{"PostToolUse", func(e *Event) { e.ToolName = "Read" }, true, true, Needs, "another tool (a background agent) does not clear it"},
		{"PostToolUse", func(e *Event) { e.ToolName = "Bash" }, true, false, Working, "the approved tool ran"},
		{"PreToolUse", func(e *Event) {
			e.ToolName = "AskUserQuestion"
			e.ToolInput = json.RawMessage(`{"questions":[{"question":"Which DB?"}]}`)
		}, false, true, Needs, "question blocks"},
		{"PostToolUse", func(e *Event) { e.ToolName = "AskUserQuestion" }, true, false, Working, "answered"},
		{"Stop", func(e *Event) { e.LastAssistantMessage = "All done." }, false, false, Done, "plain stop is quiet"},
		{"UserPromptSubmit", nil, false, false, Working, ""},
		{"Stop", func(e *Event) { e.LastAssistantMessage = "Plan ready.\nNeeds you: choose A or B" }, false, true, Needs, "marked stop blocks"},
		{"PostToolUse", func(e *Event) { e.ToolName = "Bash" }, true, true, Needs, "background tools don't clear a marked stop"},
		{"UserPromptSubmit", nil, true, false, Working, "the user answered"},
	}
	for i, s := range steps {
		was, now, status := ev(s.name, s.mod)
		if was != s.was || now != s.now || status != s.status {
			t.Fatalf("step %d %s (%s): got was=%v now=%v %s, want was=%v now=%v %s",
				i, s.name, s.comment, was, now, status, s.was, s.now, s.status)
		}
	}
	if s, _ := st.Get("s1"); s.Project != "proj" || s.Surface != "CLI" {
		t.Fatalf("label: %+v", s)
	}
	if _, _, now := st.Apply(Event{SessionID: "s1", Name: "SessionEnd"}); now || len(st.List()) != 0 {
		t.Fatal("SessionEnd should drop the session")
	}
}

func TestLastText(t *testing.T) {
	lines := []string{
		`{"type":"user","message":{"content":"do it"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Sure."}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash"}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"ok"}]}}`,
		`{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"subagent"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Done.\nNeeds you: merge?"}]}}`,
		`{"type":"api-request"}`,
	}
	p := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	if got := lastText(p); got != "Done.\nNeeds you: merge?" {
		t.Fatalf("lastText = %q", got)
	}
	// A turn that ended without text must not reuse the previous turn's text.
	os.WriteFile(p, []byte(strings.Join(append(lines[5:6], `{"type":"user","message":{"content":"next"}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash"}]}}`), "\n")), 0o600)
	if got := lastText(p); got != "" {
		t.Fatalf("lastText across a prompt = %q", got)
	}
}

func TestPending(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.jsonl")
	check := func(name string, idle bool, want string, lines ...string) {
		t.Helper()
		os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
		ev, ok := pending(p, idle)
		got := ""
		if ok {
			got = ev.Name + " " + ev.ToolName + asks(ev) + needsLine(ev.LastAssistantMessage)
		}
		if got != want {
			t.Fatalf("%s: got %q, want %q", name, got, want)
		}
	}
	prompt := `{"type":"user","message":{"content":"go"}}`
	ask := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"AskUserQuestion","input":{"questions":[{"question":"Which one?"}]}}]}}`
	check("open question", false, "PreToolUse AskUserQuestionWhich one?", prompt, ask)
	check("answered question", false, "", prompt, ask, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1"}]}}`)
	check("question from an older turn", false, "", ask, prompt)
	check("running tool", false, "", prompt, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t2","name":"Bash","input":{}}]}}`)
	marked := `{"type":"assistant","message":{"content":[{"type":"text","text":"Done.\nNeeds you: pick a name"}]}}`
	check("marked last message", true, "Stop pick a name", prompt, marked)
	check("marked message while busy", false, "", prompt, marked)
	check("unmarked last message", true, "", prompt, `{"type":"assistant","message":{"content":[{"type":"text","text":"Done."}]}}`)
	check("no transcript", true, "")
}

func TestSetHooksKeepsUserConfig(t *testing.T) {
	in := []byte(`{"model":"opus","hooks":{"Stop":[{"hooks":[{"type":"command","command":"afplay x 2>/dev/null || true"}]}]},"theme":"auto"}`)
	on, err := setHooks(in, "'/A/beckon' hook", true)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := setHooks(on, "'/A/beckon' hook", true)
	if string(again) != string(on) {
		t.Fatal("install is not idempotent")
	}
	s := string(on)
	if strings.Index(s, `"model"`) > strings.Index(s, `"theme"`) || !strings.Contains(s, "2>/dev/null") ||
		strings.Count(s, "beckon' hook") != len(hookSpec) || !strings.Contains(s, "afplay") {
		t.Fatalf("bad install output:\n%s", s)
	}
	off, _ := setHooks(on, "", false)
	if strings.Contains(string(off), "beckon") || !strings.Contains(string(off), "afplay") {
		t.Fatalf("bad uninstall output:\n%s", off)
	}
}

func TestSetBlock(t *testing.T) {
	user := "# Rules\n\nBe nice.\n"
	on := setBlock([]byte(user), true)
	if string(setBlock(on, true)) != string(on) || !strings.Contains(string(on), "Needs you:") {
		t.Fatalf("install block:\n%s", on)
	}
	if got := string(setBlock(on, false)); got != user {
		t.Fatalf("uninstall left %q", got)
	}
}

func TestRegistryAndSync(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sessions := filepath.Join(home, ".claude", "sessions")
	meta := filepath.Join(home, "Library", "Application Support", "Claude", "claude-code-sessions", "acct", "org")
	os.MkdirAll(sessions, 0o700)
	os.MkdirAll(meta, 0o700)
	me := os.Getpid()
	for name, body := range map[string]string{
		"1.json": `{"pid":` + itoa(me) + `,"sessionId":"top","cwd":"/src/app/.claude/worktrees/x","kind":"interactive","entrypoint":"claude-desktop","hostSessionId":"local_top","name":"App work","status":"busy"}`,
		"2.json": `{"pid":` + itoa(me) + `,"sessionId":"child","kind":"interactive","entrypoint":"claude-desktop","hostSessionId":"local_child","status":"busy"}`,
		"3.json": `{"pid":` + itoa(me) + `,"sessionId":"job","kind":"bg","entrypoint":"cli","status":"busy"}`,
		"4.json": `{"pid":99999999,"sessionId":"dead","kind":"interactive","entrypoint":"cli","status":"idle"}`,
		"5.json": `{"pid":` + itoa(me) + `,"sessionId":"refork","kind":"interactive","entrypoint":"claude-desktop","hostSessionId":"local_refork","status":"idle"}`,
		"6.json": `{"pid":` + itoa(me) + `,"sessionId":"mine","kind":"interactive","entrypoint":"claude-desktop","hostSessionId":"local_mine","status":"idle"}`,
	} {
		os.WriteFile(filepath.Join(sessions, name), []byte(body), 0o600)
	}
	os.WriteFile(filepath.Join(meta, "local_child.json"), []byte(`{"spawnedFrom":{"sessionId":"local_top"}}`), 0o600)
	os.WriteFile(filepath.Join(meta, "local_top.json"), []byte(`{"title":"App work"}`), 0o600)
	// a fork of a sub-session stays nested; a fork the user made of a top-level session does not
	os.WriteFile(filepath.Join(meta, "local_refork.json"), []byte(`{"forkedFromSessionId":"local_child"}`), 0o600)
	os.WriteFile(filepath.Join(meta, "local_mine.json"), []byte(`{"spawnedFrom":{"sessionId":"local_top","userFork":true},"forkedFromSessionId":"local_top"}`), 0o600)

	show, skip := newRegistry().read()
	slices.SortFunc(show, func(a, b regEntry) int { return strings.Compare(a.SessionID, b.SessionID) })
	slices.Sort(skip)
	if len(show) != 2 || show[0].SessionID != "mine" || show[1].SessionID != "top" || strings.Join(skip, ",") != "child,job,refork" {
		t.Fatalf("show=%+v skip=%v", show, skip)
	}
	show = show[1:]

	st := NewStore()
	st.Sync(show, skip)
	if s, _ := st.Get("top"); s.Status != Working || s.Title != "App work" || s.Project != "app" || s.Surface != "Desktop" {
		t.Fatalf("synced session: %+v", s)
	}
	if shown, skipped := st.Known("child"); shown || !skipped {
		t.Fatal("a sub-session must be skipped")
	}
	st.Apply(Event{SessionID: "top", Name: "Stop", LastAssistantMessage: "Needs you: pick one"})
	show[0].Status = "idle"
	st.Sync(show, skip)
	if s, _ := st.Get("top"); s.Status != Needs {
		t.Fatal("the registry must not clear needs-you")
	}
	st.Sync(nil, nil)
	if len(st.List()) != 0 {
		t.Fatal("an ended session must be dropped")
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
