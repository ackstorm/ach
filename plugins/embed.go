// SPDX-License-Identifier: Apache-2.0

// Package plugins embeds the ach-cli skill so `ach-cli --skill` prints the copy
// that matches the binary, with no plugin installed.
package plugins

import "embed"

//go:embed ach-cli/skills/ach-cli/SKILL.md ach-cli/skills/ach-cli/references/*.md
var ACHCLISkill embed.FS
