// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/ackstorm/ach/internal/cli/exit"
	"github.com/ackstorm/ach/internal/cli/hydrate"
)

// launchTools maps a hydrate target to the command that starts the tool.
var launchTools = map[string]string{
	"antigravity": "agy",
	"claude-code": "claude",
	"codex":       "codex",
	"opencode":    "opencode",
	"pi":          "pi",
}

const launchToolList = "agy, claude, codex, opencode, pi"

// The targets launch fronts with its proxy: each keeps its own model login.
const (
	claudeCodeID = "claude-code"
	codexID      = "codex"
)

// newLaunchCmd builds `ach-cli launch <tool>`: `environment hydrate` for one target,
// then the tool started in the hydrated folder with the terminal handed over.
func newLaunchCmd() *cobra.Command {
	var (
		f          hydrateFlags
		flagEnv    string
		flagUpdate bool
	)
	cmd := &cobra.Command{
		Use:   "launch <tool> [-- tool args...]",
		Args:  cobra.MinimumNArgs(1),
		Short: "Start the agent tool, hydrating an Environment first when asked",
		Long: `Start the tool in --dir (default: the current directory). With --environment
(or ACH_ENVIRONMENT), that Environment is hydrated for the tool first (same
engine and flags as ` + "`ach-cli environment hydrate`" + `);
--update-environments (--update-envs) updates every Environment already
hydrated in that folder (.ach/, or ~/.ach/ with -g) for the tool. With neither, the tool starts
as the folder is. If hydrate fails, the tool is not started. ach-cli exits with the tool's exit code.

claude keeps its own Claude login and sends its model traffic through ACH:
launch serves the profile's URL on a local port for as long as claude runs,
adding your ACH sign-in (or --key) to every request. ANTHROPIC_BASE_URL and
ANTHROPIC_CUSTOM_HEADERS in your shell are ignored; a Claude settings file
that sets ANTHROPIC_BASE_URL stops the launch. codex does the same with its
own ChatGPT login: launch points its OpenAI provider at that local port
(-c openai_base_url, -c model_provider="openai", request compression off), so ACH passes your ChatGPT
login on to models whose provider is chatgpt. --models is refused for
claude; codex --models starts codex on the ACH provider hydrate wrote
(your ACH sign-in, and the ChatGPT login stored in ACH), without the port.

Tools: ` + launchToolList + `

Arguments after <tool> are passed to the tool; put the tool's own flags
after --.

Example:
  ach-cli launch claude --environment frontend-dev
  ach-cli launch claude --profile work -- -c
  ach-cli launch opencode --update-environments
  ach-cli launch codex --environment aws-rw --dir ~/work/infra -- --model ackstorm.smart`,
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := hydrate.ResolvePlatform(args[0])
			bin := launchTools[id]
			if err != nil || bin == "" {
				return &exit.CodedError{Code: exit.General,
					Msg: fmt.Sprintf("unknown tool %q (%s)", args[0], launchToolList)}
			}
			path, err := exec.LookPath(bin)
			if err != nil {
				return &exit.CodedError{Code: exit.General,
					Msg: fmt.Sprintf("%q not found on PATH — install it first, then re-run", bin), Wrapped: err}
			}
			in, err := f.inputs(flagEnv)
			if err != nil {
				return err
			}
			in.platform = []string{id}
			u := newUI(cmd.ErrOrStderr(), in.verbose)

			var (
				src *launchCred
				c   cred
			)
			// codex --models keeps its hydrated ACH provider (the login stored
			// in ACH), so only claude refuses the flag.
			if id == claudeCodeID || (id == codexID && !in.models) {
				if in.models {
					return &exit.CodedError{Code: exit.General,
						Msg: "--models writes apiKeyHelper, which replaces your Claude login; " +
							"launch claude routes models through ACH without it"}
				}
				cf := in.cred
				cf.Insecure = in.insecure
				src = &launchCred{f: cf}
				if c, err = src.get(cmd.Context()); err != nil {
					return err
				}
				for _, k := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_CUSTOM_HEADERS"} {
					if id == claudeCodeID && os.Getenv(k) != "" {
						u.verb("Warning", "ignoring %s from your shell; launch connects claude to ACH itself", k)
					}
				}
			}

			if flagUpdate || in.environment != "" || os.Getenv("ACH_ENVIRONMENT") != "" {
				if err := runHydrate(cmd, in); err != nil {
					return err
				}
			}

			line := strings.Join(append([]string{bin}, args[1:]...), " ")
			if in.output != "" {
				line += "   (in " + in.output + ")"
			}
			var env []string
			toolArgs := args[1:]
			if src != nil && id == claudeCodeID {
				if file := claudeSettingsBaseURL(in.output); file != "" {
					return &exit.CodedError{Code: exit.General,
						Msg: file + " sets env.ANTHROPIC_BASE_URL, which overrides launch and bypasses ACH\n" +
							`hint: remove "ANTHROPIC_BASE_URL" from the "env" block of ` + file +
							` (or, if ` + "`ach-cli environment hydrate --models`" + ` wrote it, re-run that hydrate without --models)`}
				}
				dir := in.output
				if dir == "" {
					dir = "."
				}
				files, _ := loadAllWorkspaceStates(dir)
				if w := claudeTrustWarning(dir, files); w != "" {
					u.verb("Warning", "%s", w)
				}
			}
			if src != nil {
				writeErr := writeAnthropicError
				if id == codexID {
					writeErr = writeOpenAIError
				}
				addr, stop, err := startLaunchProxy(src, c.BaseURL, writeErr)
				if err != nil {
					return &exit.CodedError{Code: exit.General, Msg: "launch proxy: " + err.Error(), Wrapped: err}
				}
				defer stop()
				via := "models via " + c.BaseURL
				if in.cred.Profile != "" || os.Getenv("ACH_PROFILE") != "" {
					via += ", profile " + c.ProfileName
				}
				if id == claudeCodeID {
					env = claudeEnv(os.Environ(), addr)
					line += "   (" + via + ", Claude login kept)"
				} else {
					toolArgs = append(codexArgs(addr), toolArgs...)
					line += "   (" + via + ", ChatGPT login kept)"
				}
			}
			u.verb("Launching", "%s", line)
			return runTool(cmd, path, toolArgs, in.output, env)
		},
	}
	cmd.Flags().StringVar(&flagEnv, "environment", "",
		"Environment to hydrate before starting the tool (ACH_ENVIRONMENT is the same)")
	cmd.Flags().BoolVar(&flagUpdate, "update-environments", false,
		"Update the Environments already hydrated in the folder (.ach/, or ~/.ach/ with -g) "+
			"before starting the tool (or --update-envs)")
	cmd.Flags().BoolVar(&flagUpdate, "update-envs", false, "Same as --update-environments")
	_ = cmd.Flags().MarkHidden("update-envs")
	f.register(cmd)
	return cmd
}

// runTool runs the tool on this terminal and returns its exit code as a
// silent CodedError (the tool already reported its own failure).
func runTool(cmd *cobra.Command, path string, args []string, dir string, env []string) error {
	c := exec.Command(path, args...)
	c.Dir, c.Env = dir, env
	c.Stdin, c.Stdout, c.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()

	if ok, err := runJob(c); ok {
		return err
	}

	// The tool shares ach-cli's process group: Ctrl-C reaches both, the tool
	// handles it, and ach-cli must outlive it to hand back the tool's exit
	// code. Notify (not Ignore) so the child starts with the default
	// disposition.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)

	err := c.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok {
			return toolExit(ws)
		}
	}
	if err != nil {
		return &exit.CodedError{Code: exit.General, Msg: err.Error(), Wrapped: err}
	}
	return nil
}

// toolExit is the tool's exit status as ach-cli's own: silent, and 128+signal
// for a tool killed by a signal, as a shell reports it.
func toolExit(ws syscall.WaitStatus) error {
	code := ws.ExitStatus()
	if ws.Signaled() {
		code = 128 + int(ws.Signal())
	}
	if code == 0 {
		return nil
	}
	return &exit.CodedError{Code: exit.Code(code)}
}

// claudeSettingsBaseURL names the first Claude Code settings file whose env
// block sets ANTHROPIC_BASE_URL: Claude Code applies it over the process
// environment, so it would send the tool past the launch proxy.
func claudeSettingsBaseURL(dir string) string {
	if dir == "" {
		dir = "."
	}
	user := os.Getenv("CLAUDE_CONFIG_DIR")
	if user == "" {
		home, _ := os.UserHomeDir()
		user = filepath.Join(home, ".claude")
	}
	for _, p := range []string{
		filepath.Join(user, "settings.json"),
		filepath.Join(dir, ".claude", "settings.json"),
		filepath.Join(dir, ".claude", "settings.local.json"),
	} {
		b, err := os.ReadFile(p) // #nosec G304 — Claude Code's settings files, user config dir or launch dir
		if err != nil {
			continue
		}
		var s struct {
			Env map[string]any `json:"env"`
		}
		if json.Unmarshal(b, &s) == nil && s.Env["ANTHROPIC_BASE_URL"] != nil && s.Env["ANTHROPIC_BASE_URL"] != "" {
			return p
		}
	}
	return ""
}

// claudeEnv is the launch environment for claude: the shell's, minus the
// gateway variables launch replaces, pointed at the proxy.
func claudeEnv(environ []string, addr string) []string {
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		if !strings.HasPrefix(kv, "ANTHROPIC_BASE_URL=") && !strings.HasPrefix(kv, "ANTHROPIC_CUSTOM_HEADERS=") {
			out = append(out, kv)
		}
	}
	return append(out, "ANTHROPIC_BASE_URL="+addr)
}

// codexArgs points codex's built-in OpenAI provider at the proxy: codex
// keeps its own login (auth.json) and sends it there. model_provider
// overrides one a config file selects, which would go past ACH. Codex
// compresses request bodies when signed in to ChatGPT; ACH reads every
// /v1 body as JSON and refuses a compressed one (400 invalid_request).
func codexArgs(addr string) []string {
	return []string{"-c", `openai_base_url="` + addr + `/v1"`, "-c", `model_provider="openai"`,
		"-c", "features.enable_request_compression=false"}
}

func init() {
	rootCmd.AddCommand(newLaunchCmd())
}
