// SPDX-License-Identifier: Apache-2.0

package teams

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/ackstorm/ach/internal/litellm"
)

// Primary returns the one team a user's spend is charged to: fixed while the
// user belongs to it, else the first of departments the user belongs to,
// else the first team the user joined. member is the user's teams in join
// order; ACH's shell teams never count. "" means the user has no team.
func Primary(fixed string, departments, member []string) string {
	var own []string
	for _, t := range member {
		if !strings.HasPrefix(t, litellm.ShellTeamPrefix) && !strings.HasPrefix(t, litellm.UserShellPrefix) {
			own = append(own, t)
		}
	}
	if fixed != "" && slices.Contains(own, fixed) {
		return fixed
	}
	for _, d := range departments {
		if slices.Contains(own, d) {
			return d
		}
	}
	if len(own) > 0 {
		return own[0]
	}
	return ""
}

// ParseDepartments reads ACH_TEAMS_DEPARTMENTS: a JSON list of team aliases,
// most specific first. Empty means no list.
func ParseDepartments(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("ACH_TEAMS_DEPARTMENTS: %w", err)
	}
	seen := map[string]bool{}
	for _, d := range out {
		if d == "" || seen[d] {
			return nil, fmt.Errorf("ACH_TEAMS_DEPARTMENTS: empty or repeated team %q", d)
		}
		seen[d] = true
	}
	return out, nil
}
