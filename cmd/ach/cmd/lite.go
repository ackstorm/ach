// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/ackstorm/ach/internal/config"
	"github.com/ackstorm/ach/internal/jwtkeys"
)

var liteModes = []string{"operator", "content-service", "platform-api", "forwarder", "gateway"}

var liteSourceDir string

var liteCmd = &cobra.Command{
	Use:   "lite --source-dir <dir>",
	Short: "Run all of ACH in one process tree, with no Kubernetes",
	Long: `Run ACH without Kubernetes: mint the JWT signing keys into
ACH_JWT_SECRET_DIR (default $ACH_STATE_DIR/jwt) if absent, run 'ach migrate',
then operator,
content-service, platform-api, forwarder and gateway as child processes of
this binary sharing this process's environment.

The operator reads the ACH resources (Environment, Plugin, Skill, ...) from
--source-dir instead of the Kubernetes API, and re-reads it every 10 s:
*.yaml files in any subfolder, other kinds skipped, KeyGrants skipped (they
need Kubernetes ServiceAccounts). Secrets for the resources (authSecretRef) go
in the same folder as kind: Secret, their stringData taking ${VAR} from the
environment. LiteLLM comes from ACH_LITELLM_BASE_URL and
ACH_LITELLM_MASTER_KEY for every service. Every service runs in the namespace
POD_NAMESPACE names (default "ach"). ACH_STATE_DIR (default /var/lib/ach)
holds the signing keys and the resources' status, so a restart resumes
instead of fetching every source again: keep it on a persistent volume.

The default bind addresses of the modes do not collide. The gateway needs
ACH_GATEWAY_PLATFORM_API_URL, ACH_GATEWAY_FORWARDER_URL and
ACH_GATEWAY_CONTENT_SERVICE_URL pointing at the local listeners.

SIGINT/SIGTERM is passed to every child. A child that exits on its own stops
the others and 'ach lite' exits non-zero, so the container runtime restarts
the set.`,
	Args: cobra.NoArgs,
	RunE: func(_ *cobra.Command, _ []string) error {
		if st, err := os.Stat(liteSourceDir); err != nil || !st.IsDir() {
			return fmt.Errorf("--source-dir %q is not a readable directory", liteSourceDir)
		}
		stateDir := cmp.Or(os.Getenv("ACH_STATE_DIR"), "/var/lib/ach")
		jwtDir := cmp.Or(os.Getenv("ACH_JWT_SECRET_DIR"), filepath.Join(stateDir, "jwt"))
		self, err := os.Executable()
		if err != nil {
			return err
		}
		shutdownTimeout, err := config.MustEnvDurationAtLeast("ACH_SHUTDOWN_TIMEOUT", 10*time.Second, time.Second)
		if err != nil {
			return err
		}
		logger := zap.New()
		if err := jwtkeys.EnsureSigningKeysDir(jwtDir, logger.WithName("jwtkeys")); err != nil {
			return err
		}
		// The children inherit these: the operator reads its resources from
		// ACH_SOURCE_DIR, and every service must agree on one namespace
		// (the operator reads ACH_NAMESPACE, the others POD_NAMESPACE).
		ns := cmp.Or(os.Getenv("POD_NAMESPACE"), "ach")
		if v := os.Getenv("ACH_NAMESPACE"); v != "" && v != ns {
			return fmt.Errorf("ACH_NAMESPACE=%q differs from POD_NAMESPACE=%q: "+
				"ach lite runs every service in one namespace; unset ACH_NAMESPACE", v, ns)
		}
		for k, v := range map[string]string{"ACH_SOURCE_DIR": liteSourceDir, "POD_NAMESPACE": ns, "ACH_NAMESPACE": ns,
			"ACH_JWT_SECRET_DIR": jwtDir, "ACH_STATE_DIR": stateDir} {
			if err := os.Setenv(k, v); err != nil {
				return err
			}
		}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		// Forwarder, platform-api and gateway drain for ACH_SHUTDOWN_TIMEOUT;
		// the margin keeps the kill behind that drain, as the chart's pod
		// grace period does.
		return runChildren(ctx, self, liteModes, shutdownTimeout+5*time.Second)
	},
}

func init() {
	liteCmd.Flags().StringVar(&liteSourceDir, "source-dir", "", "folder holding the ACH resources (required)")
	_ = liteCmd.MarkFlagRequired("source-dir")
	rootCmd.AddCommand(liteCmd)
}

// runChildren runs `self migrate` to completion, then `self <mode>` for every
// mode until ctx is cancelled or one of them exits. Children still running
// get SIGTERM, then SIGKILL after grace. It returns nil when ctx is
// cancelled after every child started and before any child exit is seen.
func runChildren(ctx context.Context, self string, modes []string, grace time.Duration) error {
	migrate := exec.CommandContext(ctx, self, "migrate")
	migrate.Stdout, migrate.Stderr = os.Stdout, os.Stderr
	if err := migrate.Run(); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	exits := make(chan error, len(modes))
	started := 0
	var first error
	for _, mode := range modes {
		// #nosec G204 -- self is this binary, mode comes from the fixed liteModes list
		child := exec.CommandContext(ctx, self, mode)
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		child.Cancel = func() error { return child.Process.Signal(syscall.SIGTERM) }
		child.WaitDelay = grace
		if err := child.Start(); err != nil {
			first = fmt.Errorf("start %s: %w", mode, err)
			cancel()
			break
		}
		started++
		go func() {
			err := child.Wait()
			if err == nil {
				err = errors.New("exit status 0")
			}
			exits <- fmt.Errorf("%s exited: %w", mode, err)
		}()
	}
	for range started {
		err := <-exits
		if first == nil && ctx.Err() == nil {
			first = err
		}
		cancel()
	}
	return first
}
