// SPDX-License-Identifier: Apache-2.0
package cmd

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestAgentGuide_PrintsTheShippedSkill(t *testing.T) {
	t.Cleanup(func() {
		skillFlag = false
		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
	})
	src, err := os.ReadFile("../../../plugins/ach-cli/skills/ach-cli/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetArgs([]string{"--skill"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	firstLine := strings.SplitN(string(src), "\n", 3)[1]
	if !strings.Contains(got, firstLine) || !strings.Contains(got, "## Route the request") {
		t.Fatalf("--skill does not print the ach-cli skill:\n%.300s", got)
	}
	if strings.Contains(got, "references/") {
		t.Fatal("--skill still links to references/ files the agent does not have")
	}
	if !strings.Contains(got, "| install |") {
		t.Fatal("the routing table lost its labels")
	}
	for _, command := range []string{"ach-cli a2a list", "ach-cli a2a call"} {
		if !strings.Contains(got, command) {
			t.Errorf("--skill does not mention %q", command)
		}
	}
}

func TestAgentGuide_HelpPointsAgentsAtIt(t *testing.T) {
	if !strings.Contains(rootCmd.Short, "ach-cli --skill") {
		t.Fatal("root help does not mention ach-cli --skill")
	}
}
