// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/event"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/ackstorm/ach/config/crd"
	"github.com/ackstorm/ach/internal/config"
	"github.com/ackstorm/ach/internal/operator/crdschema"
	"github.com/ackstorm/ach/internal/operator/litellmconnboot"
	"github.com/ackstorm/ach/internal/operator/sourcedir"
)

// sourceDirPoll is how often `ach lite` re-reads the source folder.
const sourceDirPoll = 10 * time.Second

// liteMasterKeySecret is the in-memory Secret LiteLLMConnection/default
// points at in `ach lite`; it holds ACH_LITELLM_MASTER_KEY.
const liteMasterKeySecret = "litellm-master-key"

// runOperatorFromDir runs the operator with no Kubernetes API server: the ACH
// CRs come from dir (ACH_SOURCE_DIR) into an in-memory client, and
// sourcedir.Loop drives the reconcilers. LiteLLMConnection/default is built
// from the ACH_LITELLM_* environment platform-api and the forwarder read.
// KeyGrants are skipped: they exchange Kubernetes ServiceAccount tokens.
func runOperatorFromDir(ctx context.Context, dir string, d operatorDeps) error {
	bases, err := fs.Sub(crd.Bases, "bases")
	if err != nil {
		return err
	}
	schemas, err := crdschema.Load(bases)
	if err != nil {
		return err
	}
	c := sourcedir.NewClient(operatorScheme, schemas)

	endpoint, err := config.MustEnvNonEmpty("ACH_LITELLM_BASE_URL")
	if err != nil {
		return err
	}
	masterKey, err := config.MustEnvNonEmpty("ACH_LITELLM_MASTER_KEY")
	if err != nil {
		return err
	}
	if err := c.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: liteMasterKeySecret, Namespace: d.namespace},
		Data:       map[string][]byte{"master_key": []byte(masterKey)},
	}); err != nil {
		return fmt.Errorf("LiteLLM master-key Secret: %w", err)
	}
	if err := litellmconnboot.EnsureConnection(ctx, c, d.namespace, litellmconnboot.CRName, endpoint,
		liteMasterKeySecret, "master_key", ctrl.Log.WithName("litellmconnboot")); err != nil {
		return fmt.Errorf("unable to bootstrap LiteLLMConnection: %w", err)
	}

	// One channel for every kind (the loop reads the kind off the object),
	// as deep as the manager path's per-kind channels together.
	events := make(chan event.GenericEvent, resyncSourceChanCap*11)
	ch := newOperatorChannels(func() chan event.GenericEvent { return events })
	var kinds []sourcedir.Kind
	for _, r := range newOperatorReconcilers(c, d, ch) {
		if r.kind != "KeyGrant" {
			kinds = append(kinds, sourcedir.Kind{Kind: r.kind, Reconciler: r.reconciler})
		}
	}
	loop := &sourcedir.Loop{
		Dir:       dir,
		Namespace: d.namespace,
		Scheme:    operatorScheme,
		Schemas:   schemas,
		Client:    c,
		Kinds:     kinds,
		Events:    events,
		Poll:      sourceDirPoll,
		Log:       ctrl.Log.WithName("source-dir"),
	}
	if dir := os.Getenv("ACH_STATE_DIR"); dir != "" {
		loop.StateFile = filepath.Join(dir, "sourcedir-state.json")
	}
	fns := []func(context.Context) error{loop.Run}
	for _, run := range newOperatorRunnables(c, d, ch) {
		fns = append(fns, run.Start)
	}
	// Plain HTTP: there is no API server to authorize a scrape against.
	metrics, err := metricsserver.NewServer(metricsserver.Options{BindAddress: operatorFlags.metricsAddr}, nil, nil)
	if err != nil {
		return err
	}
	if metrics != nil { // nil at the default address "0"
		fns = append(fns, metrics.Start)
	}
	operatorSetupLog.Info("starting operator from a source folder", "dir", dir, "namespace", d.namespace)
	return runUntilFirstExit(ctx, fns...)
}
