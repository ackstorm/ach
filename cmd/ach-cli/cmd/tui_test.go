// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ackstorm/ach/internal/cli/render"
	"github.com/ackstorm/ach/internal/cli/state"
)

// tuiFake is a model over canned data: two global Environments and one in the
// folder, with the commands the view runs recorded in ran.
type tuiFake struct {
	ran       [][]string
	asked     []string // the server requests of a load, in order
	serverErr error    // what the first of them answers
	checkErr  error
}

func (f *tuiFake) deps() tuiDeps {
	installed := func() ([]tuiEnv, *statusContext, error) {
		cost := contextCost{instructions: 3000, skills: 1000}
		envs := []tuiEnv{
			{statusEnv: &statusEnv{Name: "ackstorm", Scope: scopeGlobal, Targets: []string{"claude-code", "pi"},
				Items: []statusItem{
					{Kind: "mcp", Name: "mcp-artifact", Targets: []string{"claude-code", "pi"}},
					{Kind: "plugin", Name: "ach-memory", Targets: []string{"claude-code"}},
				},
				Context: cost},
				costs: []tuiItemCost{{"instruction", "ackstorm", 3000}, {"plugin", "ach-memory", 1000}}},
			{statusEnv: &statusEnv{Name: "team-run", Scope: scopeGlobal, Targets: []string{"claude-code"}}},
			{statusEnv: &statusEnv{Name: "tools-k8s-ro", Scope: scopeProject, Targets: []string{"claude-code", "codex"},
				Items:  []statusItem{{Kind: "mcp", Name: "mcp-aws-eks", Targets: []string{"claude-code", "codex"}}},
				Edited: []string{".claude/skills/x/SKILL.md"}}},
		}
		total := &statusContext{Target: "claude-code", Tokens: 4000, Global: map[string]int{"ackstorm": 4000}}
		return envs, total, nil
	}
	// Like the client, once per process.
	warned := false
	warning := func() string {
		if warned {
			return ""
		}
		warned = true
		return "ach-cli 1.0.0 is older than the server (1.0.1)"
	}
	return tuiDeps{
		cwd:       "/work",
		installed: installed,
		check: func(context.Context, []tuiEnv) ([]*statusEnv, error) {
			f.asked = append(f.asked, "check")
			if f.checkErr != nil {
				return nil, f.checkErr
			}
			upToDate := &statusServer{State: serverUpToDate}
			return []*statusEnv{
				{Name: "ackstorm", Scope: scopeGlobal, Server: &statusServer{State: serverChanged, Changes: []statusChange{
					{Op: "+", Kind: "model", Name: "ackstorm.savvy"},
					{Op: "~", Kind: "plugin", Name: "ach-memory"}}}},
				{Name: "team-run", Scope: scopeGlobal, Server: upToDate},
				{Name: "tools-k8s-ro", Scope: scopeProject, Server: upToDate},
			}, nil
		},
		environments: func(context.Context) ([]render.EnvView, string, string, error) {
			f.asked = append(f.asked, "environments")
			if f.serverErr != nil {
				return nil, "", "", f.serverErr
			}
			return []render.EnvView{
				{Name: "ackstorm", Description: "Baseline for all."},
				{Name: "tools-aws-ro", Description: "AWS read-only."},
				{Name: "tools-drive-ro", Description: "Google Drive."},
			}, "work", warning(), nil
		},
		describe: func(_ context.Context, name string) (*render.HydrateView, error) {
			return &render.HydrateView{Runtime: render.BlockView{MCPServers: []render.RuntimeItem{{ID: "mcp-of-" + name}}}}, nil
		},
		mcpServers: func(context.Context) ([]runtimeTarget, error) {
			f.asked = append(f.asked, "servers")
			return []runtimeTarget{
				{Name: "mcp-artifact"}, {Name: "mcp-aws-eks"}, {Name: "mcp-gitlab"}, {Name: "mcp-google-drive"},
			}, nil
		},
		mcpTools: func(_ context.Context, server string) ([]*mcp.Tool, error) {
			if server == "mcp-gitlab" {
				return nil, errMCPAuthRequired
			}
			return []*mcp.Tool{{Name: server + ".list_things", Description: "Lists things."}}, nil
		},
		detected: func() []string { return []string{"codex"} },
		run: func(args []string) (string, error) {
			f.ran = append(f.ran, args)
			return "    Finished " + strings.Join(args, " ") + "\n", nil
		},
		interactive: func(args []string) *exec.Cmd { return exec.Command("true") },
	}
}

// tuiStart is the model after its first load, on a 120 by 40 terminal.
func tuiStart(t *testing.T, f *tuiFake) tuiModel {
	t.Helper()
	m := newTUIModel(f.deps())
	m.settle = 0
	return tuiDrain(m, append([]tea.Msg{tea.WindowSizeMsg{Width: 120, Height: 40}}, tuiMsgs(m.Init())...)...)
}

// tuiDrain feeds msgs to m, then every message its commands produce.
func tuiDrain(m tea.Model, msgs ...tea.Msg) tuiModel {
	for len(msgs) > 0 {
		var cmd tea.Cmd
		m, cmd = m.Update(msgs[0])
		msgs = append(msgs[1:], tuiMsgs(cmd)...)
	}
	return m.(tuiModel)
}

func tuiMsgs(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		return []tea.Msg{msg}
	}
	var out []tea.Msg
	for _, c := range batch {
		out = append(out, tuiMsgs(c)...)
	}
	return out
}

// tuiPress types keys: a name ("enter", "down", "esc", "space") or one character.
func tuiPress(m tuiModel, keys ...string) tuiModel {
	named := map[string]tea.KeyPressMsg{
		"enter": {Code: tea.KeyEnter}, "esc": {Code: tea.KeyEscape}, "down": {Code: tea.KeyDown},
		"up": {Code: tea.KeyUp}, "space": {Code: tea.KeySpace, Text: " "},
	}
	for _, k := range keys {
		msg, ok := named[k]
		if !ok {
			msg = tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
		}
		m = tuiDrain(m, msg)
	}
	return m
}

func tuiScreen(m tuiModel) string { return ansi.Strip(m.render()) }

func tuiWant(t *testing.T, m tuiModel, wants ...string) {
	t.Helper()
	screen := tuiScreen(m)
	for _, w := range wants {
		if !strings.Contains(screen, w) {
			t.Errorf("screen lacks %q:\n%s", w, screen)
		}
	}
}

func TestTUI_Installed(t *testing.T) {
	m := tuiStart(t, &tuiFake{})
	tuiWant(t, m,
		"GLOBAL", "THIS FOLDER", "profile work",
		"↓ ackstorm     claude-code pi       4.0k   2 changes on the server",
		"✓ team-run     claude-code             -   up to date",
		"! tools-k8s-ro claude-code codex       -   1 file edited here",
		"~4.0k tokens in every session started here",
		"ach-cli 1.0.0 is older than the server (1.0.1)",
		"ran  ach-cli environment status")
	for _, line := range strings.Split(tuiScreen(m), "\n") {
		if w := ansi.StringWidth(line); w > 120 {
			t.Errorf("line is %d wide, the terminal 120: %q", w, line)
		}
	}
	lines := strings.Split(tuiScreen(m), "\n")
	for i, line := range lines {
		if !strings.Contains(line, "GLOBAL") && !strings.Contains(line, "THIS FOLDER") {
			continue
		}
		if strings.Trim(lines[i-1], "│ ") != "" || strings.Trim(lines[i+1], "│ ") != "" {
			t.Errorf("no blank line around %q:\n%s", strings.Trim(line, "│ "), tuiScreen(m))
		}
	}
	if got := strings.Count(tuiScreen(m), "\n") + 1; got != 40 {
		t.Errorf("screen is %d lines, the terminal 40", got)
	}
}

func TestTUI_SaysItIsReadingBeforeTheFirstLoad(t *testing.T) {
	m := tuiDrain(newTUIModel((&tuiFake{}).deps()), tea.WindowSizeMsg{Width: 120, Height: 40})
	for _, tab := range []string{"1", "4"} {
		screen := tuiScreen(tuiPress(m, tab))
		if !strings.Contains(screen, "reading what is installed…") || strings.Contains(screen, "Nothing is installed") {
			t.Errorf("tab %s before the first load:\n%s", tab, screen)
		}
	}
}

func TestTUI_OpenAndUpdate(t *testing.T) {
	f := &tuiFake{}
	m := tuiPress(tuiStart(t, f), "enter")
	tuiWant(t, m,
		"ackstorm · global · claude-code, pi", "Baseline for all.",
		"+ model       ackstorm.savvy", "~ plugin      ach-memory",
		"mcp          mcp-artifact        ✓       ✓",
		"plugin       ach-memory          ✓       -",
		"~4.0k tokens (instructions 3.0k, skill descriptions 1.0k)",
		"u runs  ach-cli environment install ackstorm -g")
	m = tuiPress(m, "u")
	if want := [][]string{{"environment", "install", "ackstorm", "-g"}}; !reflect.DeepEqual(f.ran, want) {
		t.Fatalf("ran %v, want %v", f.ran, want)
	}
	tuiWant(t, m, "Output · finished", "$ ach-cli environment install ackstorm -g",
		"Finished environment install ackstorm -g")
}

func TestTUI_RunningCommandShowsItIsWorking(t *testing.T) {
	started, _ := tuiStart(t, &tuiFake{}).runCommands([]string{"environment", "install", "ackstorm", "-g"})
	m := started.(tuiModel)
	tuiWant(t, m, "Output · working", "⠋ Working… 0s", "$ ach-cli environment install ackstorm -g", "no key needed",
		"keys are off until it finishes")
	for _, k := range []string{"u", "U", "enter", "2"} {
		next, cmd := m.Update(tea.KeyPressMsg{Code: []rune(k)[0], Text: k})
		if cmd != nil || next.(tuiModel).tab != tabInstalled {
			t.Errorf("key %q acted while a command runs", k)
		}
	}
	for range 12 {
		next, tick := m.Update(tuiSpinMsg{})
		if tick == nil {
			t.Fatal("the working mark stopped turning while the command runs")
		}
		m = next.(tuiModel)
	}
	tuiWant(t, m, "⠹ Working… 1s")
	if n := strings.Count(tuiScreen(tuiPress(m, "4")), "Working"); n != 1 {
		t.Errorf("want one working mark on every tab, got %d:\n%s", n, tuiScreen(tuiPress(m, "4")))
	}
	done, _ := m.Update(tuiRanMsg{out: "failed: exit status 1\n", failed: true})
	m = done.(tuiModel)
	tuiWant(t, m, "Output · failed", "failed: exit status 1")
	if _, tick := m.Update(tuiSpinMsg{}); tick != nil || strings.Contains(tuiScreen(m), "Working") {
		t.Errorf("still working after the command ended:\n%s", tuiScreen(m))
	}
}

func TestTUI_UpdateAllRunsOneHydratePerScope(t *testing.T) {
	f := &tuiFake{}
	tuiPress(tuiStart(t, f), "U")
	if want := [][]string{{"environment", "install", "-g"}, {"environment", "install"}}; !reflect.DeepEqual(f.ran, want) {
		t.Fatalf("ran %v, want %v", f.ran, want)
	}
}

func TestTUI_FindAndHydrate(t *testing.T) {
	f := &tuiFake{}
	m := tuiPress(tuiStart(t, f), "2", "/", "a", "w", "s")
	tuiWant(t, m, "/ aws_", "○ tools-aws-ro", "1 of 3", "tools-aws-ro · not installed",
		"MCP servers   mcp-of-tools-aws-ro")
	if strings.Contains(tuiScreen(m), "tools-drive-ro") {
		t.Errorf("the filter kept tools-drive-ro:\n%s", tuiScreen(m))
	}
	m = tuiPress(m, "enter", "enter")
	tuiWant(t, m, "Install tools-aws-ro", "(•) this folder   /work", "[x] codex", "[ ] claude-code",
		"enter runs  ach-cli environment install tools-aws-ro --target codex")
	// Rows: this folder, global, then the tools in name order.
	m = tuiPress(m, "down", "space", "down", "down", "space")
	tuiWant(t, m, "(•) global", "[x] claude-code")
	tuiPress(m, "enter")
	want := [][]string{{"environment", "install", "tools-aws-ro", "--target", "claude-code,codex", "-g"}}
	if !reflect.DeepEqual(f.ran, want) {
		t.Fatalf("ran %v, want %v", f.ran, want)
	}
}

func TestTUI_SpaceChoosesSeveralEnvironments(t *testing.T) {
	f := &tuiFake{}
	m := tuiPress(tuiStart(t, f), "2", "down", "space", "down", "space", "up", "up")
	tuiWant(t, m, "◉ tools-aws-ro", "◉ tools-drive-ro", "✓ ackstorm")
	m = tuiPress(m, "enter")
	tuiWant(t, m, "Install tools-aws-ro, tools-drive-ro",
		"enter runs  ach-cli environment install tools-aws-ro --target codex  and 1 more")
	m = tuiPress(m, "enter")
	want := [][]string{
		{"environment", "install", "tools-aws-ro", "--target", "codex"},
		{"environment", "install", "tools-drive-ro", "--target", "codex"},
	}
	if !reflect.DeepEqual(f.ran, want) {
		t.Fatalf("ran %v, want %v", f.ran, want)
	}
	if strings.Contains(tuiScreen(tuiPress(m, "2")), "◉ tools") {
		t.Errorf("the choice outlived its hydrate:\n%s", tuiScreen(m))
	}
}

func TestTUI_FormNeedsATool(t *testing.T) {
	f := &tuiFake{}
	m := tuiPress(tuiStart(t, f), "2", "down", "enter")
	// codex is ticked as the tool found in the folder; untick it.
	m = tuiPress(m, "down", "down", "down", "down", "space", "enter")
	tuiWant(t, m, "Install tools-aws-ro", "tick at least one tool")
	if len(f.ran) != 0 {
		t.Fatalf("ran %v with no tool ticked", f.ran)
	}
}

func TestTUI_MCPServers(t *testing.T) {
	m := tuiPress(tuiStart(t, &tuiFake{}), "3")
	tuiWant(t, m, "IN THIS FOLDER'S SESSIONS", "mcp-artifact         1 tool  ackstorm", "mcp-aws-eks",
		"NOT INSTALLED HERE", "mcp-artifact · 1 tool", "list_things  Lists things.")
	// The list is longer than the hydrated Environments: the cursor walks past them.
	m = tuiPress(m, "down", "down")
	tuiWant(t, m, "mcp-gitlab          sign in", "This server needs you to sign in. Press l.",
		"ach-cli mcp describe mcp-gitlab")
	tuiPress(m, "down", "down", "down")
}

func TestTUI_Context(t *testing.T) {
	m := tuiPress(tuiStart(t, &tuiFake{}), "4")
	tuiWant(t, m, "ackstorm (global)", "3.0k", "1.0k", "~4.0k tokens in every session started here",
		"ackstorm · what costs it", "instruction  ackstorm", "plugin       ach-memory")
	m = tuiPress(m, "down")
	tuiWant(t, m, "team-run · what costs it", "Nothing from this Environment loads into every session.")
}

func TestTUI_ServerNotReachedKeepsLocalState(t *testing.T) {
	f := &tuiFake{serverErr: errors.New("no profile configured; run `ach-cli login`")}
	m := tuiStart(t, f)
	tuiWant(t, m, "server not reached · s sign in", "· ackstorm", "not checked", "! tools-k8s-ro", "1 file edited here")
	tuiWant(t, tuiPress(m, "2"), "no profile configured; run `ach-cli login`")
	for _, tab := range []string{"1", "2", "3", "4"} {
		if keys, _ := tuiPress(m, tab).footer(); !strings.Contains(ansi.Strip(keys), "s sign in") {
			t.Errorf("tab %s: the keys lack the sign-in key: %q", tab, ansi.Strip(keys))
		}
	}
	if keys, _ := tuiStart(t, &tuiFake{}).footer(); strings.Contains(ansi.Strip(keys), "sign in") {
		t.Errorf("the keys offer a sign-in with the server reached: %q", ansi.Strip(keys))
	}
	if !reflect.DeepEqual(f.asked, []string{"environments"}) {
		t.Errorf("asked %v after the first request failed", f.asked)
	}
}

// The client prints its version warning on the first response of the process:
// that one must be the request whose warning the view keeps.
func TestTUI_LoadAsksTheServerInTurn(t *testing.T) {
	f := &tuiFake{}
	m := tuiStart(t, f)
	if want := []string{"environments", "check", "servers"}; !reflect.DeepEqual(f.asked, want) {
		t.Fatalf("asked %v, want %v", f.asked, want)
	}
	// A later load carries no warning: the first one stays.
	tuiWant(t, tuiPress(m, "u"), "ach-cli 1.0.0 is older than the server (1.0.1)")
}

func TestTUI_FailedCheckDoesNotHideBehindALaterAnswer(t *testing.T) {
	m := tuiStart(t, &tuiFake{checkErr: errors.New("gateway timeout")})
	tuiWant(t, m, "server not reached", "not checked")
	tuiWant(t, tuiPress(m, "3"), "gateway timeout")
	// What did load stays on screen.
	tuiWant(t, tuiPress(m, "2"), "gateway timeout", "○ tools-aws-ro")
}

func TestTUICommand_DropsTheVariablesThatStandInForItsArguments(t *testing.T) {
	t.Setenv("ACH_ENVIRONMENT", "tools-aws-ro")
	t.Setenv("ACH_TARGET", "codex")
	t.Setenv("ACH_URL", "https://ach.example")
	env := strings.Join(tuiCommand(t.TempDir(), []string{"environment", "install"}).Env, "\n")
	if strings.Contains(env, "ACH_ENVIRONMENT=") || strings.Contains(env, "ACH_TARGET=") {
		t.Errorf("the command inherits ACH_ENVIRONMENT or ACH_TARGET")
	}
	if !strings.Contains(env, "ACH_URL=https://ach.example") {
		t.Errorf("the command lost the rest of the environment")
	}
}

func TestTUI_SmallTerminal(t *testing.T) {
	m := tuiDrain(tuiStart(t, &tuiFake{}), tea.WindowSizeMsg{Width: 60, Height: 20})
	for _, keys := range [][]string{{}, {"enter"}, {"esc", "2"}, {"enter"}, {"esc", "3"}, {"4"}} {
		m = tuiPress(m, keys...)
		lines := strings.Split(tuiScreen(m), "\n")
		if len(lines) != 20 {
			t.Errorf("after %v the screen is %d lines, the terminal 20", keys, len(lines))
		}
		for _, line := range lines {
			if w := ansi.StringWidth(line); w > 60 {
				t.Errorf("after %v a line is %d wide, the terminal 60: %q", keys, w, line)
			}
		}
	}
	// The state stays readable: the tools are counted instead of named.
	tuiWant(t, tuiPress(m, "1"), "2 tools", "2 changes on the server")
}

func TestTUIInstalled_ReadsGlobalAndFolderState(t *testing.T) {
	dir := writeListState(t, `{"schemaVersion":"3","environment":"tools","adapter":{"id":"claude-code","files":[
  {"target":".mcp.json","hash":"h","merge":"deep","keys":["mcpServers.mcp-aws"]}]},
  "instructions":[{"target":".claude/rules/ach-team.md","hash":"stale","source":"team"}],
  "skills":[{"target":".claude/skills/review/SKILL.md","hash":"stale","source":"review"}]}`)
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".claude/rules/ach-team.md", strings.Repeat("x", 2700))
	write(".claude/skills/review/SKILL.md", "---\nname: review\ndescription: "+strings.Repeat("d", 264)+"\n---\nbody\n")
	write(filepath.Join(testHome, ".ach/base/state-codex.json"),
		`{"schemaVersion":"3","environment":"base","adapter":{"id":"codex"}}`)
	t.Setenv("HOME", filepath.Join(dir, testHome))

	envs, total, err := tuiInstalled(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(envs) != 2 || envs[0].Name != "base" || !envs[0].global() || envs[1].Name != "tools" || envs[1].global() {
		t.Fatalf("want the global base then the folder's tools, got %+v", envs)
	}
	e := envs[1]
	if !reflect.DeepEqual(e.Targets, []string{"claude-code"}) {
		t.Errorf("targets = %v", e.Targets)
	}
	items := make([]string, 0, len(e.Items))
	for _, it := range e.Items {
		items = append(items, it.Kind+"/"+it.Name+" on "+strings.Join(it.Targets, ","))
	}
	want := []string{"mcp/mcp-aws on claude-code", "skill/review on claude-code", "instruction/team on claude-code"}
	if !reflect.DeepEqual(items, want) {
		t.Errorf("items = %v, want %v", items, want)
	}
	if len(e.Edited) != 2 || len(e.Files) != 3 {
		t.Errorf("want both projected files edited and three file rows, got edited %v, files %v", e.Edited, e.Files)
	}
	if want := (contextCost{instructions: 1000, skills: 100}); e.Context != want || total.Tokens != 1100 {
		t.Errorf("cost = %+v, total %d, want %+v and 1100", e.Context, total.Tokens, want)
	}
	if want := []tuiItemCost{{"instruction", "team", 1000}, {"skill", "review", 100}}; !reflect.DeepEqual(e.costs, want) {
		t.Errorf("costs = %+v, want %+v", e.costs, want)
	}
}

// Updating an Environment that holds picked items names each one, so the
// folder does not fill up with the rest of it.
func TestTUIUpdateCmds(t *testing.T) {
	file := func(target string, only ...string) *state.File {
		return &state.File{Adapter: state.AdapterSection{ID: target}, Only: only}
	}
	for name, tc := range map[string]struct {
		env  tuiEnv
		want []string
	}{
		"whole": {tuiEnv{statusEnv: &statusEnv{Name: "e", Scope: scopeProject, states: []*state.File{file("codex")}}},
			[]string{"environment install e"}},
		"picked": {tuiEnv{statusEnv: &statusEnv{Name: "e", Scope: scopeGlobal, states: []*state.File{
			file("codex", "mcp/a", "skill/b"), file("pi"),
		}}},
			[]string{"environment install e --only mcp/a --target codex -g",
				"environment install e --only skill/b --target codex -g",
				"environment install e --target pi -g"}},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, args := range tuiUpdateCmds(tc.env) {
				got = append(got, strings.Join(args, " "))
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("commands %q, want %q", got, tc.want)
			}
		})
	}
}
