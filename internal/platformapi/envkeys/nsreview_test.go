// SPDX-License-Identifier: Apache-2.0

package envkeys

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

const nsAud = "https://ach.example.com"

func (k satKey) signClaims(t *testing.T, claims map[string]any) string {
	t.Helper()
	sg, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: k.key, KeyID: k.kid}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := jwt.Signed(sg).Claims(claims).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// nsClaims is a pod-bound token of ServiceAccount ach/agent, as the API
// server mints it; edit mutates a copy.
func nsClaims(edit func(c, k8s map[string]any)) map[string]any {
	k8s := map[string]any{
		"namespace":      "ach",
		"pod":            map[string]any{"name": "agent-0", "uid": "pod-uid"},
		"serviceaccount": map[string]any{"name": "agent", "uid": "sa-uid"},
	}
	c := map[string]any{
		"iss": satIssuer, "aud": []string{nsAud}, "sub": "system:serviceaccount:ach:agent",
		"exp": time.Now().Add(time.Hour).Unix(), "nbf": time.Now().Unix(), "kubernetes.io": k8s,
	}
	if edit != nil {
		edit(c, k8s)
	}
	return c
}

func TestNamespaceTokenReview(t *testing.T) {
	k, other := newSatKey(t, "k1"), newSatKey(t, "k1")
	verifier := NewSATokenVerifier((&fakeJWKS{keys: []satKey{k}}).fetch)
	object := func(o BoundObject, ok bool, err error) BoundObjectFunc {
		return func(context.Context, string) (BoundObject, bool, error) { return o, ok, err }
	}
	livePod, liveSA := object(BoundObject{UID: "pod-uid"}, true, nil), object(BoundObject{UID: "sa-uid"}, true, nil)
	boom := errors.New("api server down")

	for _, tc := range []struct {
		name      string
		token     string
		pod, sa   BoundObjectFunc
		requester string // "" = refused
		why       string // reviewedRequester's reason when refused
		err       error
	}{
		{name: "pod-bound token of this namespace", token: k.signClaims(t, nsClaims(nil)), requester: "ach/agent"},
		{name: "aud as a single string", token: k.signClaims(t, nsClaims(func(c, _ map[string]any) { c["aud"] = nsAud })), requester: "ach/agent"},
		{name: "another namespace", token: k.signClaims(t, nsClaims(func(_, k8s map[string]any) { k8s["namespace"] = "tenant-b" })), why: "unauthenticated"},
		{name: "another audience", token: k.signClaims(t, nsClaims(func(c, _ map[string]any) { c["aud"] = "https://other" })), why: "unauthenticated"},
		{name: "not yet valid", token: k.signClaims(t, nsClaims(func(c, _ map[string]any) { c["nbf"] = time.Now().Add(time.Hour).Unix() })), why: "unauthenticated"},
		{name: "signed by another key", token: other.signClaims(t, nsClaims(nil)), why: "unauthenticated"},
		{name: "no kubernetes.io claim", token: k.signClaims(t, nsClaims(func(c, _ map[string]any) { delete(c, "kubernetes.io") })), why: "unauthenticated"},
		{name: "pod gone", token: k.signClaims(t, nsClaims(nil)), pod: object(BoundObject{}, false, nil), why: "unauthenticated"},
		{name: "pod recreated under the same name", token: k.signClaims(t, nsClaims(nil)), pod: object(BoundObject{UID: "new-uid"}, true, nil), why: "unauthenticated"},
		{name: "pod deleted long ago", token: k.signClaims(t, nsClaims(nil)), pod: object(BoundObject{UID: "pod-uid", Deleted: time.Now().Add(-2 * time.Minute)}, true, nil), why: "unauthenticated"},
		{name: "pod terminating", token: k.signClaims(t, nsClaims(nil)), pod: object(BoundObject{UID: "pod-uid", Deleted: time.Now().Add(-10 * time.Second)}, true, nil), requester: "ach/agent"},
		{name: "ServiceAccount recreated", token: k.signClaims(t, nsClaims(nil)), sa: object(BoundObject{UID: "new-uid"}, true, nil), why: "unauthenticated"},
		{name: "pod uid claim empty, as is the object's", token: k.signClaims(t, nsClaims(func(_, k8s map[string]any) { k8s["pod"] = map[string]any{"name": "agent-0", "uid": ""} })), pod: object(BoundObject{}, true, nil), why: "unauthenticated"},
		{name: "ServiceAccount deleted long ago", token: k.signClaims(t, nsClaims(nil)), sa: object(BoundObject{UID: "sa-uid", Deleted: time.Now().Add(-2 * time.Minute)}, true, nil), why: "unauthenticated"},
		{name: "not pod-bound", token: k.signClaims(t, nsClaims(func(_, k8s map[string]any) { delete(k8s, "pod") })), why: "not_pod_bound"},
		{name: "pod read fails", token: k.signClaims(t, nsClaims(nil)), pod: object(BoundObject{}, false, boom), err: boom},
		{name: "ServiceAccount read fails", token: k.signClaims(t, nsClaims(nil)), sa: object(BoundObject{}, false, boom), err: boom},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pod, sa := tc.pod, tc.sa
			if pod == nil {
				pod = livePod
			}
			if sa == nil {
				sa = liveSA
			}
			st, err := NamespaceTokenReview("ach", verifier.Claims, pod, sa)(context.Background(), tc.token, nsAud)
			if !errors.Is(err, tc.err) {
				t.Fatalf("err = %v, want %v", err, tc.err)
			}
			if tc.err != nil {
				return
			}
			requester, why := reviewedRequester(st, nsAud)
			if requester != tc.requester || why != tc.why {
				t.Fatalf("requester, why = %q, %q; want %q, %q (review error %q)", requester, why, tc.requester, tc.why, st.Error)
			}
			if tc.requester != "" && (firstExtra(st.User.Extra[extraPodName]) != "agent-0" || firstExtra(st.User.Extra[extraPodUID]) != "pod-uid") {
				t.Fatalf("pod extras = %v", st.User.Extra)
			}
		})
	}
}
