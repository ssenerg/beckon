package main

import (
	"encoding/json"
	"os"
	"path/filepath"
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
