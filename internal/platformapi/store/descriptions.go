// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"

	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/refparse"
)

// Descriptions holds the spec.description texts of s.ns, by kind and name.
type Descriptions map[[2]string]string

// Descriptions reads every content object's and marketplace's description.
func (s *Store) Descriptions(ctx context.Context) (Descriptions, error) {
	return db.ListDescriptions(ctx, s.pool, s.ns)
}

// Of is the description of the item an Environment references as ref. A
// marketplace item (name@marketplace) has its marketplace's.
func (d Descriptions) Of(kind, ref string) string {
	if _, mkt, ok := refparse.Parse(ref); ok {
		return d[[2]string{kind + "marketplace", mkt}]
	}
	return d[[2]string{kind, ref}]
}

// Describe fills v.Descriptions for the content items v references.
func (v *EnvironmentView) Describe(d Descriptions) {
	for kind, refs := range map[string][]string{
		"plugin": v.Context.Plugins, "skill": v.Context.Skills, "prompt": v.Context.Prompts,
		"instruction": v.Context.Instructions, "artifact": v.Context.Artifacts,
	} {
		for _, ref := range refs {
			text := d.Of(kind, ref)
			if text == "" {
				continue
			}
			if v.Descriptions == nil {
				v.Descriptions = map[string]map[string]string{}
			}
			if v.Descriptions[kind] == nil {
				v.Descriptions[kind] = map[string]string{}
			}
			v.Descriptions[kind][ref] = text
		}
	}
}
