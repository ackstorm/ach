// SPDX-License-Identifier: Apache-2.0

package sourcedir

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/go-logr/logr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	achv1alpha1 "github.com/ackstorm/ach/api/ach/v1alpha1"
	"github.com/ackstorm/ach/internal/operator/crdschema"
)

// NewClient returns the in-memory client the reconcilers run against: every
// ACH kind has a status subresource, and every read applies the CRD defaults
// as the API server would have on write.
// ponytail: controller-runtime's fake client, built for tests; it holds a few
// hundred objects fine and keeps no state across restarts.
func NewClient(scheme *runtime.Scheme, schemas crdschema.Schemas) client.Client {
	var status []client.Object
	for gvk := range scheme.AllKnownTypes() {
		if gvk.GroupVersion() != achv1alpha1.GroupVersion || strings.HasSuffix(gvk.Kind, "List") {
			continue
		}
		if o, err := scheme.New(gvk); err == nil {
			if co, ok := o.(client.Object); ok {
				status = append(status, co)
			}
		}
	}
	def := func(obj runtime.Object) error {
		gvk, err := apiutil.GVKForObject(obj, scheme)
		if err != nil {
			return err
		}
		if co, ok := obj.(client.Object); ok {
			return schemas.Default(co, gvk.Kind)
		}
		return nil
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(status...).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if err := c.Get(ctx, key, obj, opts...); err != nil {
					return err
				}
				return def(obj)
			},
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if err := c.List(ctx, list, opts...); err != nil {
					return err
				}
				items, err := meta.ExtractList(list)
				if err != nil {
					return err
				}
				for _, it := range items {
					if err := def(it); err != nil {
						return err
					}
				}
				return meta.SetList(list, items)
			},
		}).Build()
}

// Kind names one reconciled kind; the loop runs kinds in slice order within
// a pass, so a kind should come after the kinds it reads.
type Kind struct {
	Kind       string
	Reconciler reconcile.Reconciler
}

type key struct {
	kind string
	name types.NamespacedName
}

// Loop keeps the in-memory client in step with the folder and drives the
// reconcilers: an object is reconciled when the folder changes, when its
// RequeueAfter comes due, after a failure (backing off up to 5 minutes), and
// when Events names it (the operator's 5-minute resync and platform-api's
// refresh signals).
// ponytail: one sequential pass at a time; a slow fetch delays the rest of
// the pass. Run kinds concurrently if a large folder makes passes slow.
type Loop struct {
	Dir       string
	Namespace string
	Scheme    *runtime.Scheme
	Schemas   crdschema.Schemas
	Client    client.Client
	Kinds     []Kind
	Events    <-chan event.GenericEvent
	Poll      time.Duration // how often the folder is re-read
	Log       logr.Logger
	// StateFile, when set, keeps each folder object's generation and status
	// across restarts (the API server's etcd does that on Kubernetes), so a
	// restart does not fetch every source again. "" keeps nothing.
	StateFile string

	applied  map[key]string // hash of what the folder last said, per object it owns
	due      map[key]time.Time
	failures map[key]int
	saved    []byte // what the state file holds now
}

// Run applies the folder, then loops until ctx ends. A folder that does not
// read at start is an error; a later bad edit is logged and the last good
// state kept.
func (l *Loop) Run(ctx context.Context) error {
	l.applied, l.due, l.failures = map[key]string{}, map[key]time.Time{}, map[key]int{}
	if err := l.restoreState(ctx); err != nil {
		return err
	}
	if err := l.sync(ctx); err != nil {
		return err
	}
	poll := time.NewTicker(l.Poll)
	defer poll.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		l.pass(ctx)
		select {
		case <-ctx.Done():
			return nil
		case ev := <-l.Events:
			if k, ok := l.keyOf(ev.Object); ok {
				l.due[k] = time.Time{}
			}
		case <-poll.C:
			if err := l.sync(ctx); err != nil {
				l.Log.Error(err, "source folder not applied; keeping the last good one", "dir", l.Dir)
			}
		case <-tick.C:
		}
	}
}

// sync makes the client match the folder for the objects the folder owns,
// bumping metadata.generation on a change as the API server does, and marks
// everything due when anything changed.
func (l *Loop) sync(ctx context.Context) error {
	objs, skipped, err := Read(ctx, l.Dir, l.Namespace, l.Scheme, l.Schemas)
	if err != nil {
		return err
	}
	want := map[key]client.Object{}
	hashes := map[key]string{}
	for _, o := range objs {
		k, ok := l.keyOf(o)
		if !ok {
			return fmt.Errorf("sourcedir: unknown kind %T", o)
		}
		if _, dup := want[k]; dup {
			return fmt.Errorf("sourcedir: %s %s is declared twice", k.kind, k.name.Name)
		}
		b, err := json.Marshal(o)
		if err != nil {
			return err
		}
		want[k], hashes[k] = o, fmt.Sprintf("%x", sha256.Sum256(b))
	}
	changed := false
	// What was written gets reconciled even when a later write fails.
	defer func() {
		if changed {
			l.markAllDue(ctx)
		}
	}()
	for k, o := range want {
		if l.applied[k] == hashes[k] {
			continue
		}
		_, owned := l.applied[k]
		switch err := l.put(ctx, o, owned); {
		case errors.Is(err, errStillDeleting):
			// Re-added before its finalizer drained: created again on a
			// later read, once it is gone.
			l.Log.Info("source folder: object still being deleted; will retry", "kind", k.kind, "name", k.name.Name)
			continue
		case err != nil:
			return fmt.Errorf("sourcedir: %s %s: %w", k.kind, k.name.Name, err)
		}
		l.applied[k], changed = hashes[k], true
	}
	for k := range l.applied {
		if _, ok := want[k]; ok {
			continue
		}
		o, err := l.newObject(k.kind)
		if err != nil {
			return err
		}
		o.SetNamespace(k.name.Namespace)
		o.SetName(k.name.Name)
		err = l.Client.Get(ctx, k.name, o)
		if err == nil && o.GetDeletionTimestamp() != nil {
			continue
		}
		if err == nil {
			err = l.Client.Delete(ctx, o)
		}
		if apierrors.IsNotFound(err) {
			delete(l.applied, k)
			continue
		}
		if err != nil {
			return fmt.Errorf("sourcedir: delete %s %s: %w", k.kind, k.name.Name, err)
		}
		// Owned until its finalizers drain, so the state file carries a pending
		// cleanup over a restart. No hash: a re-added file is applied again.
		l.applied[k], changed = "", true
	}
	if changed {
		for _, s := range skipped {
			l.Log.Info("source folder: document skipped", "file", s.File, "kind", s.Kind, "name", s.Name, "reason", s.Reason)
		}
		l.Log.Info("source folder applied", "dir", l.Dir, "objects", len(want))
	}
	return nil
}

var errStillDeleting = errors.New("still being deleted")

const kindSecret = "Secret"

// put creates o, or replaces the stored object's spec and metadata with o's
// and bumps its generation (status is a subresource and survives). An
// object the folder does not own yet must not exist: it was created by ach
// lite itself (LiteLLM's master-key Secret), and the folder may not replace it.
func (l *Loop) put(ctx context.Context, o client.Object, owned bool) error {
	cur := o.DeepCopyObject().(client.Object)
	err := l.Client.Get(ctx, client.ObjectKeyFromObject(o), cur)
	if apierrors.IsNotFound(err) {
		o.SetGeneration(1)
		return l.Client.Create(ctx, o)
	}
	if err != nil {
		return err
	}
	if cur.GetDeletionTimestamp() != nil {
		return errStillDeleting
	}
	if !owned {
		return errors.New("already defined by ach lite; rename it in the folder")
	}
	o.SetResourceVersion(cur.GetResourceVersion())
	o.SetGeneration(cur.GetGeneration() + 1)
	o.SetFinalizers(cur.GetFinalizers())
	return l.Client.Update(ctx, o)
}

func (l *Loop) markAllDue(ctx context.Context) {
	for _, kd := range l.Kinds {
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(achv1alpha1.GroupVersion.WithKind(kd.Kind + "List"))
		if err := l.Client.List(ctx, list, client.InNamespace(l.Namespace)); err != nil {
			l.Log.Error(err, "list", "kind", kd.Kind)
			continue
		}
		for _, it := range list.Items {
			l.due[key{kd.Kind, types.NamespacedName{Namespace: it.GetNamespace(), Name: it.GetName()}}] = time.Time{}
		}
	}
}

// savedObject is one folder object in the state file: the whole object
// (metadata, spec, status) and the hash of what the folder said.
type savedObject struct {
	Hash   string          `json:"hash"`
	Object json.RawMessage `json:"object"`
}

// restoreState puts back the folder objects as they were when the state
// file was written, finalizers and status included, and marks them owned
// with the hash they had. The first sync then updates what changed and
// deletes what went while the operator was down, through the finalizers, as
// the API server's etcd would have kept them on Kubernetes. A missing file
// is a first start; an unreadable one costs a full fetch, never a refusal to
// start.
func (l *Loop) restoreState(ctx context.Context) error {
	if l.StateFile == "" {
		return nil
	}
	b, err := os.ReadFile(l.StateFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("sourcedir: state file: %w", err)
	}
	var saved []savedObject
	if err := json.Unmarshal(b, &saved); err != nil {
		l.Log.Error(err, "state file unreadable; starting without it", "file", l.StateFile)
		return nil
	}
	for _, so := range saved {
		u := &unstructured.Unstructured{}
		if err := u.UnmarshalJSON(so.Object); err != nil {
			l.Log.Error(err, "state file: object skipped", "file", l.StateFile)
			continue
		}
		status := u.Object["status"]
		u.SetResourceVersion("")
		if err := l.Client.Create(ctx, u); err != nil {
			l.Log.Error(err, "state file: object not restored", "kind", u.GetKind(), "name", u.GetName())
			continue
		}
		if status != nil {
			u.Object["status"] = status
			if err := l.Client.Status().Update(ctx, u); err != nil {
				return fmt.Errorf("sourcedir: restore status of %s %s: %w", u.GetKind(), u.GetName(), err)
			}
		}
		l.applied[key{u.GetKind(), client.ObjectKeyFromObject(u)}] = so.Hash
	}
	l.saved = b
	return nil
}

// saveState writes the folder's ACH objects to the state file when they
// changed, atomically (write, then rename). Secrets stay out: they need no
// cleanup, and the file must not hold their values.
func (l *Loop) saveState(ctx context.Context) {
	if l.StateFile == "" {
		return
	}
	keys := l.ownedKeys()
	slices.SortFunc(keys, func(a, b key) int {
		return strings.Compare(a.kind+"/"+a.name.Name, b.kind+"/"+b.name.Name)
	})
	saved := make([]savedObject, 0, len(keys))
	for _, k := range keys {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(achv1alpha1.GroupVersion.WithKind(k.kind))
		if err := l.Client.Get(ctx, k.name, u); err != nil {
			continue
		}
		unstructured.RemoveNestedField(u.Object, "metadata", "resourceVersion")
		ob, err := u.MarshalJSON()
		if err != nil {
			continue
		}
		saved = append(saved, savedObject{Hash: l.applied[k], Object: ob})
	}
	b, err := json.Marshal(saved)
	if err != nil || bytes.Equal(b, l.saved) {
		return
	}
	tmp := l.StateFile + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		l.Log.Error(err, "state file not written", "file", l.StateFile)
		return
	}
	if err := os.Rename(tmp, l.StateFile); err != nil {
		l.Log.Error(err, "state file not written", "file", l.StateFile)
		return
	}
	l.saved = b
}

// ownedKeys lists the ACH objects the folder owns.
func (l *Loop) ownedKeys() []key {
	var out []key
	for k := range l.applied {
		if k.kind != kindSecret {
			out = append(out, k)
		}
	}
	return out
}

// pass reconciles every due object, kinds in order.
func (l *Loop) pass(ctx context.Context) {
	now := time.Now()
	var ready []key
	for k, at := range l.due {
		if !at.After(now) {
			ready = append(ready, k)
		}
	}
	order := map[string]int{}
	for i, kd := range l.Kinds {
		order[kd.Kind] = i
	}
	slices.SortFunc(ready, func(a, b key) int {
		if d := order[a.kind] - order[b.kind]; d != 0 {
			return d
		}
		return strings.Compare(a.name.Name, b.name.Name)
	})
	for _, k := range ready {
		if ctx.Err() != nil {
			return
		}
		l.reconcile(ctx, k)
	}
	if len(ready) > 0 {
		l.saveState(ctx)
	}
}

// maxImmediate bounds the re-runs a reconcile that keeps changing its own
// object gets within one pass.
const maxImmediate = 5

// reconcile runs k's reconciler and schedules the next run. When the
// reconciler changed the object's spec or metadata (a finalizer added or
// drained) it runs again at once, as the API server's watch event would
// cause; a status-only write does not.
func (l *Loop) reconcile(ctx context.Context, k key) {
	var rec reconcile.Reconciler
	for _, kd := range l.Kinds {
		if kd.Kind == k.kind {
			rec = kd.Reconciler
		}
	}
	delete(l.due, k)
	if rec == nil { // a kind lite does not run (KeyGrant), named by a resync event
		return
	}
	for range maxImmediate {
		before := l.fingerprint(ctx, k)
		res, err := rec.Reconcile(ctx, reconcile.Request{NamespacedName: k.name})
		if err != nil {
			l.failures[k]++
			l.due[k] = time.Now().Add(backoff(l.failures[k]))
			l.Log.Error(err, "reconcile failed", "kind", k.kind, "name", k.name.Name, "retryIn", backoff(l.failures[k]))
			return
		}
		delete(l.failures, k)
		switch {
		case res.RequeueAfter > 0:
			l.due[k] = time.Now().Add(res.RequeueAfter)
		case res.Requeue: //nolint:staticcheck // the reconcilers still return it
			l.due[k] = time.Now().Add(time.Second)
		}
		after := l.fingerprint(ctx, k)
		if after == before || after == "" {
			return
		}
	}
}

// fingerprint is k's stored object without its status and resourceVersion;
// "" when it is gone.
func (l *Loop) fingerprint(ctx context.Context, k key) string {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(achv1alpha1.GroupVersion.WithKind(k.kind))
	if err := l.Client.Get(ctx, k.name, u); err != nil {
		return ""
	}
	delete(u.Object, "status")
	unstructured.RemoveNestedField(u.Object, "metadata", "resourceVersion")
	b, _ := json.Marshal(u.Object)
	return string(b)
}

func (l *Loop) keyOf(o client.Object) (key, bool) {
	gvk, err := apiutil.GVKForObject(o, l.Scheme)
	if err != nil {
		return key{}, false
	}
	return key{gvk.Kind, client.ObjectKeyFromObject(o)}, true
}

func (l *Loop) newObject(kind string) (client.Object, error) {
	gv := achv1alpha1.GroupVersion
	if kind == kindSecret {
		gv = schema.GroupVersion{Version: "v1"}
	}
	o, err := l.Scheme.New(gv.WithKind(kind))
	if err != nil {
		return nil, err
	}
	return o.(client.Object), nil
}

func backoff(failures int) time.Duration {
	d := time.Second << min(failures, 9)
	return min(d, 5*time.Minute)
}
