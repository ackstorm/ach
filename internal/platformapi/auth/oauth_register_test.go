// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"strings"
	"testing"
)

func errorField(t *testing.T, body, want string) {
	t.Helper()
	if !strings.Contains(body, `"error":"`+want+`"`) {
		t.Fatalf("error code: want %s, got %s", want, body)
	}
}

func TestRegister_BodyCapIs4KiB(t *testing.T) {
	f := newAS(t)
	const prefix, suffix = `{"redirect_uris":["http://127.0.0.1:5000/cb"],"padding":"`, `"}`
	atCap := prefix + strings.Repeat("x", 4<<10-len(prefix)-len(suffix)) + suffix
	if w := f.do(t, "POST", "/platform/oauth/register", atCap, nil); w.Code != 201 {
		t.Fatalf("body at the cap: %d %s", w.Code, w.Body)
	}
	over := prefix + strings.Repeat("x", 4<<10-len(prefix)-len(suffix)+1) + suffix
	if w := f.do(t, "POST", "/platform/oauth/register", over, nil); w.Code != 413 {
		t.Fatalf("oversized body: %d %s", w.Code, w.Body)
	}
}

func TestRegister_ClientNameCap(t *testing.T) {
	f := newAS(t)
	reg := func(n int) (int, string) {
		w := f.do(t, "POST", "/platform/oauth/register", map[string]any{
			"client_name": strings.Repeat("n", n), "redirect_uris": []string{"http://127.0.0.1:5000/cb"},
		}, nil)
		return w.Code, w.Body.String()
	}
	if code, body := reg(256); code != 201 {
		t.Fatalf("256 bytes: %d %s", code, body)
	}
	code, body := reg(257)
	if code != 400 {
		t.Fatalf("257 bytes: %d %s", code, body)
	}
	errorField(t, body, "invalid_client_metadata")
}
