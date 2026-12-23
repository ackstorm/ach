// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/keystore"
)

func TestSetUpTrusted(t *testing.T) {
	who := keystore.IdPIdentity{Email: "new@x.com", Groups: []string{"eng"}}
	setup := func(t *testing.T) (*asFixture, *[]string) {
		f := newAS(t)
		var did []string
		f.deps.OAuthPKRenew = func(context.Context, string) (bool, error) { did = append(did, "check"); return true, nil }
		f.deps.Provision = func(_ context.Context, email string, groups []string) (string, error) {
			did = append(did, "provision "+email+" "+groups[0])
			return "uid", nil
		}
		waits := 1
		f.deps.Unattached = func(context.Context, string) ([]string, error) {
			if waits--; waits >= 0 {
				return []string{"demo"}, nil
			}
			return nil, nil
		}
		f.deps.OAuthPKLookup = func(context.Context, string) (*db.PkKeyInfo, error) { return nil, nil }
		f.deps.Mint = func(_ context.Context, email, userID, purpose string) (string, db.PkInsertRow, error) {
			did = append(did, "mint "+email+" "+userID+" "+purpose)
			return "", db.PkInsertRow{}, nil
		}
		return f, &did
	}

	t.Run("new user", func(t *testing.T) {
		f, did := setup(t)
		if ready, err := f.deps.setUpTrusted(context.Background(), who); err != nil || !ready {
			t.Fatalf("ready=%v err=%v", ready, err)
		}
		want := []string{"check", "provision new@x.com eng", "check", "mint new@x.com uid oauth"}
		if len(*did) != len(want) {
			t.Fatalf("did %v, want %v", *did, want)
		}
		for i := range want {
			if (*did)[i] != want[i] {
				t.Fatalf("did %v, want %v", *did, want)
			}
		}
	})

	// A revoke before the request, or while it waits, leaves the user out.
	for name, passes := range map[string]int{"revoked": 0, "revoked during the wait": 1} {
		t.Run(name, func(t *testing.T) {
			f, did := setup(t)
			n := 0
			f.deps.OAuthPKRenew = func(context.Context, string) (bool, error) { n++; return n <= passes, nil }
			if _, err := f.deps.setUpTrusted(context.Background(), who); !errors.Is(err, keystore.ErrLoginRequired) {
				t.Fatalf("err = %v", err)
			}
			for _, d := range *did {
				if d == "mint new@x.com uid oauth" {
					t.Fatal("minted for a revoked user")
				}
			}
		})
	}

	t.Run("revoked while the idle row is replaced", func(t *testing.T) {
		f, did := setup(t)
		revoked := false
		f.deps.OAuthPKRenew = func(context.Context, string) (bool, error) { return !revoked, nil }
		f.deps.OAuthPKLookup = func(context.Context, string) (*db.PkKeyInfo, error) {
			return &db.PkKeyInfo{KeyID: "pkid_idle"}, nil
		}
		f.deps.OAuthPKRevoke = func(context.Context, string) error { revoked = true; return nil }
		if _, err := f.deps.setUpTrusted(context.Background(), who); !errors.Is(err, keystore.ErrLoginRequired) {
			t.Fatalf("err = %v", err)
		}
		for _, d := range *did {
			if d == "mint new@x.com uid oauth" {
				t.Fatal("minted for a revoked user")
			}
		}
	})
}
