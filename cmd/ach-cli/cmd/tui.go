// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/ackstorm/ach/internal/cli/adapter"
	"github.com/ackstorm/ach/internal/cli/exit"
	"github.com/ackstorm/ach/internal/cli/render"
	"github.com/ackstorm/ach/internal/cli/state"
)

func init() { rootCmd.AddCommand(newTUICmd()) }

func newTUICmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Browse, install and update Environments in a full-screen terminal view",
		Long: `Open a full-screen terminal view of this folder: the Environments installed
here and globally, whether the server changed them, the Environments you may
add, the MCP servers a session gets and the context cost of it all.

Every screen names the ach-cli command it ran or is about to run. Updating
and installing run "ach-cli environment install" for you.

It needs a terminal. In a script use "ach-cli environment status".`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !isTerminal(os.Stdin) || !isTerminal(cmd.OutOrStdout()) {
				return &exit.CodedError{Code: exit.General,
					Msg: "tui needs a terminal; in a script use `ach-cli environment status`"}
			}
			cwd, err := resolveListWorkspaceCwd()
			if err != nil {
				return &exit.CodedError{Code: exit.General, Msg: fmt.Sprintf("resolve workspace directory: %v", err), Wrapped: err}
			}
			_, err = tea.NewProgram(newTUIModel(newTUIDeps(cwd)), tea.WithContext(cmd.Context())).Run()
			return err
		},
	}
}

type tuiTab int

const (
	keyEnter = "enter"
	keyEsc   = "esc"
	keyDown  = "down"
)

const (
	tabInstalled tuiTab = iota
	tabAdd
	tabMCP
	tabContext
	tabCount
)

const (
	tuiCallTimeout = 45 * time.Second
	// tuiSettle is how long the cursor rests on a row before the view asks
	// the server about it, so holding an arrow key asks once.
	tuiSettle = 250 * time.Millisecond
	tuiSpin   = 100 * time.Millisecond
)

type tuiModel struct {
	d      tuiDeps
	settle time.Duration
	w, h   int
	tab    tuiTab
	cur    [tabCount]int
	moves  int // bumps on every cursor move

	envs      []tuiEnv
	context   *statusContext // what a session started in the folder loads
	loaded    bool           // the hydrated Environments were read
	loadErr   error
	profile   string
	notice    string // the server's version warning
	serverErr error  // why the server could not be asked

	open   bool // tab Installed: the selected Environment in full
	files  bool // the open Environment lists its files instead of its items
	scroll int

	avail     []render.EnvView
	availOK   bool
	filter    string
	filtering bool
	desc      map[string]tuiDesc
	picked    map[string]bool // Environments ticked in the Add tab
	form      *tuiForm

	servers   []runtimeTarget
	serversOK bool
	tools     map[string]tuiTools

	running string   // the command line in progress
	spin    int      // frames of the working mark since the command started
	failed  bool     // the last command ended in an error
	out     []string // what the last command printed
}

type tuiDesc struct {
	view *render.HydrateView
	err  error
}

type tuiTools struct {
	tools []*mcp.Tool
	err   error
	done  bool
}

// tuiForm asks where and for which tools to hydrate envs.
type tuiForm struct {
	envs   []string
	global bool
	tools  []string
	ticked map[string]bool
	cur    int // 0 this folder, 1 global, then one row per tool
}

// tuiServer is one row of the MCP tab.
type tuiServer struct {
	name string
	from []string // the hydrated Environments that bring it; empty when not installed
}

type (
	tuiInstalledMsg struct {
		envs    []tuiEnv
		context *statusContext
		err     error
	}
	tuiCheckedMsg struct {
		answers []*statusEnv
		err     error
	}
	tuiEnvsMsg struct {
		envs             []render.EnvView
		profile, warning string
		err              error
	}
	tuiDescMsg struct {
		name string
		desc tuiDesc
	}
	tuiServersMsg struct {
		servers []runtimeTarget
		err     error
	}
	tuiToolsMsg struct {
		server string
		tools  tuiTools
	}
	tuiSettledMsg struct{ moves int }
	tuiRanMsg     struct {
		out    string
		failed bool
	}
	tuiSpinMsg   struct{}
	tuiReloadMsg struct{}
)

func newTUIModel(d tuiDeps) tuiModel {
	return tuiModel{d: d, settle: tuiSettle, desc: map[string]tuiDesc{}, tools: map[string]tuiTools{},
		picked: map[string]bool{}}
}

// tuiCall runs fn off the UI loop with a deadline.
func tuiCall(fn func(context.Context) tea.Msg) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), tuiCallTimeout)
		defer cancel()
		return fn(ctx)
	}
}

func (m tuiModel) Init() tea.Cmd { return m.loadInstalled }

func (m tuiModel) loadInstalled() tea.Msg {
	envs, total, err := m.d.installed()
	return tuiInstalledMsg{envs, total, err}
}

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case tuiInstalledMsg:
		m.envs, m.context, m.loadErr, m.loaded = msg.envs, msg.context, msg.err, true
		m.open = m.open && len(m.envs) > 0
		m.clamp()
		// A load asks the server in turn: the Environments the user may use,
		// what changed in the hydrated ones, the MCP servers. It stops at the
		// first that fails.
		m.serverErr = nil
		d := m.d
		return m, tuiCall(func(ctx context.Context) tea.Msg {
			envs, profile, warning, err := d.environments(ctx)
			return tuiEnvsMsg{envs, profile, warning, err}
		})
	case tuiEnvsMsg:
		if msg.err != nil {
			m.serverErr = msg.err
			return m, nil
		}
		m.avail, m.availOK, m.profile = msg.envs, true, msg.profile
		if msg.warning != "" {
			m.notice = msg.warning
		}
		m.clamp()
		envs, d := m.envs, m.d
		return m, tea.Batch(m.fetchSelected(), tuiCall(func(ctx context.Context) tea.Msg {
			answers, err := d.check(ctx, envs)
			return tuiCheckedMsg{answers, err}
		}))
	case tuiCheckedMsg:
		if msg.err != nil {
			m.serverErr = msg.err
			return m, nil
		}
		for _, a := range msg.answers {
			for _, e := range m.envs {
				if e.Name == a.Name && e.Scope == a.Scope {
					e.Server = a.Server
				}
			}
		}
		if m.serversOK {
			return m, nil
		}
		d := m.d
		return m, tuiCall(func(ctx context.Context) tea.Msg {
			servers, err := d.mcpServers(ctx)
			return tuiServersMsg{servers, err}
		})
	case tuiDescMsg:
		m.desc[msg.name] = msg.desc
	case tuiServersMsg:
		if msg.err != nil {
			m.serverErr = msg.err
			return m, nil
		}
		m.servers, m.serversOK = msg.servers, true
		m.clamp()
		return m, m.fetchSelected()
	case tuiToolsMsg:
		m.tools[msg.server] = msg.tools
	case tuiSettledMsg:
		if msg.moves == m.moves {
			return m, m.fetchSelected()
		}
	case tuiRanMsg:
		m.running, m.failed = "", msg.failed
		m.out = strings.Split(strings.TrimRight(msg.out, "\n"), "\n")
		return m, m.loadInstalled
	case tuiSpinMsg:
		if m.running != "" {
			m.spin++
			return m, tuiSpinTick()
		}
	case tuiReloadMsg:
		m.serverErr, m.availOK, m.serversOK = nil, false, false
		m.desc, m.tools = map[string]tuiDesc{}, map[string]tuiTools{}
		return m, m.loadInstalled
	case tea.KeyPressMsg:
		return m.key(msg)
	}
	return m, nil
}

// rows is how many rows the cursor of tab t moves over.
func (m tuiModel) rows(t tuiTab) int {
	switch t {
	case tabAdd:
		return len(m.filtered())
	case tabMCP:
		return len(m.serverRows())
	default:
		return len(m.envs)
	}
}

func (m *tuiModel) clamp() {
	for t := range tabCount {
		m.cur[t] = max(0, min(m.cur[t], m.rows(t)-1))
	}
}

// filtered is the Add tab's list: the Environments whose name or description
// holds the filter text.
func (m tuiModel) filtered() []render.EnvView {
	if m.filter == "" {
		return m.avail
	}
	want := strings.ToLower(m.filter)
	var out []render.EnvView
	for _, e := range m.avail {
		if strings.Contains(strings.ToLower(e.Name+" "+e.Description), want) {
			out = append(out, e)
		}
	}
	return out
}

// serverRows lists the MCP servers the hydrated Environments bring, then the
// other servers the caller may use.
func (m tuiModel) serverRows() []tuiServer {
	from := map[string][]string{}
	for _, e := range m.envs {
		for _, it := range e.Items {
			if it.Kind == "mcp" && !slices.Contains(from[it.Name], e.Name) {
				from[it.Name] = append(from[it.Name], e.Name)
			}
		}
	}
	out := make([]tuiServer, 0, len(from)+len(m.servers))
	for name, envs := range from {
		out = append(out, tuiServer{name, envs})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	for _, s := range m.servers {
		if from[s.Name] == nil {
			out = append(out, tuiServer{name: s.Name})
		}
	}
	return out
}

// selectedEnv is the hydrated Environment under the cursor of the Context
// tab when it is showing, else of the Installed tab.
func (m tuiModel) selectedEnv() (tuiEnv, bool) {
	i := m.cur[tabInstalled]
	if m.tab == tabContext {
		i = m.cur[tabContext]
	}
	if i >= len(m.envs) {
		return tuiEnv{}, false
	}
	return m.envs[i], true
}

// fetchSelected asks the server about the row under the cursor, once.
func (m tuiModel) fetchSelected() tea.Cmd {
	d := m.d
	switch m.tab {
	case tabAdd:
		rows := m.filtered()
		if len(rows) == 0 {
			return nil
		}
		name := rows[m.cur[tabAdd]].Name
		if _, ok := m.desc[name]; ok {
			return nil
		}
		m.desc[name] = tuiDesc{}
		return tuiCall(func(ctx context.Context) tea.Msg {
			view, err := d.describe(ctx, name)
			return tuiDescMsg{name, tuiDesc{view, err}}
		})
	case tabMCP:
		rows := m.serverRows()
		if len(rows) == 0 || !m.serversOK {
			return nil
		}
		name := rows[m.cur[tabMCP]].name
		if _, ok := m.tools[name]; ok {
			return nil
		}
		m.tools[name] = tuiTools{}
		return tuiCall(func(ctx context.Context) tea.Msg {
			tools, err := d.mcpTools(ctx, name)
			return tuiToolsMsg{name, tuiTools{tools, err, true}}
		})
	}
	return nil
}

// move moves the cursor of the current tab and asks about the new row once
// it rests there.
func (m tuiModel) move(by int) (tea.Model, tea.Cmd) {
	m.cur[m.tab] += by
	m.clamp()
	m.moves++
	moves := m.moves
	return m, tea.Tick(m.settle, func(time.Time) tea.Msg { return tuiSettledMsg{moves} })
}

func (m tuiModel) key(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	switch {
	case k == "ctrl+c":
		return m, tea.Quit
	case m.running != "":
		return m, nil
	case m.form != nil:
		return m.formKey(k)
	case m.filtering:
		return m.filterKey(k, msg.Text)
	case m.open:
		return m.openKey(k)
	}
	switch k {
	case "q":
		return m, tea.Quit
	case "1", "2", "3", "4":
		m.tab = tuiTab(k[0] - '1')
		return m, m.fetchSelected()
	case "tab":
		m.tab = (m.tab + 1) % tabCount
		return m, m.fetchSelected()
	case "shift+tab":
		m.tab = (m.tab + tabCount - 1) % tabCount
		return m, m.fetchSelected()
	case "up", "k":
		return m.move(-1)
	case keyDown, "j":
		return m.move(1)
	case "r":
		return m.Update(tuiReloadMsg{})
	case "s":
		if m.serverErr != nil {
			return m.interactive("login")
		}
	}
	switch m.tab {
	case tabInstalled:
		e, ok := m.selectedEnv()
		switch {
		case !ok:
		case k == keyEnter:
			m.open, m.files, m.scroll = true, false, 0
		case k == "u":
			return m.runCommands(tuiUpdateCmds(e)...)
		case k == "U":
			return m.runCommands(m.updateAllArgs()...)
		}
	case tabAdd:
		switch k {
		case "/":
			m.filtering = true
		case "space":
			if rows := m.filtered(); len(rows) > 0 {
				name := rows[m.cur[tabAdd]].Name
				m.picked[name] = !m.picked[name]
			}
		case keyEnter:
			if envs := m.chosen(); len(envs) > 0 {
				m.form = m.newForm(envs)
			}
		}
	case tabMCP:
		if rows := m.serverRows(); k == "l" && len(rows) > 0 {
			return m.interactive("mcp", "login", rows[m.cur[tabMCP]].name)
		}
	}
	return m, nil
}

func (m tuiModel) filterKey(k, text string) (tea.Model, tea.Cmd) {
	switch k {
	case keyEnter:
		m.filtering = false
		return m, nil
	case keyEsc:
		m.filtering, m.filter = false, ""
	case "up":
		return m.move(-1)
	case keyDown:
		return m.move(1)
	case "backspace":
		if _, size := utf8.DecodeLastRuneInString(m.filter); size > 0 {
			m.filter = m.filter[:len(m.filter)-size]
		}
	default:
		m.filter += text
	}
	m.cur[tabAdd] = 0
	return m.move(0)
}

func (m tuiModel) openKey(k string) (tea.Model, tea.Cmd) {
	e, _ := m.selectedEnv()
	switch k {
	case "q":
		return m, tea.Quit
	case keyEsc, "backspace", "left":
		m.open = false
	case "up", "k":
		m.scroll = max(0, m.scroll-1)
	case keyDown, "j":
		m.scroll = min(m.scroll+1, m.maxScroll())
	case "f":
		m.files, m.scroll = !m.files, 0
	case "u":
		return m.runCommands(tuiUpdateCmds(e)...)
	}
	return m, nil
}

// chosen is the Environments ticked in the Add tab, or the one under its
// cursor when none is.
func (m tuiModel) chosen() []string {
	var envs []string
	for _, e := range m.avail {
		if m.picked[e.Name] {
			envs = append(envs, e.Name)
		}
	}
	if rows := m.filtered(); len(envs) == 0 && len(rows) > 0 {
		envs = []string{rows[m.cur[tabAdd]].Name}
	}
	return envs
}

func (m tuiModel) newForm(envs []string) *tuiForm {
	f := &tuiForm{envs: envs, ticked: map[string]bool{}}
	for _, a := range adapter.Iter() {
		f.tools = append(f.tools, a.ID())
	}
	sort.Strings(f.tools)
	ticked := m.d.detected()
	for _, e := range m.envs {
		if len(envs) == 1 && e.Name == envs[0] && !e.global() {
			ticked = e.Targets
		}
	}
	for _, id := range ticked {
		f.ticked[id] = true
	}
	return f
}

// cmds is the hydrate command of each Environment of the form; nil while no
// tool is ticked.
func (f *tuiForm) cmds() [][]string {
	var targets []string
	for _, id := range f.tools {
		if f.ticked[id] {
			targets = append(targets, id)
		}
	}
	if len(targets) == 0 {
		return nil
	}
	cmds := make([][]string, 0, len(f.envs))
	for _, env := range f.envs {
		args := []string{"environment", "install", env, "--target", strings.Join(targets, ",")}
		if f.global {
			args = append(args, "-g")
		}
		cmds = append(cmds, args)
	}
	return cmds
}

func (m tuiModel) formKey(k string) (tea.Model, tea.Cmd) {
	f := m.form
	switch k {
	case keyEsc:
		m.form = nil
	case "up", "k", "shift+tab":
		f.cur = max(0, f.cur-1)
	case keyDown, "j", "tab":
		f.cur = min(f.cur+1, len(f.tools)+1)
	case "space":
		if f.cur < 2 {
			f.global = f.cur == 1
		} else {
			f.ticked[f.tools[f.cur-2]] = !f.ticked[f.tools[f.cur-2]]
		}
	case keyEnter:
		if cmds := f.cmds(); cmds != nil {
			m.form = nil
			clear(m.picked)
			return m.runCommands(cmds...)
		}
	}
	return m, nil
}

// tuiUpdateCmds is what updates e as it is installed: naming an Environment
// installs all of it, so a target that holds picked items names each of them.
func tuiUpdateCmds(e tuiEnv) [][]string {
	command := func(extra ...string) []string {
		args := append([]string{"environment", "install", e.Name}, extra...)
		if e.global() {
			args = append(args, "-g")
		}
		return args
	}
	if !slices.ContainsFunc(e.states, func(f *state.File) bool { return len(f.Only) > 0 }) {
		return [][]string{command()}
	}
	var cmds [][]string
	for _, f := range e.states {
		if len(f.Only) == 0 {
			cmds = append(cmds, command("--target", f.Adapter.ID))
		}
		for _, item := range f.Only {
			cmds = append(cmds, command("--only", item, "--target", f.Adapter.ID))
		}
	}
	return cmds
}

// updateAllArgs is one bare hydrate per scope that holds an Environment.
func (m tuiModel) updateAllArgs() [][]string {
	var cmds [][]string
	if slices.ContainsFunc(m.envs, func(e tuiEnv) bool { return e.global() }) {
		cmds = append(cmds, []string{"environment", "install", "-g"})
	}
	if slices.ContainsFunc(m.envs, func(e tuiEnv) bool { return !e.global() }) {
		cmds = append(cmds, []string{"environment", "install"})
	}
	return cmds
}

// tuiCommandLine is the first command line and how many more follow it.
func tuiCommandLine(cmds [][]string) string {
	line := strings.Join(cmds[0], " ")
	if len(cmds) > 1 {
		line += fmt.Sprintf("  and %d more", len(cmds)-1)
	}
	return line
}

// runCommands runs each ach-cli command line and shows what they print.
func (m tuiModel) runCommands(cmds ...[]string) (tea.Model, tea.Cmd) {
	run := m.d.run
	m.out, m.spin = nil, 0
	m.running = "ach-cli " + tuiCommandLine(cmds)
	return m, tea.Batch(func() tea.Msg {
		var b strings.Builder
		failed := false
		for _, args := range cmds {
			out, err := run(args)
			fmt.Fprintf(&b, "$ ach-cli %s\n%s", strings.Join(args, " "), out)
			if err != nil {
				failed = true
				fmt.Fprintf(&b, "failed: %v\n", err)
			}
		}
		return tuiRanMsg{b.String(), failed}
	}, tuiSpinTick())
}

func tuiSpinTick() tea.Cmd {
	return tea.Tick(tuiSpin, func(time.Time) tea.Msg { return tuiSpinMsg{} })
}

// interactive hands the terminal to an ach-cli command that talks to the
// user, then reads everything again.
func (m tuiModel) interactive(args ...string) (tea.Model, tea.Cmd) {
	return m, tea.ExecProcess(m.d.interactive(args), func(error) tea.Msg { return tuiReloadMsg{} })
}
