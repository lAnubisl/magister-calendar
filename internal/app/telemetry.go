package app

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"github.com/go-logr/logr"
	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
)

// newOTelLogging adds OTLP export to local logging, keeping SDK diagnostics local.
func newOTelLogging(c *Config, local *slog.Logger, level slog.Level) (*slog.Logger, func()) {
	localDiagnostics := withLogMetadata(local)
	otel.SetLogger(logr.FromSlogHandler(localDiagnostics.Handler()))
	// Exporting exporter failures could create a feedback loop when the endpoint
	// is unavailable.
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		localDiagnostics.Error("OpenTelemetry logs export failed; local logs are retained", "error", err)
	}))
	handler, shutdown, telemetryErr := withTelemetry(local.Handler(), c, level)
	logger := withLogMetadata(slog.New(handler))
	if telemetryErr != nil {
		logger.Error("OpenTelemetry logs initialization failed; local logging remains enabled", "error", telemetryErr)
	}
	return logger, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
		defer cancel()
		if err := shutdown(ctx); err != nil {
			localDiagnostics.Error("OpenTelemetry logs export did not complete; local logs are retained", "error", err)
		}
	}
}

// withTelemetry keeps local output authoritative even if the remote backend fails.
// Shutdown must use a fresh context: the job context may already be cancelled.
func withTelemetry(local slog.Handler, c *Config, level slog.Level) (slog.Handler, func(context.Context) error, error) {
	noop := func(context.Context) error { return nil }
	if c.OTLPLogsEndpoint == "" {
		return local, noop, nil
	}
	exporter, err := otlploghttp.New(context.Background(),
		otlploghttp.WithEndpointURL(c.OTLPLogsEndpoint),
		otlploghttp.WithTimeout(5*time.Second),
		otlploghttp.WithHeaders(map[string]string{"VL-Stream-Fields": "service.name,host.name"}),
	)
	if err != nil {
		return local, noop, err
	}
	hostname, _ := os.Hostname()
	provider := sdklog.NewLoggerProvider(
		sdklog.WithResource(resource.NewSchemaless(
			attribute.String("service.name", "magister-calendar"),
			attribute.String("host.name", hostname),
		)),
		sdklog.WithProcessor(sdklog.NewBatchProcessor(exporter,
			sdklog.WithExportInterval(time.Second),
			sdklog.WithExportTimeout(5*time.Second),
			sdklog.WithMaxQueueSize(512),
			sdklog.WithExportMaxBatchSize(128),
		)),
	)
	remote := otelslog.NewHandler("magister-calendar", otelslog.WithLoggerProvider(provider))
	return &dualHandler{local: local, remote: remote, level: level}, provider.Shutdown, nil
}

// dualHandler applies the configured level to both outputs and preserves slog's
// attribute/group semantics. Each child receives its own record clone.
type dualHandler struct {
	local, remote slog.Handler
	level         slog.Level
}

func (h *dualHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= h.level && (h.local.Enabled(ctx, level) || h.remote.Enabled(ctx, level))
}
func (h *dualHandler) Handle(ctx context.Context, record slog.Record) error {
	var localErr, remoteErr error
	if h.local.Enabled(ctx, record.Level) {
		localErr = h.local.Handle(ctx, record.Clone())
	}
	if h.remote.Enabled(ctx, record.Level) {
		remoteErr = h.remote.Handle(ctx, record.Clone())
	}
	return errors.Join(localErr, remoteErr)
}
func (h *dualHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &dualHandler{local: h.local.WithAttrs(attrs), remote: h.remote.WithAttrs(attrs), level: h.level}
}
func (h *dualHandler) WithGroup(name string) slog.Handler {
	return &dualHandler{local: h.local.WithGroup(name), remote: h.remote.WithGroup(name), level: h.level}
}
