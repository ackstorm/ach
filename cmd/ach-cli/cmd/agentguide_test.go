// SPDX-License-Identifier: Apache-2.0
package cmd

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func runSkill(t *testing.T, args ...string) (string, error) {
	t.Helper()
	t.Cleanup(func() {
		skillFlag = ""
		rootCmd.Flags().Lookup("skill").Changed = false
		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
	})
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetArgs(args)
	err := rootCmd.Execute()
	return out.String(), err
}

func TestAgentGuide_PrintsTheShippedGuide(t *testing.T) {
	want, err := os.ReadFile("../../../plugins/ach-cli/skills/ach-cli/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	got, err := runSkill(t, "--skill")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, string(want)) {
		t.Fatalf("--skill does not start with SKILL.md")
	}
	if !strings.Contains(got, "ach-cli --skill=<topic>") || !strings.Contains(got, "hydrate") {
		t.Fatalf("--skill does not list the topics:\n%s", got[len(want):])
	}
}

func TestAgentGuide_PrintsATopic(t *testing.T) {
	want, err := os.ReadFile("../../../plugins/ach-cli/skills/ach-cli/references/hydrate.md")
	if err != nil {
		t.Fatal(err)
	}
	got, err := runSkill(t, "--skill=hydrate")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, string(want)) {
		t.Fatalf("--skill=hydrate does not print references/hydrate.md")
	}
}

func TestAgentGuide_UnknownTopicNamesTheTopics(t *testing.T) {
	_, err := runSkill(t, "--skill=nope")
	if err == nil || !strings.Contains(err.Error(), "topics: ") || !strings.Contains(err.Error(), "login") {
		t.Fatalf("want an error listing the topics, got %v", err)
	}
}

func TestAgentGuide_HelpPointsAgentsAtIt(t *testing.T) {
	if !strings.Contains(rootCmd.Short, "ach-cli --skill") {
		t.Fatal("root help does not mention ach-cli --skill")
	}
}
