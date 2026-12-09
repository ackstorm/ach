// SPDX-License-Identifier: Apache-2.0

package sourcedir

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	achv1alpha1 "github.com/ackstorm/ach/api/ach/v1alpha1"
	"github.com/ackstorm/ach/config/crd"
	"github.com/ackstorm/ach/internal/operator/crdschema"
)

const prompt = `apiVersion: ach.ackstorm.ai/v1alpha1
kind: Prompt
metadata:
  name: p1
spec:
  type: github
  github:
    repo: acme/prompts
    ref: %REF%
    path: AGENTS.md
  refresh:
    interval: 1h
    maxStaleness: 24h
`

const environment = `apiVersion: ach.ackstorm.ai/v1alpha1
kind: Environment
metadata:
  name: e1
spec:
  authorizedTeams: [run]
  runtime:
    models: [smart]
  context:
    prompts: [p1]
`

func setup(t *testing.T) (*runtime.Scheme, crdschema.Schemas) {
	t.Helper()
	s := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(s))
	utilruntime.Must(achv1alpha1.AddToScheme(s))
	bases, err := fs.Sub(crd.Bases, "bases")
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := crdschema.Load(bases)
	if err != nil {
		t.Fatal(err)
	}
	return s, schemas
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRead(t *testing.T) {
	s, schemas := setup(t)
	ctx := context.Background()
	dir := t.TempDir()
	write(t, dir, "prompts/p.yaml", strings.ReplaceAll(prompt, "%REF%", "main")+"---\n"+environment)
	write(t, dir, "kustomization.yaml", "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: [prompts]\n")
	write(t, dir, "kg.yml", "apiVersion: ach.ackstorm.ai/v1alpha1\nkind: KeyGrant\nmetadata: {name: k}\nspec: {}\n")
	write(t, dir, "secrets/s.yaml", "apiVersion: v1\nkind: Secret\nmetadata: {name: tok}\nstringData: {token: \"${SOURCEDIR_TEST_TOKEN}\"}\n")
	write(t, dir, ".git/ignored.yaml", "not: [valid")
	t.Setenv("SOURCEDIR_TEST_TOKEN", "s3cret")

	objs, skipped, err := Read(ctx, dir, "ach", s, schemas)
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 3 || len(skipped) != 2 {
		t.Fatalf("got %d objects, %d skipped (%+v); want 3 and 2", len(objs), len(skipped), skipped)
	}
	for _, o := range objs {
		if o.GetNamespace() != "ach" {
			t.Errorf("%s: namespace %q, want ach", o.GetName(), o.GetNamespace())
		}
		switch o := o.(type) {
		case *corev1.Secret:
			if string(o.Data["token"]) != "s3cret" || o.StringData != nil {
				t.Errorf("secret: data=%q stringData=%v; want the expanded value folded into data", o.Data, o.StringData)
			}
		case *achv1alpha1.Environment:
			if o.Spec.Context.Plugins == nil {
				t.Error("environment: CRD defaults not applied (context.plugins)")
			}
		}
	}

	for name, tc := range map[string]struct{ file, body, want string }{
		"CEL rule":        {"p.yaml", strings.Replace(strings.ReplaceAll(prompt, "%REF%", "main"), "interval: 1h", "interval: 48h", 1), "must be <= refresh.maxStaleness"},
		"other namespace": {"p.yaml", strings.Replace(strings.ReplaceAll(prompt, "%REF%", "main"), "  name: p1\n", "  name: p1\n  namespace: other\n", 1), `namespace "other"`},
		"unset variable":  {"s.yaml", "apiVersion: v1\nkind: Secret\nmetadata: {name: tok}\nstringData: {token: \"${SOURCEDIR_TEST_UNSET}\"}\n", "SOURCEDIR_TEST_UNSET"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, tc.file, tc.body)
			if _, _, err := Read(ctx, dir, "ach", s, schemas); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error naming %q", err, tc.want)
			}
		})
	}
}

// recorder is a reconciler that counts calls per name and adds a finalizer
// on first sight, as the real ones do.
type recorder struct {
	c     client.Client
	mu    sync.Mutex
	calls map[string]int
}

func (r *recorder) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	r.mu.Lock()
	r.calls[req.Name]++
	r.mu.Unlock()
	var p achv1alpha1.Prompt
	if err := r.c.Get(ctx, req.NamespacedName, &p); err != nil {
		return reconcile.Result{}, client.IgnoreNotFound(err)
	}
	if !p.DeletionTimestamp.IsZero() {
		p.Finalizers = nil
		return reconcile.Result{}, r.c.Update(ctx, &p)
	}
	if len(p.Finalizers) == 0 {
		p.Finalizers = []string{"ach.ackstorm.ai/test"}
		return reconcile.Result{}, r.c.Update(ctx, &p)
	}
	p.Status.ObservedGeneration = p.Generation
	return reconcile.Result{RequeueAfter: time.Hour}, r.c.Status().Update(ctx, &p)
}

func (r *recorder) count(name string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[name]
}

func TestLoop(t *testing.T) {
	s, schemas := setup(t)
	dir := t.TempDir()
	write(t, dir, "p.yaml", strings.ReplaceAll(prompt, "%REF%", "main"))
	c := NewClient(s, schemas)
	rec := &recorder{c: c, calls: map[string]int{}}
	l := &Loop{Dir: dir, Namespace: "ach", Scheme: s, Schemas: schemas, Client: c,
		Kinds:  []Kind{{Kind: "Prompt", Reconciler: rec}},
		Events: make(chan event.GenericEvent), Poll: time.Hour, Log: logr.Discard()}
	ctx := context.Background()
	l.applied, l.due, l.failures = map[key]string{}, map[key]time.Time{}, map[key]int{}
	get := func() *achv1alpha1.Prompt {
		var p achv1alpha1.Prompt
		if err := c.Get(ctx, client.ObjectKey{Namespace: "ach", Name: "p1"}, &p); err != nil {
			t.Fatal(err)
		}
		return &p
	}

	if err := l.sync(ctx); err != nil {
		t.Fatal(err)
	}
	l.pass(ctx)
	// First call adds the finalizer (a metadata change), so it runs again at once.
	if p := get(); rec.count("p1") != 2 || p.Generation != 1 || p.Status.ObservedGeneration != 1 || len(p.Finalizers) != 1 {
		t.Fatalf("calls=%d gen=%d observed=%d finalizers=%v", rec.count("p1"), p.Generation, p.Status.ObservedGeneration, p.Finalizers)
	}
	if at := l.due[key{"Prompt", client.ObjectKey{Namespace: "ach", Name: "p1"}}]; time.Until(at) < 59*time.Minute {
		t.Fatalf("RequeueAfter not honoured: due %v", at)
	}

	// Unchanged folder: nothing to do.
	if err := l.sync(ctx); err != nil {
		t.Fatal(err)
	}
	l.pass(ctx)
	if rec.count("p1") != 2 {
		t.Fatalf("an unchanged folder reconciled again: calls=%d", rec.count("p1"))
	}

	// A spec edit bumps the generation; the status and finalizer survive.
	write(t, dir, "p.yaml", strings.ReplaceAll(prompt, "%REF%", "v2"))
	if err := l.sync(ctx); err != nil {
		t.Fatal(err)
	}
	if p := get(); p.Generation != 2 || p.Status.ObservedGeneration != 1 || len(p.Finalizers) != 1 || p.Spec.GitHub.Ref != "v2" {
		t.Fatalf("after edit: gen=%d observed=%d finalizers=%v ref=%s", p.Generation, p.Status.ObservedGeneration, p.Finalizers, p.Spec.GitHub.Ref)
	}
	l.pass(ctx)
	if p := get(); p.Status.ObservedGeneration != 2 {
		t.Fatalf("edit not reconciled: observed=%d", p.Status.ObservedGeneration)
	}

	// A bad edit keeps the last good state.
	write(t, dir, "p.yaml", "apiVersion: ach.ackstorm.ai/v1alpha1\nkind: Prompt\nmetadata: {name: p1}\nspec: {type: github}\n")
	if err := l.sync(ctx); err == nil || get().Spec.GitHub.Ref != "v2" {
		t.Fatalf("a bad edit: err=%v, ref=%s; want an error and v2 kept", err, get().Spec.GitHub.Ref)
	}

	// Removing the file deletes the object once the finalizer drains.
	if err := os.Remove(filepath.Join(dir, "p.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := l.sync(ctx); err != nil {
		t.Fatal(err)
	}
	l.pass(ctx)
	var p achv1alpha1.Prompt
	if err := c.Get(ctx, client.ObjectKey{Namespace: "ach", Name: "p1"}, &p); err == nil {
		t.Fatalf("p1 still present after removal: finalizers=%v", p.Finalizers)
	}
}
