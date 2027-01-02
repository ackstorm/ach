// SPDX-License-Identifier: Apache-2.0

package opencode

import (
	"strings"
	"testing"
)

func TestAPISkill(t *testing.T) {
	s := apiSkill("https://ach.test/", "ackstorm", "ackstorm")
	md := s["files"].(map[string]string)["SKILL.md"]
	if s["name"] != "ackstorm-ach" || !strings.HasPrefix(md, "---\nname: ackstorm-ach\n") ||
		!strings.Contains(md, "ach-cli login https://ach.test --no-browser") ||
		!strings.Contains(md, "`https://ach.test`") || !strings.Contains(md, "opencode auth login ackstorm") ||
		!strings.Contains(md, "opencode auth login https://ach.test`") ||
		!strings.Contains(md, "ach-cli environment hydrate ackstorm -g --target opencode") ||
		!strings.Contains(md, "\n\nSetup ends here. Say so in one sentence and offer the next step: you create, from this same\nchat, a folder") ||
		strings.Contains(md, "{{") {
		t.Fatalf("%v", s)
	}
	if s["version"] != sha(md) || len(md) > 256<<10 {
		t.Fatalf("version %v size %d", s["version"], len(md))
	}

	if c := s["slash"].(map[string]string); c["name"] != "ach-setup" || c["description"] == "" || len(c) != 2 {
		t.Fatalf("slash %v: a name and a description only, never a prompt", c)
	}

	// No default Environment: its step is cut, the rest is unchanged.
	bare := apiSkill("https://ach.test/", "ackstorm", "")["files"].(map[string]string)["SKILL.md"]
	if strings.Contains(bare, "Install the baseline") || strings.Contains(bare, "{{") || !strings.Contains(bare, "ach-cli environment list") ||
		!strings.Contains(bare, "ach-cli environment hydrate <name> --target opencode") ||
		!strings.Contains(bare, "\n\nSetup ends here. Say so in one sentence and offer the next step: you create, from this same\nchat, a folder") ||
		!strings.Contains(bare, "\n\n### MCP servers\n") || !strings.Contains(bare, "nohup ach-cli mcp login <server> --device") ||
		!strings.Contains(bare, "opencode mcp add <server> --url https://ach.test/mcp/<server>") {
		t.Fatal(bare)
	}
}

func TestSkillName(t *testing.T) {
	for p, want := range map[string]string{"ackstorm": "ackstorm-ach", "ai-platform": "ai-platform-ach", strings.Repeat("a", 60): strings.Repeat("a", 60) + "-ach"} {
		if got, err := SkillName(p); err != nil || got != want {
			t.Fatalf("%q: %q %v", p, got, err)
		}
	}
	for _, p := range []string{strings.Repeat("a", 61), "a-", "a--b"} {
		if _, err := SkillName(p); err == nil {
			t.Fatalf("%q: want error", p)
		}
	}
}
