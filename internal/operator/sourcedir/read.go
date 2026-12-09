// SPDX-License-Identifier: Apache-2.0

// Package sourcedir runs the operator's reconcilers with no Kubernetes API
// server (`ach lite`): it reads the ACH CRs from a folder into an in-memory
// client and drives the reconcilers itself.
package sourcedir

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"

	achv1alpha1 "github.com/ackstorm/ach/api/ach/v1alpha1"
	"github.com/ackstorm/ach/internal/operator/crdschema"
)

// Skipped is the outcome of a document Read leaves out.
type Skipped struct {
	File, Kind, Name, Reason string
}

// Read walks dir for *.yaml and *.yml files (hidden directories excluded) and
// returns every ACH object and Secret in them, ACH objects admitted against
// the CRD schemas. Other kinds (a Kustomization, an ExternalSecret) and
// KeyGrants, which need Kubernetes ServiceAccounts, come back in skipped. An
// object without a namespace lands in ns; one naming another namespace is an
// error. A Secret's stringData values expand ${VAR} from the environment, so
// the folder can hold references and never the values; an unset variable is
// an error. Any error fails the whole read: a half-applied folder is worse
// than the last good one.
func Read(ctx context.Context, dir, ns string, scheme *runtime.Scheme, schemas crdschema.Schemas) (objs []client.Object, skipped []Skipped, err error) {
	// A symlinked folder (git-sync's current -> rev-...) is walked through
	// its target, read as one snapshot.
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return nil, nil, fmt.Errorf("sourcedir: %w", err)
	}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != dir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if ext := filepath.Ext(path); ext != ".yaml" && ext != ".yml" {
			return nil
		}
		f, err := os.Open(path) // #nosec G304 -- the admin's source folder
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		rel, _ := filepath.Rel(dir, path)
		dec := utilyaml.NewYAMLOrJSONDecoder(f, 4096)
		for {
			var u map[string]any
			if err := dec.Decode(&u); errors.Is(err, io.EOF) {
				return nil
			} else if err != nil {
				return fmt.Errorf("%s: %w", rel, err)
			}
			if len(u) == 0 {
				continue
			}
			obj, skip, err := admit(ctx, u, ns, scheme, schemas)
			if err != nil {
				return fmt.Errorf("%s: %w", rel, err)
			}
			if skip != "" {
				kind, _ := u["kind"].(string)
				name, _, _ := unstructured.NestedString(u, "metadata", "name")
				skipped = append(skipped, Skipped{File: rel, Kind: kind, Name: name, Reason: skip})
				continue
			}
			objs = append(objs, obj)
		}
	})
	if err != nil {
		return nil, nil, fmt.Errorf("sourcedir: %w", err)
	}
	return objs, skipped, nil
}

func admit(ctx context.Context, u map[string]any, ns string, scheme *runtime.Scheme, schemas crdschema.Schemas) (client.Object, string, error) {
	apiVersion, _ := u["apiVersion"].(string)
	kind, _ := u["kind"].(string)
	gv, err := schema.ParseGroupVersion(apiVersion)
	if err != nil {
		return nil, "", err
	}
	switch {
	case gv == corev1.SchemeGroupVersion && kind == kindSecret:
		if err := expandStringData(u); err != nil {
			return nil, "", err
		}
	case gv.Group != achv1alpha1.GroupVersion.Group:
		return nil, "not an ACH kind", nil
	case kind == "KeyGrant":
		return nil, "needs Kubernetes ServiceAccounts", nil
	case kind == "LiteLLMConnection":
		return nil, "ach lite builds it from ACH_LITELLM_BASE_URL and ACH_LITELLM_MASTER_KEY", nil
	default:
		if err := schemas.Admit(ctx, u); err != nil {
			return nil, "", fmt.Errorf("%s: %w", kind, err)
		}
	}
	// What the API server sets, so `kubectl get -o yaml` output reads as
	// written; status comes from the reconcilers.
	delete(u, "status")
	for _, f := range []string{"resourceVersion", "uid", "generation", "creationTimestamp", "managedFields",
		"deletionTimestamp", "deletionGracePeriodSeconds", "selfLink"} {
		unstructured.RemoveNestedField(u, "metadata", f)
	}
	name, _, _ := unstructured.NestedString(u, "metadata", "name")
	if errs := validation.IsDNS1123Subdomain(name); len(errs) > 0 {
		return nil, "", fmt.Errorf("%s %q: metadata.name: %s", kind, name, strings.Join(errs, "; "))
	}
	switch got, _, _ := unstructured.NestedString(u, "metadata", "namespace"); {
	case got == "":
		if err := unstructured.SetNestedField(u, ns, "metadata", "namespace"); err != nil {
			return nil, "", err
		}
	case got != ns:
		return nil, "", fmt.Errorf("%s: namespace %q, want %q (or none)", kind, got, ns)
	}
	ro, err := scheme.New(gv.WithKind(kind))
	if err != nil {
		return nil, "", err
	}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u, ro); err != nil {
		return nil, "", fmt.Errorf("%s: %w", kind, err)
	}
	obj := ro.(client.Object)
	if s, ok := obj.(*corev1.Secret); ok {
		// The API server folds stringData into data; the in-memory client does not.
		if s.Data == nil && len(s.StringData) > 0 {
			s.Data = map[string][]byte{}
		}
		for k, v := range s.StringData {
			s.Data[k] = []byte(v)
		}
		s.StringData = nil
	}
	return obj, "", nil
}

func expandStringData(u map[string]any) error {
	sd, _ := u["stringData"].(map[string]any)
	for k, v := range sd {
		s, _ := v.(string)
		var missing []string
		sd[k] = os.Expand(s, func(name string) string {
			val, ok := os.LookupEnv(name)
			if !ok {
				missing = append(missing, name)
			}
			return val
		})
		if len(missing) > 0 {
			return fmt.Errorf("Secret stringData.%s: unset environment variable %s", k, strings.Join(missing, ", "))
		}
	}
	return nil
}
