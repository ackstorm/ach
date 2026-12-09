// SPDX-License-Identifier: Apache-2.0

// Package crdschema admits ACH objects the way the API server does for a CRD:
// it prunes unknown fields, applies the schema defaults, and validates against
// the OpenAPI schema and the x-kubernetes-validations (CEL) rules. `ach lite`
// reads its CRs from a folder with no API server; this is its admission.
package crdschema

import (
	"context"
	"fmt"
	"io/fs"

	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/defaulting"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/pruning"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/runtime"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

type kindSchema struct {
	structural *structuralschema.Structural
	openapi    validation.SchemaCreateValidator
	cel        *cel.Validator // nil when the CRD declares no rules
}

// Schemas holds one admission schema per CRD Kind.
type Schemas map[string]kindSchema

// Load reads every *.yaml CRD at the root of fsys and keeps the schema of its
// storage version.
func Load(fsys fs.FS) (Schemas, error) {
	files, err := fs.Glob(fsys, "*.yaml")
	if err != nil {
		return nil, err
	}
	out := Schemas{}
	for _, f := range files {
		b, err := fs.ReadFile(fsys, f)
		if err != nil {
			return nil, err
		}
		var crd apiextv1.CustomResourceDefinition
		if err := yaml.Unmarshal(b, &crd); err != nil {
			return nil, fmt.Errorf("crdschema: %s: %w", f, err)
		}
		for _, v := range crd.Spec.Versions {
			if !v.Storage || v.Schema == nil || v.Schema.OpenAPIV3Schema == nil {
				continue
			}
			var props apiextensions.JSONSchemaProps
			if err := apiextv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(v.Schema.OpenAPIV3Schema, &props, nil); err != nil {
				return nil, fmt.Errorf("crdschema: %s: %w", f, err)
			}
			ss, err := structuralschema.NewStructural(&props)
			if err != nil {
				return nil, fmt.Errorf("crdschema: %s: %w", f, err)
			}
			openapi, _, err := validation.NewSchemaValidator(&props)
			if err != nil {
				return nil, fmt.Errorf("crdschema: %s: %w", f, err)
			}
			out[crd.Spec.Names.Kind] = kindSchema{structural: ss, openapi: openapi,
				cel: cel.NewValidator(ss, true, celconfig.PerCallLimit)}
		}
	}
	return out, nil
}

// Admit prunes, defaults and validates obj (an unstructured object of a
// loaded Kind) in place.
func (s Schemas) Admit(ctx context.Context, obj map[string]any) error {
	kind, _ := obj["kind"].(string)
	ks, ok := s[kind]
	if !ok {
		return fmt.Errorf("crdschema: no CRD for kind %q", kind)
	}
	pruning.Prune(obj, ks.structural, true)
	defaulting.Default(obj, ks.structural)
	errs := validation.ValidateCustomResource(nil, obj, ks.openapi)
	if ks.cel != nil {
		celErrs, _ := ks.cel.Validate(ctx, nil, ks.structural, obj, nil, celconfig.RuntimeCELCostBudget)
		errs = append(errs, celErrs...)
	}
	return errs.ToAggregate()
}

// Default applies the schema defaults to a typed object of a loaded Kind, and
// leaves any other object alone. An in-memory client needs it on every read:
// it round-trips objects through JSON, where omitempty drops a defaulted
// empty list the API server would have kept.
func (s Schemas) Default(obj client.Object, kind string) error {
	ks, ok := s[kind]
	if !ok {
		return nil
	}
	u, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return err
	}
	defaulting.Default(u, ks.structural)
	return runtime.DefaultUnstructuredConverter.FromUnstructured(u, obj)
}
