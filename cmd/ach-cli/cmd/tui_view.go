// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ackstorm/ach/internal/cli/httpclient"
	"github.com/ackstorm/ach/internal/cli/hydrate"
	"github.com/ackstorm/ach/internal/cli/render"
)

const reverse = "7"

var tuiPaint = (&ui{color: true}).paint

func (m tuiModel) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

// render draws the whole screen: tabs, the server's notice if any, the body,
// the keys and the command line the screen stands for.
func (m tuiModel) render() string {
	if m.w < 20 || m.h < 8 {
		return "ach-cli tui needs a larger terminal"
	}
	lines := []string{m.tabsLine()}
	if m.notice != "" {
		lines = append(lines, tuiPaint(yellow, m.notice))
	}
	if m.serverErr != nil {
		lines = append(lines, tuiPaint(red, strings.Join(strings.Fields(m.serverErr.Error()), " ")))
	}
	lines = append(lines, m.body(m.w, m.h-len(lines)-2)...)
	keys, ran := m.footer()
	lines = append(lines, keys, tuiPaint(dim, ran))
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, m.w, "…")
	}
	return strings.Join(lines, "\n")
}

func (m tuiModel) tabsLine() string {
	var b strings.Builder
	for i, name := range []string{"1 Installed", "2 Add", "3 MCP servers", "4 Context"} {
		if tuiTab(i) == m.tab {
			b.WriteString(tuiPaint(green+";"+reverse, " "+name+" "))
		} else {
			b.WriteString(" " + name + " ")
		}
		b.WriteString(" ")
	}
	right := tuiPaint(dim, "profile "+m.profile)
	switch {
	case m.serverErr != nil:
		right = tuiPaint(red, "server not reached · s sign in")
	case m.profile == "":
		right = tuiPaint(dim, "asking the server…")
	}
	left := b.String()
	return left + strings.Repeat(" ", max(1, m.w-ansi.StringWidth(left)-ansi.StringWidth(right))) + right
}

func tuiKeys(pairs ...string) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, tuiPaint(green, pairs[i])+" "+pairs[i+1])
	}
	return strings.Join(parts, "  ")
}

// footer is the keys of the current screen and the ach-cli command it ran or
// is about to run.
func (m tuiModel) footer() (keys, ran string) {
	e, hasEnv := m.selectedEnv()
	switch {
	case m.running != "":
		return tuiPaint(dim, "keys are off until it finishes  ") + tuiKeys("ctrl+c", "quit"), "running  " + m.running
	case m.form != nil:
		ran = "tick at least one tool"
		if cmds := m.form.cmds(); cmds != nil {
			ran = "enter runs  ach-cli " + tuiCommandLine(cmds)
		}
		return tuiKeys("↑↓", "move", "space", "choose", "enter", "install", "esc", "cancel"), ran
	case m.filtering:
		return tuiKeys("type", "to filter", "↑↓", "move", "enter", "keep the filter", "esc", "clear it"),
			"ran  ach-cli environment list"
	case m.open:
		other := "files"
		if m.files {
			other = "items"
		}
		return tuiKeys("u", "update", "f", other, "↑↓", "scroll", "esc", "back", "q", "quit"),
			"u runs  ach-cli " + tuiCommandLine(tuiUpdateCmds(e))
	}
	var pairs []string
	switch m.tab {
	case tabInstalled:
		ran = "ran  ach-cli environment status"
		pairs = []string{"2", "add an Environment"}
		if hasEnv {
			pairs = []string{"↑↓", "move", "enter", "open", "u", "update this one", "U", "update all"}
		}
	case tabAdd:
		ran = "ran  ach-cli environment list"
		if rows := m.filtered(); len(rows) > 0 {
			ran += "  ·  ach-cli environment describe " + rows[m.cur[tabAdd]].Name
		}
		pairs = []string{"/", "filter", "↑↓", "move", "space", "choose", "enter", "install"}
	case tabMCP:
		ran = "ran  ach-cli mcp list"
		if rows := m.serverRows(); len(rows) > 0 {
			ran += "  ·  ach-cli mcp describe " + rows[m.cur[tabMCP]].name
		}
		pairs = []string{"↑↓", "move", "l", "sign in to the server"}
	default:
		ran = "ran  ach-cli environment status"
		pairs = []string{"↑↓", "move"}
	}
	if m.serverErr != nil {
		pairs = append(pairs, "s", "sign in")
	}
	return tuiKeys(append(pairs, "r", "reload", "q", "quit")...), ran
}

// working is the turning mark of a running command and how long it has run.
func (m tuiModel) working() string {
	frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	elapsed := time.Duration(m.spin) * tuiSpin
	return tuiPaint(green, string(frames[m.spin%len(frames)])+" Working…") + fmt.Sprintf(" %ds", int(elapsed.Seconds()))
}

// body is exactly h lines, each w wide.
func (m tuiModel) body(w, h int) []string {
	var out []string
	if m.running != "" || (m.tab <= tabAdd && len(m.out) > 0) {
		title, lines := "Output · finished", m.out
		switch {
		case m.running != "":
			title, lines = "Output · working", []string{
				m.working() + tuiPaint(dim, "  no key needed, the result shows here"), "", tuiPaint(dim, "$ "+m.running),
			}
		case m.failed:
			title = "Output · failed"
		}
		oh := tuiOutputHeight(len(lines), h)
		// The end of the output holds the result.
		out = tuiBox(title, append([]string{""}, lines[max(0, len(lines)-(oh-4)):]...), w, oh, false)
		h -= oh
	}
	var top []string
	e, hasEnv := m.selectedEnv()
	switch {
	case m.tab == tabInstalled && m.open:
		lines := m.openLines(e, w-4)
		top = tuiBox(tuiEnvTitle(e), lines[min(m.scroll, len(lines)):], w, h, true)
	case m.tab == tabInstalled:
		top = tuiBox("Installed", m.installedLines(w-4, h-2), w, h, true)
	case m.tab == tabAdd && m.form != nil:
		top = tuiBox("Install "+strings.Join(m.form.envs, ", "), m.formLines(), w, h, true)
	case m.tab == tabAdd:
		lw := max(28, w*2/5)
		title, lines := m.descLines(w - lw - 4)
		top = tuiBeside(
			tuiBox("Environments you can use", m.availLines(lw-4, h-2), lw, h, true),
			tuiBox(title, lines, w-lw, h, false))
	case m.tab == tabMCP:
		lw := max(40, w/2)
		title, lines := m.toolLines(w - lw - 4)
		top = tuiBeside(
			tuiBox("MCP servers", m.serverLines(lw-4, h-2), lw, h, true),
			tuiBox(title, lines, w-lw, h, false))
	default:
		th := min(len(m.envs)+7, max(8, h/2))
		title, lines := "Nothing installed", []string(nil)
		if hasEnv {
			title, lines = e.Name+" · what costs it", tuiCostLines(e, w-4)
		}
		top = append(
			tuiBox("Context · what every session started here loads", m.contextLines(w-4, th-2), w, th, true),
			tuiBox(title, lines, w, h-th, false)...)
	}
	return append(top, out...)
}

// tuiOutputHeight is the height of the Output box for n lines in a body of
// h: the lines with a blank one above and below, up to half the body.
func tuiOutputHeight(n, h int) int {
	return min(n+4, max(6, h/2))
}

// maxScroll is how far the open Environment scrolls: until its last line
// reaches the bottom of its box.
func (m tuiModel) maxScroll() int {
	e, ok := m.selectedEnv()
	if !ok {
		return 0
	}
	h := m.h - 3
	if m.notice != "" {
		h--
	}
	if m.serverErr != nil {
		h--
	}
	if len(m.out) > 0 {
		h -= tuiOutputHeight(len(m.out), h)
	}
	return max(0, len(m.openLines(e, m.w-4))-(h-2))
}

func tuiPad(s string, w int) string {
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

func tuiPadLeft(s string, w int) string {
	return strings.Repeat(" ", max(0, w-ansi.StringWidth(s))) + s
}

// tuiSelected draws row as the one under the cursor, w wide.
func tuiSelected(row string, w int) string {
	return tuiPaint(reverse, tuiPad(ansi.Truncate(ansi.Strip(row), w, "…"), w))
}

// tuiBox frames lines in a w by h box titled title; lines past its height
// are cut.
func tuiBox(title string, lines []string, w, h int, focused bool) []string {
	if h < 2 || w < 6 {
		return make([]string, max(0, h))
	}
	color := dim
	if focused {
		color = green
	}
	title = ansi.Truncate(title, w-6, "…")
	out := []string{tuiPaint(color, "┌─ "+title+" "+strings.Repeat("─", w-5-ansi.StringWidth(title))+"┐")}
	for i := range h - 2 {
		line := ""
		if i < len(lines) {
			line = ansi.Truncate(lines[i], w-4, "…")
		}
		out = append(out, tuiPaint(color, "│")+" "+tuiPad(line, w-4)+" "+tuiPaint(color, "│"))
	}
	return append(out, tuiPaint(color, "└"+strings.Repeat("─", w-2)+"┘"))
}

func tuiBeside(left, right []string) []string {
	out := make([]string, len(left))
	for i := range left {
		out[i] = left[i] + right[i]
	}
	return out
}

// tuiWindow is the h lines of lines that keep line cur in sight.
func tuiWindow(lines []string, cur, h int) []string {
	if h <= 0 {
		return nil
	}
	start := max(0, cur-h+1)
	return lines[start:min(len(lines), start+h)]
}

// tuiSection starts a named group of rows in list, a blank line around its
// name.
func tuiSection(list []string, name string) []string {
	if len(list) > 0 {
		list = append(list, "")
	}
	return append(list, tuiPaint(dim, name), "")
}

func tuiWidest(min int, names ...string) int {
	for _, n := range names {
		min = max(min, ansi.StringWidth(n))
	}
	return min
}

// envState is the mark, colour and wording of an Environment's state.
func (m tuiModel) envState(e tuiEnv) (mark, color, text string) {
	edited := countNoun(len(e.Edited), "file", "files") + " edited here"
	switch {
	case e.Server == nil && len(e.Edited) > 0:
		return "!", red, edited
	case e.Server == nil && m.serverErr != nil:
		return "·", dim, "not checked"
	case e.Server == nil:
		return "·", dim, "checking…"
	case e.Server.State == serverError:
		return "!", red, e.Server.Error
	case e.Server.State == serverUnknown:
		return "?", yellow, "version unknown: install once to record its version"
	case e.Server.State == serverChanged:
		return "↓", yellow, countNoun(len(e.Server.Changes), "change", "changes") + " on the server"
	case len(e.Edited) > 0:
		return "!", red, edited
	}
	return "✓", green, upToDate
}

func tuiCostCell(bytes int) string {
	if bytes == 0 {
		return "-"
	}
	return tokens(bytes)
}

func tuiEnvTitle(e tuiEnv) string {
	scope := "this folder"
	if e.global() {
		scope = scopeGlobal
	}
	return e.Name + " · " + scope + " · " + strings.Join(e.Targets, ", ")
}

func (m tuiModel) installedLines(w, h int) []string {
	switch {
	case !m.loaded:
		return []string{tuiPaint(dim, "reading what is installed…")}
	case m.loadErr != nil:
		return []string{tuiPaint(red, m.loadErr.Error())}
	case len(m.envs) == 0:
		return []string{
			"Nothing is installed here or globally.", "",
			"Press " + tuiPaint(green, "2") + " to add an Environment.",
		}
	}
	names, tools, states := []string{"environment"}, []string{"tools"}, []string{}
	for _, e := range m.envs {
		_, _, state := m.envState(e)
		names, tools, states = append(names, e.Name), append(tools, strings.Join(e.Targets, " ")), append(states, state)
	}
	nameW, toolsW := tuiWidest(0, names...), tuiWidest(0, tools...)
	// A narrow terminal keeps the state and counts the tools.
	count := 2+nameW+1+toolsW+1+7+3+tuiWidest(0, states...) > w
	if count {
		toolsW = len("5 tools")
	}
	head := tuiPaint(dim,
		"  "+tuiPad("environment", nameW)+" "+tuiPad("tools", toolsW)+" "+tuiPadLeft("context", 7)+"   state")
	list := make([]string, 0, len(m.envs)+5)
	cur := 0
	for i, e := range m.envs {
		if i == 0 || e.global() != m.envs[i-1].global() {
			section := "THIS FOLDER"
			if e.global() {
				section = "GLOBAL"
			}
			list = tuiSection(list, section)
		}
		t := strings.Join(e.Targets, " ")
		if count {
			t = countNoun(len(e.Targets), "tool", "tools")
		}
		mark, color, state := m.envState(e)
		row := tuiPaint(color, mark) + " " + tuiPad(e.Name, nameW) + " " + tuiPaint(dim, tuiPad(t, toolsW)) + " " +
			tuiPadLeft(tuiCostCell(e.Context.total()), 7) + "   " + tuiPaint(color, state)
		if i == m.cur[tabInstalled] {
			cur, row = len(list), tuiSelected(row, w)
		}
		list = append(list, row)
	}
	tail := m.contextTotalLines()
	return append(append([]string{head, ""}, tuiWindow(list, cur, h-3-len(tail))...), append([]string{""}, tail...)...)
}

// contextTotalLines is what a session started in the folder loads, as
// `environment status` words it.
func (m tuiModel) contextTotalLines() []string {
	var total bytes.Buffer
	renderContextTotal(&ui{w: &total, color: true}, m.context)
	return strings.Split(strings.TrimRight(total.String(), "\n"), "\n")
}

// openLines is the selected Environment in full: what it is, what changed
// on the server, what was edited here, and every item against every tool.
func (m tuiModel) openLines(e tuiEnv, w int) []string {
	lines := make([]string, 0, len(e.Items)+8)
	for _, a := range m.avail {
		if a.Name == e.Name && a.Description != "" {
			lines = tuiDescription(a.Description, w)
		}
	}
	mark, color, state := m.envState(e)
	lines = append(lines, tuiPaint(color, mark+" "+state))
	if e.Server != nil {
		for _, c := range e.Server.Changes {
			lines = append(lines,
				"  "+tuiPaint(opColor[hydrate.Op(c.Op[0])], c.Op)+" "+tuiPaint(dim, tuiPad(c.Kind, 12))+c.Name)
		}
	}
	for _, p := range e.Edited {
		lines = append(lines, "  "+tuiPaint(red, "!")+" "+tuiPaint(dim, tuiPad("edited", 12))+p)
	}
	if len(e.Edited) > 0 {
		force := []string{"environment", "install", "--force"}
		if e.global() {
			force = append(force, "-g")
		}
		lines = append(lines, tuiPaint(dim,
			"    an update keeps them; ach-cli "+strings.Join(force, " ")+" discards them"))
	}
	lines = append(lines, "")
	if m.files {
		lines = append(lines, tuiPaint(dim, "  "+tuiPad("kind", 13)+"file"))
		for _, v := range e.Files {
			lines = append(lines, "  "+tuiPaint(dim, tuiPad(v.Kind, 13))+v.Target)
		}
	} else {
		lines = append(lines, tuiGrid(e, w)...)
	}
	if e.Context.total() > 0 {
		lines = append(lines, "",
			"  "+tuiPaint(dim, tuiPad("context", 13))+"~"+tokens(e.Context.total())+" tokens ("+e.Context.split()+")")
	}
	return lines
}

// tuiGrid is one row per item and one column per target: ✓ where the item is
// installed, - where that tool got nothing from it.
func tuiGrid(e tuiEnv, w int) []string {
	cols := 0
	for _, t := range e.Targets {
		cols += len(t) + 2
	}
	names := make([]string, 0, len(e.Items))
	for _, it := range e.Items {
		names = append(names, it.Name)
	}
	nameW := max(12, min(tuiWidest(4, names...)+2, w-15-cols))
	head := "  " + tuiPad("kind", 13) + tuiPad("name", nameW)
	for _, t := range e.Targets {
		head += " " + t + " "
	}
	lines := []string{tuiPaint(dim, head)}
	for _, it := range e.Items {
		row := "  " + tuiPaint(dim, tuiPad(it.Kind, 13)) + tuiPad(ansi.Truncate(it.Name, nameW-1, "…"), nameW)
		for _, t := range e.Targets {
			mark := tuiPaint(dim, "-")
			if slices.Contains(it.Targets, t) {
				mark = tuiPaint(green, "✓")
			}
			left := (len(t) + 1) / 2
			row += strings.Repeat(" ", left) + mark + strings.Repeat(" ", len(t)+1-left)
		}
		lines = append(lines, row)
	}
	return lines
}

// tuiDescription opens a pane with text, a blank line around it; nothing for
// an empty text.
func tuiDescription(text string, w int) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return append(append([]string{""}, tuiWrap(text, w)...), "")
}

func tuiWrap(text string, w int) []string {
	lines := strings.Split(ansi.Wordwrap(strings.Join(strings.Fields(render.Plain(text)), " "), max(10, w), ""), "\n")
	for i, l := range lines {
		lines[i] = tuiPaint(dim, l)
	}
	return lines
}

// installedWhere says where env is hydrated, or "".
func (m tuiModel) installedWhere(env string) string {
	var where []string
	for _, e := range m.envs {
		switch {
		case e.Name != env:
		case e.global():
			where = append(where, scopeGlobal)
		default:
			where = append(where, "this folder")
		}
	}
	return strings.Join(where, " and ")
}

func (m tuiModel) availLines(w, h int) []string {
	prompt := tuiPaint(dim, "/ to filter")
	switch {
	case m.filtering:
		prompt = tuiPaint(green, "/ ") + m.filter + tuiPaint(green, "_")
	case m.filter != "":
		prompt = tuiPaint(green, "/ ") + m.filter
	}
	switch {
	case m.serverErr != nil && !m.availOK:
		return []string{tuiPaint(dim, "not loaded")}
	case !m.availOK:
		return []string{tuiPaint(dim, "asking the server…")}
	}
	rows := m.filtered()
	list := make([]string, 0, len(rows))
	for i, e := range rows {
		mark := tuiPaint(dim, "○")
		switch {
		case m.picked[e.Name]:
			mark = tuiPaint(green, "◉")
		case m.installedWhere(e.Name) != "":
			mark = tuiPaint(green, "✓")
		}
		row := mark + " " + e.Name
		if i == m.cur[tabAdd] {
			row = tuiSelected(row, w)
		}
		list = append(list, row)
	}
	count := tuiPaint(dim, fmt.Sprintf("%d of %d · ", len(rows), len(m.avail))) +
		tuiPaint(green, "✓") + tuiPaint(dim, " installed · ") + tuiPaint(green, "◉") + tuiPaint(dim, " chosen")
	return append(append([]string{prompt, ""}, tuiWindow(list, m.cur[tabAdd], h-4)...), "", count)
}

// descLines is what the Environment under the Add cursor brings.
func (m tuiModel) descLines(w int) (title string, lines []string) {
	rows := m.filtered()
	if len(rows) == 0 {
		return "No Environment", nil
	}
	e := rows[m.cur[tabAdd]]
	title = e.Name + " · not installed"
	if where := m.installedWhere(e.Name); where != "" {
		title = e.Name + " · installed: " + where
	}
	lines = tuiDescription(e.Description, w)
	d, asked := m.desc[e.Name]
	var denied *httpclient.ServerError
	switch {
	case d.err != nil && errors.As(d.err, &denied) && denied.Status == http.StatusForbidden:
		return title, append(lines, tuiPaint(yellow, "You are not in a team this Environment is authorized to."))
	case d.err != nil:
		return title, append(lines, tuiPaint(red, d.err.Error()))
	case !asked || d.view == nil:
		return title, append(lines, tuiPaint(dim, "asking the server…"))
	}
	section := func(label string, names []string) {
		for i, n := range names {
			if i > 0 {
				label = ""
			}
			lines = append(lines, tuiPaint(dim, tuiPad(label, 14))+n)
		}
	}
	runtime := func(items []render.RuntimeItem) (names []string) {
		for _, it := range items {
			names = append(names, it.ID)
		}
		return names
	}
	context := func(items []render.ContextItem) (names []string) {
		for _, it := range items {
			names = append(names, it.Name)
		}
		return names
	}
	before := len(lines)
	section("MCP servers", runtime(d.view.Runtime.MCPServers))
	section("A2A agents", runtime(d.view.Runtime.A2AAgents))
	section("Models", runtime(d.view.Runtime.Models))
	section("Instructions", context(d.view.Context.Instructions))
	section("Skills", context(d.view.Context.Skills))
	section("Plugins", context(d.view.Context.Plugins))
	section("Artifacts", context(d.view.Context.Artifacts))
	section("Prompts", context(d.view.Context.Prompts))
	if len(lines) == before {
		lines = append(lines, tuiPaint(dim, "It brings nothing to install."))
	}
	return title, lines
}

func (m tuiModel) formLines() []string {
	f := m.form
	radio := func(on bool) string {
		if on {
			return tuiPaint(green, "(•)")
		}
		return "( )"
	}
	rows := []string{
		tuiPaint(dim, "Where   ") + radio(!f.global) + " this folder   " + tuiPaint(dim, m.d.cwd),
		"        " + radio(f.global) + " global        " + tuiPaint(dim, "every folder on this machine"),
	}
	for i, id := range f.tools {
		label, box := "        ", "[ ]"
		if i == 0 {
			label = tuiPaint(dim, "Tools   ")
		}
		if f.ticked[id] {
			box = tuiPaint(green, "[x]")
		}
		rows = append(rows, label+box+" "+id)
	}
	rows[f.cur] = tuiSelected(rows[f.cur], ansi.StringWidth(rows[f.cur])+1)
	return append(rows[:2:2], append([]string{""}, rows[2:]...)...)
}

func (m tuiModel) serverLines(w, h int) []string {
	rows := m.serverRows()
	if len(rows) == 0 {
		switch {
		case m.serverErr != nil:
			return []string{tuiPaint(dim, "not loaded")}
		case !m.serversOK:
			return []string{tuiPaint(dim, "asking the server…")}
		}
		return []string{"No MCP server is installed here, and you may use none."}
	}
	names := make([]string, 0, len(rows))
	for _, s := range rows {
		names = append(names, s.name)
	}
	nameW := tuiWidest(6, names...)
	list := make([]string, 0, len(rows)+5)
	cur := 0
	for i, s := range rows {
		if i == 0 || (len(s.from) == 0) != (len(rows[i-1].from) == 0) {
			section := "IN THIS FOLDER'S SESSIONS"
			if len(s.from) == 0 {
				section = "NOT INSTALLED HERE"
			}
			list = tuiSection(list, section)
		}
		tools := ""
		switch t := m.tools[s.name]; {
		case errors.Is(t.err, errMCPAuthRequired):
			tools = tuiPaint(yellow, "sign in")
		case t.done && t.err == nil:
			tools = countNoun(len(t.tools), "tool", "tools")
		}
		row := "  " + tuiPad(s.name, nameW) + "  " + tuiPadLeft(tools, 9) + "  " + tuiPaint(dim, strings.Join(s.from, ", "))
		if i == m.cur[tabMCP] {
			cur, row = len(list), tuiSelected(row, w)
		}
		list = append(list, row)
	}
	return tuiWindow(list, cur, h)
}

// toolLines is the tools of the MCP server under the cursor.
func (m tuiModel) toolLines(w int) (title string, lines []string) {
	rows := m.serverRows()
	if len(rows) == 0 {
		return "No server", nil
	}
	s := rows[m.cur[tabMCP]]
	for _, c := range m.servers {
		if c.Name == s.name && c.Description != "" {
			lines = tuiDescription(c.Description, w)
		}
	}
	t := m.tools[s.name]
	switch {
	case errors.Is(t.err, errMCPAuthRequired):
		return s.name, append(lines, tuiPaint(yellow, "This server needs you to sign in. Press l."))
	case t.err != nil:
		return s.name, append(lines, tuiPaint(red, t.err.Error()))
	case !t.done:
		return s.name, append(lines, tuiPaint(dim, "asking the server…"))
	}
	// The gateway names a tool "<server>.<tool>".
	names := make([]string, 0, len(t.tools))
	for _, tool := range t.tools {
		names = append(names, strings.TrimPrefix(tool.Name, s.name+"."))
	}
	nameW := min(tuiWidest(4, names...), w/2)
	for i, tool := range t.tools {
		lines = append(lines,
			tuiPad(ansi.Truncate(names[i], nameW, "…"), nameW)+"  "+tuiPaint(dim, shortDescription(tool.Description)))
	}
	return s.name + " · " + countNoun(len(t.tools), "tool", "tools"), lines
}

func (m tuiModel) contextLines(w, h int) []string {
	switch {
	case !m.loaded:
		return []string{tuiPaint(dim, "reading what is installed…")}
	case len(m.envs) == 0:
		return []string{"Nothing is installed here or globally."}
	}
	names := make([]string, 0, len(m.envs))
	most := 0
	for _, e := range m.envs {
		name := e.Name
		if e.global() {
			name += " (global)"
		}
		names, most = append(names, name), max(most, e.Context.total())
	}
	nameW := tuiWidest(len("environment"), names...)
	row := func(name, instructions, skills, total string) string {
		return "  " + tuiPad(name, nameW) + tuiPadLeft(instructions, 14) + tuiPadLeft(skills, 20) + tuiPadLeft(total, 8)
	}
	barW := max(0, w-nameW-48)
	list := make([]string, 0, len(m.envs))
	for i, e := range m.envs {
		c := e.Context
		line := row(names[i], tuiCostCell(c.instructions), tuiCostCell(c.skills), tuiCostCell(c.total()))
		if i == m.cur[tabContext] {
			line = tuiSelected(line, ansi.StringWidth(line))
		}
		if most > 0 && c.total() > 0 {
			line += "  " + tuiPaint(green, strings.Repeat("█", max(1, barW*c.total()/most)))
		}
		list = append(list, line)
	}
	tail := m.contextTotalLines()
	head := tuiPaint(dim, row("environment", "instructions", "skill descriptions", "total"))
	list = tuiWindow(list, m.cur[tabContext], h-2-len(tail))
	return append(append([]string{head}, list...), append([]string{""}, tail...)...)
}

// tuiCostLines is what the context cost of e is made of.
func tuiCostLines(e tuiEnv, w int) []string {
	if len(e.costs) == 0 {
		return []string{tuiPaint(dim, "Nothing from this Environment loads into every session.")}
	}
	nameW := max(12, w-13-8)
	lines := make([]string, 0, len(e.costs))
	for _, c := range e.costs {
		name := tuiPad(ansi.Truncate(c.name, nameW-1, "…"), nameW)
		lines = append(lines, tuiPaint(dim, tuiPad(c.kind, 13))+name+tuiPadLeft(tokens(c.tokens), 8))
	}
	return lines
}
