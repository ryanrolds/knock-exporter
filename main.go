// knock-exporter receives Knock (knock.app) outbound webhooks and exposes
// what they report as Prometheus metrics.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/ryanrolds/knock-exporter/internal/webhook"
)

const (
	readHeaderTimeout = 10 * time.Second
	shutdownTimeout   = 10 * time.Second
)

type options struct {
	webhookAddress string
	metricsAddress string
	webhookPath    string
	tolerance      time.Duration
	includeTenant  bool
	environments   []webhook.Environment
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	opts, err := parseOptions(os.Args[1:], os.Getenv)
	if err != nil {
		logger.Error("invalid configuration", "error", err)
		os.Exit(2)
	}

	if err := run(opts, logger); err != nil {
		logger.Error("exited with error", "error", err)
		os.Exit(1)
	}
}

func parseOptions(args []string, getenv func(string) string) (*options, error) {
	env := func(key, fallback string) string {
		if value := getenv(key); value != "" {
			return value
		}

		return fallback
	}

	tolerance, err := time.ParseDuration(env("KNOCK_SIGNATURE_TOLERANCE", "5m"))
	if err != nil {
		return nil, fmt.Errorf("KNOCK_SIGNATURE_TOLERANCE: %w", err)
	}

	includeTenant, err := strconv.ParseBool(env("KNOCK_INCLUDE_TENANT", "false"))
	if err != nil {
		return nil, fmt.Errorf("KNOCK_INCLUDE_TENANT: %w", err)
	}

	opts := &options{}
	flags := flag.NewFlagSet("knock-exporter", flag.ContinueOnError)
	flags.StringVar(&opts.webhookAddress, "webhook.listen-address", env("WEBHOOK_LISTEN_ADDRESS", ":8080"),
		"address Knock posts webhooks to")
	flags.StringVar(&opts.metricsAddress, "metrics.listen-address", env("METRICS_LISTEN_ADDRESS", ":9464"),
		"address Prometheus scrapes")
	flags.StringVar(&opts.webhookPath, "webhook.path", env("WEBHOOK_PATH", "/webhook"), "path Knock posts webhooks to")
	flags.DurationVar(&opts.tolerance, "signature-tolerance", tolerance,
		"how far a webhook signature timestamp may be from the local clock")
	flags.BoolVar(&opts.includeTenant, "include-tenant", includeTenant, "add a tenant label to metrics")

	if err := flags.Parse(args); err != nil {
		return nil, err
	}

	// Secrets come from the environment only, so they stay out of process listings.
	opts.environments, err = parseEnvironments(getenv)
	if err != nil {
		return nil, err
	}

	return opts, nil
}

// parseEnvironments reads KNOCK_WEBHOOK_SECRETS ("development=secret,production=secret")
// or, for a single environment, KNOCK_WEBHOOK_SECRET with KNOCK_ENVIRONMENT.
func parseEnvironments(getenv func(string) string) ([]webhook.Environment, error) {
	environments := []webhook.Environment{}

	if secret := getenv("KNOCK_WEBHOOK_SECRET"); secret != "" {
		name := getenv("KNOCK_ENVIRONMENT")
		if name == "" {
			name = "default"
		}

		environments = append(environments, webhook.Environment{Name: name, Secret: secret})
	}

	for _, pair := range strings.Split(getenv("KNOCK_WEBHOOK_SECRETS"), ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}

		name, secret, found := strings.Cut(pair, "=")
		if !found || name == "" || secret == "" {
			return nil, errors.New("KNOCK_WEBHOOK_SECRETS: want name=secret pairs separated by commas")
		}

		environments = append(environments, webhook.Environment{Name: name, Secret: secret})
	}

	if len(environments) == 0 {
		return nil, errors.New("set KNOCK_WEBHOOK_SECRET or KNOCK_WEBHOOK_SECRETS")
	}

	return environments, nil
}

func run(opts *options, logger *slog.Logger) error {
	registry := prometheus.NewRegistry()
	registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	receiver := webhook.NewHandler(webhook.Config{
		Environments:  opts.environments,
		Tolerance:     opts.tolerance,
		IncludeTenant: opts.includeTenant,
	}, registry, logger)

	webhookMux := http.NewServeMux()
	webhookMux.Handle("POST "+opts.webhookPath, receiver)
	webhookMux.HandleFunc("GET /healthz", healthz)

	metricsMux := webhookMux
	servers := []*http.Server{{Addr: opts.webhookAddress, Handler: webhookMux, ReadHeaderTimeout: readHeaderTimeout}}

	// The webhook port faces the internet and the metrics port should not, so
	// they are separate listeners unless configured to the same address.
	if opts.metricsAddress != opts.webhookAddress {
		metricsMux = http.NewServeMux()
		metricsMux.HandleFunc("GET /healthz", healthz)
		servers = append(servers, &http.Server{
			Addr: opts.metricsAddress, Handler: metricsMux, ReadHeaderTimeout: readHeaderTimeout,
		})
	}

	metricsMux.Handle("GET /metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{EnableOpenMetrics: true}))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	failed := make(chan error, len(servers))
	for _, server := range servers {
		go func() {
			logger.Info("listening", "address", server.Addr)

			if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				failed <- err
			}
		}()
	}

	var err error
	select {
	case <-ctx.Done():
	case err = <-failed:
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	for _, server := range servers {
		err = errors.Join(err, server.Shutdown(shutdownCtx))
	}

	return err
}

func healthz(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}
