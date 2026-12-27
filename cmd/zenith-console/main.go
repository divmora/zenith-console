// Command zenith-console runs Zenith Console: the self-hosted control plane
// for the Zenith coding agent.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/divmora/zenith-console/internal/auth"
	"github.com/divmora/zenith-console/internal/config"
	"github.com/divmora/zenith-console/internal/ee/license"
	"github.com/divmora/zenith-console/internal/egress"
	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/models"
	"github.com/divmora/zenith-console/internal/notify"
	"github.com/divmora/zenith-console/internal/server"
	"github.com/divmora/zenith-console/internal/store"
	"github.com/divmora/zenith-console/internal/tasks"
	"github.com/divmora/zenith-console/internal/version"
)

const usage = `zenith-console: self-hosted control plane for the Zenith coding agent

Usage:
  zenith-console serve     start the server (configured by ZENITH_CONSOLE_* environment variables)
  zenith-console migrate   apply database migrations and exit
  zenith-console version   print the version

See README.md for configuration.
`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) < 1 {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	switch args[0] {
	case "serve":
		if err := serve(log); err != nil {
			log.Error("fatal", "error", err)
			return 1
		}
	case "migrate":
		url, err := config.DatabaseURLFromEnv()
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			err = store.Migrate(ctx, url)
		}
		if err != nil {
			log.Error("migrate", "error", err)
			return 1
		}
		log.Info("database is up to date")
	case "egress-proxy":
		if err := egressProxy(args[1:], log); err != nil {
			log.Error("egress proxy", "error", err)
			return 1
		}
	case "version", "--version", "-v":
		fmt.Println(version.Version)
	case "help", "--help", "-h":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", args[0], usage)
		return 2
	}
	return 0
}

// egressProxy runs in the containers the executors start next to sandboxes
// limited to an allowlist; "wait" returns once that proxy is up.
func egressProxy(args []string, log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(args) > 0 && args[0] == "wait" {
		return egress.Wait(ctx)
	}
	return egress.Serve(ctx, os.Getenv, log)
}

func serve(log *slog.Logger) error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := store.OpenPostgres(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()

	lic := license.Default()
	server.LoadLicense(ctx, lic, cfg.LicenseKey, db, log)
	st := lic.Status()
	log.Info("licence", "state", st.State, "plan", st.Plan, "source", st.Source,
		"concurrency", st.Limits.Concurrency, "hosts", st.Limits.Hosts, "retention_days", st.Limits.RetentionDays)
	if cfg.SecretGenerated {
		log.Warn(config.Prefix + "SECRET is not set: generated one; sign-ins in progress during a restart will fail")
	}

	a, err := auth.New(ctx, cfg, db, lic, log)
	if err != nil {
		return err
	}
	sb := cfg.Sandbox
	proxyEnv := sb.ProxyEnv(os.Getenv)
	// A sandbox may outlive its task's timeout a little, to be read out.
	maxLifetime := sb.TaskTimeout + 15*time.Minute
	var limit *executor.Egress
	if !sb.EgressAllow.Empty() {
		limit = &executor.Egress{Allow: sb.EgressAllow, Image: sb.EgressImage, Lifetime: maxLifetime}
		if !lic.Has(license.Egress) {
			log.Warn("the sandbox egress allowlist needs a Divmora licence with the egress feature: tasks will not start until one is installed or the allowlist is unset")
		}
	}
	var exec executor.Executor = &executor.Docker{Binary: sb.Docker, Network: sb.Network, CPUs: sb.CPUs, Memory: sb.Memory, PIDs: sb.PIDs,
		ExtraEnv: proxyEnv, Egress: limit}
	if sb.Executor == "kubernetes" {
		k, err := executor.NewKubernetes(sb.Kube.Kubeconfig)
		if err != nil {
			return err
		}
		k.Namespace, k.ServiceAccount, k.CPU, k.Memory = sb.Kube.Namespace, sb.Kube.ServiceAccount, sb.CPUs, sb.Memory
		k.EphemeralStorage, k.NodeSelector, k.MaxLifetime = sb.Kube.EphemeralStorage, sb.Kube.NodeSelector, maxLifetime
		k.Tolerations, k.ExtraEnv, k.Egress = sb.Kube.Tolerations, proxyEnv, limit
		k.CacheClaim = sb.Kube.CacheClaim
		exec = k
		if !lic.Has(license.Kubernetes) {
			log.Warn("the Kubernetes executor needs a Divmora licence with the kubernetes feature: tasks will not start until one is installed")
		}
	}
	notifier := &notify.Notifier{Store: db, Log: log, Getenv: os.Getenv, PublicURL: cfg.PublicURL, Allowed: a.MayNotify}
	if m := cfg.SMTP; m.Addr != "" {
		notifier.Mail = &notify.Mailer{Addr: m.Addr, From: m.From, Username: m.Username, Password: m.Password, TLS: m.TLS}
		if u, err := url.Parse(cfg.PublicURL); err == nil {
			notifier.Mail.Hello = u.Hostname()
		}
	}
	runner := &tasks.Runner{
		Store: db, Lic: lic, Log: log, Notifier: notifier,
		Exec: exec,
		Cfg: tasks.Config{Image: sb.Image, DefaultModel: sb.DefaultModel, PassEnv: sb.PassEnv,
			TaskTimeout: sb.TaskTimeout, MaxConcurrency: sb.MaxConcurrency, CloneDepth: sb.CloneDepth, EgressLimited: limit != nil},
		PublicURL: cfg.PublicURL,
		Models:    &models.Service{Store: db, Getenv: os.Getenv, LegacySpec: sb.DefaultModel},
	}
	log.Info("sandbox", "executor", exec.Name(), "image", sb.Image, "network", sb.Network, "limit", runner.Limit(), "pass_env", sb.PassEnv, "egress_allow", sb.EgressAllow.String())
	srv := &server.Server{Store: db, Auth: a, License: lic, Log: log, LicenseFromEnv: cfg.LicenseKey != "", Tasks: runner, Getenv: os.Getenv,
		PublicURL: cfg.PublicURL, TriggerLabel: cfg.TriggerLabel, Models: runner.Models,
		Metrics: server.NewMetrics(db, lic), MetricsToken: cfg.MetricsToken, Notifier: notifier}
	runner.Observer = srv.Metrics
	go sweepSessions(ctx, db, log)
	runnerDone := make(chan struct{})
	go func() { runner.Run(ctx); close(runnerDone) }()
	defer func() { <-runnerDone }()
	notifierDone := make(chan struct{})
	go func() { notifier.Run(ctx); close(notifierDone) }()
	defer func() { <-notifierDone }()

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.Addr, "public_url", cfg.PublicURL, "version", version.Version)
		errc <- httpSrv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return httpSrv.Shutdown(shutdownCtx)
	}
	return nil
}

// sweepSessions deletes expired sessions every hour.
func sweepSessions(ctx context.Context, db store.Store, log *slog.Logger) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n, err := db.DeleteExpiredSessions(ctx); err != nil {
				log.Warn("delete expired sessions", "error", err)
			} else if n > 0 {
				log.Info("deleted expired sessions", "count", n)
			}
		}
	}
}
