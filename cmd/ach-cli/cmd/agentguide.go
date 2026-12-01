// SPDX-License-Identifier: Apache-2.0
package cmd

import (
	"io"
	"regexp"

	"github.com/ackstorm/ach/plugins"
)

var skillFlag bool

func init() {
	rootCmd.Flags().BoolVar(&skillFlag, "skill", false, "Print the agent guide for ach-cli")
}

// referenceLink matches the skill's links to its references/ files, which an
// agent without the ach-cli plugin does not have; --help covers the commands.
var referenceLink = regexp.MustCompile(`\[([^\]]+)\]\(references/[^)]+\)`)

// writeSkill prints the ach-cli skill with its reference links reduced to
// their label.
func writeSkill(w io.Writer) {
	_, _ = io.WriteString(w, referenceLink.ReplaceAllString(plugins.ACHCLISkill, "$1"))
	_, _ = io.WriteString(w, "\n---\nFor a command's details, run `ach-cli <command> --help`.\n")
}
