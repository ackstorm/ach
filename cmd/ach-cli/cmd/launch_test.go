// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ackstorm/ach/internal/cli/exit"
	"github.com/ackstorm/ach/internal/cli/hydrate"
)

// TestLaunch_ToolNames: every tool name in the help starts the right binary,
// including the ones whose name and target id differ.
func TestLaunch_ToolNames(t *testing.T) {
	want := map[string]string{
		"agy": "agy", "claude": "claude", "codex": "codex",
		"opencode": "opencode", "pi": "pi",
	}
	for name, bin := range want {
		id, err := hydrate.ResolvePlatform(name)
		if err != nil || launchTools[id] != bin {
			t.Errorf("launch %s: target %q (err %v) starts %q, want %q", name, id, err, launchTools[id], bin)
		}
	}
	if got := strings.Split(launchToolList, ", "); len(got) != len(want) {
		t.Errorf("launchToolList = %q, want the %d names above", launchToolList, len(want))
	}
}

// fakeTool puts an executable `claude` alone on PATH that records its cwd and
// args into the returned file, and its ANTHROPIC_* environment into
// <file>.env, and exits 3.
func fakeTool(t *testing.T) string {
	t.Helper()
	return fakeNamedTool(t, "claude")
}

func fakeNamedTool(t *testing.T, name string) string {
	t.Helper()
	bin, out := t.TempDir(), filepath.Join(t.TempDir(), "out")
	script := "#!/bin/sh\npwd > \"$LAUNCH_OUT\"\necho \"$@\" >> \"$LAUNCH_OUT\"\n" +
		"echo \"$ANTHROPIC_BASE_URL|$ANTHROPIC_CUSTOM_HEADERS\" > \"$LAUNCH_OUT.env\"\nexit 3\n"
	if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("LAUNCH_OUT", out)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("ANTHROPIC_BASE_URL", "")
	t.Setenv("ANTHROPIC_CUSTOM_HEADERS", "")
	return out
}

func TestLaunch_HydratesThenRunsTool(t *testing.T) {
	setupClone(t, false)
	out := fakeTool(t)
	dir := t.TempDir()

	_, stderr, code, _ := executeCommand(t, newLaunchCmd(),
		"claude", "--environment", "aws-rw", "--dir", dir, "--", "--resume", "x")
	if code != exit.Code(3) {
		t.Fatalf("exit code = %d, want the tool's 3", code)
	}
	envs, err := hydratedEnvs(dir)
	if err != nil || len(envs) != 1 || envs[0].targets[0] != "claude-code" {
		t.Fatalf("hydrated %+v, %v; want aws-rw for claude-code", envs, err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("tool did not run: %v", err)
	}
	if want := dir + "\n--resume x\n"; string(got) != want {
		t.Fatalf("tool saw %q, want %q", got, want)
	}
	if !strings.Contains(stderr, "Launching claude --resume x") {
		t.Fatalf("stderr missing Launching line:\n%s", stderr)
	}
}

// --update-environments (here as --update-envs) updates what the folder
// already holds for the launched tool, then starts it there.
func TestLaunch_UpdateEnvironmentsUsesHydratedFolder(t *testing.T) {
	cwd := setupClone(t, false)
	out := fakeTool(t)
	t.Setenv("ACH_ENVIRONMENT", "")
	seedState(t, cwd, "aws-rw", "codex")

	_, _, code, _ := executeCommand(t, newLaunchCmd(), "claude", "--update-envs")
	if code != exit.Code(3) {
		t.Fatalf("exit code = %d, want the tool's 3", code)
	}
	envs, err := hydratedEnvs(cwd)
	if err != nil || len(envs) != 1 || strings.Join(envs[0].targets, ",") != "claude-code,codex" {
		t.Fatalf("hydrated %+v, %v; want aws-rw for claude-code and codex", envs, err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("tool did not run: %v", err)
	}
	if want := cwd + "\n\n"; string(got) != want {
		t.Fatalf("tool saw %q, want %q", got, want)
	}
}

// Nothing runs — neither hydrate nor the tool — when the tool cannot start
// or the folder holds no environment; a failed hydrate never starts the tool.
func TestLaunch_Refusals(t *testing.T) {
	cases := []struct {
		name, want string
		failEngine bool
		args       []string
	}{
		{"unknown tool", `unknown tool "windsurf"`, false, []string{"windsurf", "--environment", "e"}},
		{"not on PATH", `"codex" not found on PATH`, false, []string{"codex", "--environment", "e"}},
		{"models for claude", "--models writes apiKeyHelper", false, []string{"claude", "--models", "--environment", "e"}},
		{"hydrate fails", "boom", true, []string{"claude", "--environment", "e"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cwd := setupClone(t, tc.failEngine)
			out := fakeTool(t)
			t.Setenv("ACH_ENVIRONMENT", "")
			_, _, _, err := executeCommand(t, newLaunchCmd(), tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if _, err := os.Stat(out); err == nil {
				t.Fatal("tool ran")
			}
			if envs, _ := hydratedEnvs(cwd); len(envs) != 0 {
				t.Fatalf("hydrated %+v", envs)
			}
		})
	}
}

// With nothing asking for a hydrate, the tool starts as the folder is, even
// when the folder holds a hydrated Environment.
func TestLaunch_NoEnvironmentStartsTool(t *testing.T) {
	cwd := setupClone(t, false)
	out := fakeNamedTool(t, "pi")
	t.Setenv("ACH_ENVIRONMENT", "")
	seedState(t, cwd, "aws-rw", "codex")

	_, stderr, code, _ := executeCommand(t, newLaunchCmd(), "pi")
	if code != exit.Code(3) {
		t.Fatalf("exit code = %d, want the tool's 3", code)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("tool did not run: %v", err)
	}
	if envs, _ := hydratedEnvs(cwd); len(envs) != 1 || strings.Join(envs[0].targets, ",") != "codex" {
		t.Fatalf("hydrated %+v; want aws-rw for codex only, untouched", envs)
	}
	if strings.Contains(stderr, "Installing") || strings.Contains(stderr, "models via") {
		t.Fatalf("stderr:\n%s", stderr)
	}
}

// A tool killed by a signal ends launch with 128+signal and no message of
// ach-cli's own, as a shell reports it.
func TestLaunch_ToolKilledBySignal(t *testing.T) {
	setupClone(t, false)
	fakeNamedTool(t, "pi")
	t.Setenv("ACH_ENVIRONMENT", "")
	tool := filepath.Join(os.Getenv("PATH"), "pi")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\nkill -TERM $$\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	_, stderr, code, err := executeCommand(t, newLaunchCmd(), "pi")
	if code != exit.Code(128+15) || err.Error() != "" {
		t.Fatalf("exit code = %d, error %q; want 143 and no message\n%s", code, err, stderr)
	}
}

// claude starts behind the launch proxy: the shell's gateway variables are
// replaced (with a warning) by the proxy's local address.
func TestLaunch_ClaudeGoesThroughProxy(t *testing.T) {
	setupClone(t, false)
	out := fakeTool(t)
	t.Setenv("ACH_ENVIRONMENT", "")
	t.Setenv("ANTHROPIC_BASE_URL", "https://api.example")
	t.Setenv("ANTHROPIC_CUSTOM_HEADERS", "x-litellm-api-key: Bearer ek-static")

	_, stderr, code, _ := executeCommand(t, newLaunchCmd(), "claude")
	if code != exit.Code(3) {
		t.Fatalf("exit code = %d, want the tool's 3\n%s", code, stderr)
	}
	env, err := os.ReadFile(out + ".env")
	if err != nil {
		t.Fatalf("tool did not run: %v", err)
	}
	if !strings.HasPrefix(string(env), "http://127.0.0.1:") || !strings.HasSuffix(string(env), "|\n") {
		t.Fatalf("tool env = %q, want the proxy address and no custom headers", env)
	}
	for _, want := range []string{
		"ignoring ANTHROPIC_BASE_URL", "ignoring ANTHROPIC_CUSTOM_HEADERS", "Claude login kept",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, stderr)
		}
	}
}

// A Claude settings file that sets ANTHROPIC_BASE_URL would bypass the proxy:
// claude does not start.
func TestLaunch_ClaudeSettingsBaseURLStops(t *testing.T) {
	cwd := setupClone(t, false)
	out := fakeTool(t)
	t.Setenv("ACH_ENVIRONMENT", "")
	settings := filepath.Join(cwd, ".claude", "settings.local.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://x"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	_, _, _, err := executeCommand(t, newLaunchCmd(), "claude")
	if err == nil || !strings.Contains(err.Error(), "settings.local.json sets env.ANTHROPIC_BASE_URL") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("tool ran")
	}
}

// codex keeps its own ChatGPT login: launch points its built-in OpenAI
// provider at the proxy with -c overrides, ahead of the user's arguments,
// and leaves its environment alone.
func TestLaunch_CodexGoesThroughProxy(t *testing.T) {
	setupClone(t, false)
	out := fakeNamedTool(t, "codex")
	t.Setenv("ACH_ENVIRONMENT", "")

	_, stderr, code, _ := executeCommand(t, newLaunchCmd(), "codex", "--", "exec", "hi")
	if code != exit.Code(3) {
		t.Fatalf("exit code = %d, want the tool's 3\n%s", code, stderr)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("tool did not run: %v", err)
	}
	args := strings.Split(strings.TrimSpace(string(b)), "\n")[1]
	if !strings.HasPrefix(args, `-c openai_base_url="http://127.0.0.1:`) ||
		!strings.HasSuffix(args, `/v1" -c model_provider="openai" -c features.enable_request_compression=false exec hi`) {
		t.Fatalf("codex args = %q", args)
	}
	if !strings.Contains(stderr, "ChatGPT login kept") {
		t.Errorf("stderr:\n%s", stderr)
	}

	// --models: codex runs on the provider hydrate wrote, not through the port.
	_, stderr, _, _ = executeCommand(t, newLaunchCmd(), "codex", "--models", "--", "exec", "hi")
	b, _ = os.ReadFile(out)
	args = strings.Split(strings.TrimSpace(string(b)), "\n")[1]
	if args != "exec hi" || strings.Contains(stderr, "login kept") {
		t.Fatalf("codex --models args = %q\n%s", args, stderr)
	}
}

// A launch that installs nothing names what changed on the server, for the
// launched tool only, and starts the tool either way.
func TestLaunch_WarnsOutdated(t *testing.T) {
	cwd := setupClone(t, false)
	t.Setenv("ACH_ENVIRONMENT", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	state := func(root, env, target, rev string) {
		writeUnder(t, root, ".ach/"+env+"/state-"+target+".json", `{"schemaVersion":"3","environment":"`+env+
			`","adapter":{"id":"`+target+`"},"envVersion":{"version":"v","items":{"plugin/p":"`+rev+`"}}}`)
	}
	state(cwd, "old", "pi", "1")
	state(cwd, "current", "pi", "2")
	state(cwd, "other-tool", "codex", "1")
	state(home, "base", "pi", "1")
	items := []map[string]string{{"kind": "plugin", "name": "p", "rev": "2"}}
	var calls int
	versionServer(t, map[string][]map[string]string{
		"old": items, "current": items, "other-tool": items, "base": items,
	}, &calls)

	out := fakeNamedTool(t, "pi")
	_, stderr, code, _ := executeCommand(t, newLaunchCmd(), "pi")
	if _, err := os.Stat(out); err != nil || code != exit.Code(3) {
		t.Fatalf("tool did not run: code %d, %v", code, err)
	}
	for _, want := range []string{
		"base changed on the server since the last install; to update: ach-cli environment install -g\n",
		"old changed on the server since the last install; to update: ach-cli launch pi --update-environments\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("missing %q in:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "current") || strings.Contains(stderr, "other-tool") {
		t.Errorf("stderr:\n%s", stderr)
	}
}
