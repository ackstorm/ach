// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/litellm"
)

// waitingFixture is an AS whose user still waits for Environment "demo" until
// the test empties *waiting.
func waitingFixture(t *testing.T) (*asFixture, *[]string) {
	t.Helper()
	f := withFakeDex(newAS(t), "new@x.com")
	waiting := []string{"demo"}
	f.deps.Unattached = func(context.Context, string) ([]string, error) { return waiting, nil }
	f.now = time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	f.deps.Now = func() time.Time { return f.now }
	f.mount()
	return f, &waiting
}

// A first sign-in gets no code until the operator has attached the person's
// shell team to their Environments.
func TestFirstSignInWaitsOnTheSetupPage(t *testing.T) {
	f, waiting := waitingFixture(t)
	state, cookie := startAuthorize(t, f, registerClient(t, f))
	w := f.do(t, "GET", "/platform/oauth/as-callback?code=dexcode&state="+state, nil, cookie)
	setup := w.Header().Get("Location")
	if w.Code != 302 || !strings.HasPrefix(setup, "https://ach.test/platform/oauth/setup?state=") {
		t.Fatalf("callback: %d %s", w.Code, setup)
	}
	setup = strings.TrimPrefix(setup, "https://ach.test")

	if w := f.do(t, "GET", setup, nil, nil); w.Code != 400 {
		t.Fatalf("another browser: %d", w.Code)
	}
	w = f.do(t, "GET", setup, nil, cookie)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `<noscript><meta http-equiv="refresh" content="2"></noscript>`) ||
		!strings.Contains(w.Body.String(), "Setting up your account") || !strings.Contains(w.Body.String(), "granting access: 1 Environments to go") {
		t.Fatalf("waiting: %d %s", w.Code, w.Body)
	}
	// The page's progress request reports and ends nothing.
	progress := map[string]string{"Cookie": cookie["Cookie"], "Accept": "application/json"}
	if w := f.do(t, "GET", setup, nil, progress); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"done":false,"waiting":1}` {
		t.Fatalf("progress while waiting: %d %s", w.Code, w.Body)
	}
	if w := f.do(t, "GET", setup, nil, map[string]string{"Accept": "application/json"}); w.Code != 400 {
		t.Fatalf("progress for another browser: %d", w.Code)
	}

	*waiting = nil
	if w := f.do(t, "GET", setup, nil, progress); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"done":true,"waiting":0}` {
		t.Fatalf("progress when set up: %d %s", w.Code, w.Body)
	}
	w = f.do(t, "GET", setup, nil, cookie)
	if loc := w.Header().Get("Location"); w.Code != 302 || !strings.HasPrefix(loc, "http://127.0.0.1:5000/cb?") || !strings.Contains(loc, "code=") {
		t.Fatalf("set up: %d %s", w.Code, loc)
	}
	if w := f.do(t, "GET", setup, nil, cookie); w.Code != 400 {
		t.Fatalf("the setup page is single use: %d", w.Code)
	}
}

// Past setupLimit the sign-in is refused, on every channel, with no credential.
func TestFirstSignInRefusedWhenSetupTakesTooLong(t *testing.T) {
	const reason = "could not be set up in time"
	t.Run("client", func(t *testing.T) {
		f, _ := waitingFixture(t)
		state, cookie := startAuthorize(t, f, registerClient(t, f))
		setup := strings.TrimPrefix(f.do(t, "GET", "/platform/oauth/as-callback?code=dexcode&state="+state, nil, cookie).Header().Get("Location"), "https://ach.test")
		f.now = f.now.Add(setupLimit - time.Second)
		if w := f.do(t, "GET", setup, nil, cookie); w.Code != 200 {
			t.Fatalf("inside the limit: %d", w.Code)
		}
		f.now = f.now.Add(time.Second)
		w := f.do(t, "GET", setup, nil, cookie)
		loc := w.Header().Get("Location")
		if w.Code != 302 || !strings.HasPrefix(loc, "http://127.0.0.1:5000/cb?") || strings.Contains(loc, "code=") ||
			mustQuery(t, loc, "error") != "access_denied" || !strings.Contains(mustQuery(t, loc, "error_description"), reason) {
			t.Fatalf("refusal: %d %s", w.Code, loc)
		}
	})
	t.Run("device", func(t *testing.T) {
		f, _ := waitingFixture(t)
		cid := registerClient(t, f)
		b := startDevice(t, f, cid)
		state, cookie := confirmCode(t, f, b.UserCode)
		setup := strings.TrimPrefix(f.do(t, "GET", "/platform/oauth/as-callback?code=dexcode&state="+state, nil, cookie).Header().Get("Location"), "https://ach.test")
		if w := f.do(t, "POST", "/platform/oauth/token", deviceTokenForm(cid, b.DeviceCode), formHdr); w.Code != 400 || !strings.Contains(w.Body.String(), "authorization_pending") {
			t.Fatalf("token while setting up: %d %s", w.Code, w.Body)
		}
		f.now = f.now.Add(setupLimit)
		if w := f.do(t, "GET", setup, nil, cookie); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), reason) {
			t.Fatalf("refusal page: %d %s", w.Code, w.Body)
		}
		if w := f.do(t, "POST", "/platform/oauth/token", deviceTokenForm(cid, b.DeviceCode), formHdr); w.Code != 400 ||
			!strings.Contains(w.Body.String(), "access_denied") || !strings.Contains(w.Body.String(), reason) {
			t.Fatalf("token after the refusal: %d %s", w.Code, w.Body)
		}
	})
	t.Run("console", func(t *testing.T) {
		f, _ := waitingFixture(t)
		f.mountConsole()
		w := f.do(t, "GET", "/platform/console/session/login?next=/console/", nil, nil)
		state := strings.TrimPrefix(w.Header().Get("Location"), "http://dex.test/auth?state=")
		binding := w.Result().Cookies()[0]
		cookie := map[string]string{"Cookie": binding.Name + "=" + binding.Value}
		setup := strings.TrimPrefix(f.do(t, "GET", "/platform/oauth/as-callback?code=dexcode&state="+state, nil, cookie).Header().Get("Location"), "https://ach.test")
		f.now = f.now.Add(setupLimit)
		w = f.do(t, "GET", setup, nil, cookie)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), reason) || len(w.Result().Cookies()) != 1 {
			t.Fatalf("refusal: %d %v %s", w.Code, w.Result().Cookies(), w.Body)
		}
	})
}

func TestUnattachedEnvironments(t *testing.T) {
	available := []byte(`{"type":"Available","status":"True"}`)
	flm := newFakeLiteLLM()
	flm.allTeams = []litellm.TeamListEntry{{TeamID: "id-default", TeamAlias: "default"}}
	flm.userInfoBehaviour = func(email string) (*litellm.UserInfo, error) {
		return &litellm.UserInfo{UserID: email, UserEmail: email, Teams: []string{"id-default"}}, nil
	}
	flm.accessGroups = []litellm.AccessGroupResponse{
		{AccessGroupID: "ga", AccessGroupName: "ach-env-a"}, {AccessGroupID: "gb", AccessGroupName: "ach-env-b"},
		{AccessGroupID: "gt", AccessGroupName: "ach-env-theirs"},
	}
	var shell *litellm.TeamListEntry
	flm.getTeamInfoBehaviour = func(string) (*litellm.TeamListEntry, error) {
		if shell == nil {
			return nil, &litellm.APIError{StatusCode: http.StatusNotFound, Path: "/team/info"}
		}
		return shell, nil
	}
	d := provisionDeps(flm)
	d.ListEnvironments = func(context.Context) ([]db.EnvironmentRow, error) {
		return []db.EnvironmentRow{
			{Name: "a", AuthorizedTeams: []string{"default"}, AvailableCondition: available},
			{Name: "b", AuthorizedTeams: []string{"default"}, AvailableCondition: available},
			{Name: "broken", AuthorizedTeams: []string{"default"}, AvailableCondition: []byte(`{"type":"Available","status":"False","reason":"UnresolvedReferences"}`)},
			{Name: "theirs", AuthorizedTeams: []string{"other"}, AvailableCondition: available},
		}, nil
	}
	check := func(what string, want []string) {
		t.Helper()
		got, err := d.unattachedEnvironments(context.Background(), "new@x.com")
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %v %v, want %v", what, got, err, want)
		}
	}
	check("no shell team", []string{"a", "b"})
	if flm.accessGroupLists != 1 {
		t.Fatalf("%d access-group lists for one check of two Environments, want 1", flm.accessGroupLists)
	}
	if req := flm.rec.lastCreateTeamReq; req == nil || req.TeamAlias != "ach-user-new@x.com" {
		t.Fatalf("the missing shell team was not created: %+v", req)
	}
	shell = &litellm.TeamListEntry{TeamID: "ach-user-new@x.com", AccessGroupIDs: []string{"ga"}}
	flm.rec.lastCreateTeamReq = nil
	check("attached to one", []string{"b"})
	if flm.rec.lastCreateTeamReq != nil {
		t.Fatal("an existing shell team was created again")
	}
	shell.AccessGroupIDs = []string{"gb", "ga"}
	check("attached to both", nil)
}
