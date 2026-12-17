// SPDX-License-Identifier: Apache-2.0

package quota

import (
	"strings"
	"testing"

	"github.com/ackstorm/ach/internal/db"
)

func TestBuildIndex_AlphaFirstPerKey(t *testing.T) {
	idx := buildIndex([]db.BackendQuotaRow{ // name ASC, as ListAllBackendQuotas returns
		{Name: "aaa", TargetKind: "A2AAgent", TargetName: "codex"},
		{Name: "bbb", TargetKind: "A2AAgent", TargetName: "codex", Models: []string{"agent.codex"}}, // lost its target
		{Name: "mmm", TargetKind: "A2AAgent", TargetName: "other", Models: []string{"agent.codex", "agent.other"}},
		{Name: "zzz", TargetKind: "A2AAgent", TargetName: "third", Models: []string{"agent.other"}},
	})
	for _, tc := range []struct{ key, want string }{
		{"target:codex", "aaa"}, {"target:other", "mmm"}, {"target:third", "zzz"},
		{"model:agent.codex", "mmm"}, // bbb lost its target, so its models do not count
		{"model:agent.other", "mmm"},
	} {
		var got db.BackendQuotaRow
		if name, ok := strings.CutPrefix(tc.key, "target:"); ok {
			got = idx.targets[targetKey{"A2AAgent", name}]
		} else {
			got = idx.models[strings.TrimPrefix(tc.key, "model:")]
		}
		if got.Name != tc.want {
			t.Errorf("%s → %q, want %q", tc.key, got.Name, tc.want)
		}
	}
}
