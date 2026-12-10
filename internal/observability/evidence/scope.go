// SPDX-License-Identifier: Apache-2.0

package evidence

import (
	"errors"

	"github.com/ackstorm/ach/internal/litellm"
)

// ErrNoScope means a read was attempted without a valid Scope.
var ErrNoScope = errors.New("evidence: scope is required")

// Scope says whose data a read may touch. The only way to get one is a
// constructor; the zero value is invalid, so a forgotten Scope fails loudly
// instead of reading everything. A user scope reads one person's rows; the
// organization scope reads every row of the configured projects and is built
// only behind the admin check (obsapi.OrgScopeFrom).
type Scope struct {
	email   string
	org     bool
	team    bool     // org narrowed to members
	members []string // normalised emails; empty with team reads nothing
}

// NewUserScope scopes reads to one person's Langfuse user_id (their email).
func NewUserScope(email string) (Scope, error) {
	e := litellm.NormalizeEmail(email)
	if e == "" {
		return Scope{}, ErrNoScope
	}
	return Scope{email: e}, nil
}

// NewOrgScope scopes reads to every person in the configured projects.
func NewOrgScope() Scope { return Scope{org: true} }

// NewTeamScope scopes reads to the rows of these people (a team's members),
// in the configured projects. No member reads nothing.
func NewTeamScope(emails []string) Scope {
	s := Scope{org: true, team: true, members: []string{}}
	for _, e := range emails {
		if e = litellm.NormalizeEmail(e); e != "" {
			s.members = append(s.members, e)
		}
	}
	return s
}

// Members returns the team's emails, and whether the scope is a team.
func (s Scope) Members() ([]string, bool) { return s.members, s.team }

func (s Scope) Email() string { return s.email }
func (s Scope) Org() bool     { return s.org }
func (s Scope) Valid() bool   { return s.email != "" || s.org }
