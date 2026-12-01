// SPDX-License-Identifier: Apache-2.0
package cmd

import (
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ackstorm/ach/internal/cli/exit"
	"github.com/ackstorm/ach/plugins"
)

const skillDir = "ach-cli/skills/ach-cli"

// skillMain is the --skill value when the flag has no topic.
const skillMain = "main"

var skillFlag string

func init() {
	rootCmd.Flags().StringVar(&skillFlag, "skill", "",
		"Print the agent guide for ach-cli, or one of its topics with --skill=`topic`")
	rootCmd.Flags().Lookup("skill").NoOptDefVal = skillMain
}

// skillTopics lists the reference names --skill=<topic> accepts.
func skillTopics() []string {
	entries, _ := fs.ReadDir(plugins.ACHCLISkill, path.Join(skillDir, "references"))
	var out []string
	for _, e := range entries {
		out = append(out, strings.TrimSuffix(e.Name(), ".md"))
	}
	sort.Strings(out)
	return out
}

// writeSkill prints SKILL.md, or references/<topic>.md, followed by how to
// read the other topics: the guide's relative links point at files an agent
// without the plugin does not have.
func writeSkill(w io.Writer, topic string) error {
	file := path.Join(skillDir, "SKILL.md")
	if topic != skillMain {
		file = path.Join(skillDir, "references", topic+".md")
	}
	b, err := fs.ReadFile(plugins.ACHCLISkill, file)
	if err != nil {
		return &exit.CodedError{Code: exit.General, Msg: fmt.Sprintf("unknown --skill topic %q; topics: %s",
			topic, strings.Join(skillTopics(), ", "))}
	}
	_, _ = w.Write(b)
	_, _ = fmt.Fprintf(w, "\n---\nTopics (each `references/<topic>.md` link above): ach-cli --skill=<topic>, one of %s.\n",
		strings.Join(skillTopics(), ", "))
	return nil
}

// skillRequested reports whether the root was run as `ach-cli --skill[=topic]`.
func skillRequested(cmd *cobra.Command) bool {
	return cmd.Flags().Changed("skill")
}
