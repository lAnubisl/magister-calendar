package app

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	collectorlog "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	"google.golang.org/protobuf/proto"
)

func TestTelemetryExportsAndFlushesWithLocalLogging(t *testing.T) {
	received := make(chan *collectorlog.ExportLogsServiceRequest, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/insert/opentelemetry/v1/logs" || r.Header.Get("VL-Stream-Fields") != "service.name,host.name" {
			t.Error("incorrect OTLP request path or stream headers")
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		request := new(collectorlog.ExportLogsServiceRequest)
		if err := proto.Unmarshal(data, request); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		received <- request
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "logs", "sync.log")
	logger, shutdown, err := newLogging(&Config{LogFile: path, LogLevel: "info",
		OTLPLogsEndpoint: server.URL + "/insert/opentelemetry/v1/logs"})
	if err != nil {
		t.Fatal(err)
	}
	logger = logger.WithGroup("job")
	logger.Debug("hidden debug log")
	logger.Info("test sync completed", "changed", 2)
	shutdown()
	local, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(local, []byte("hidden debug log")) || !bytes.Contains(local, []byte("test sync completed")) {
		t.Fatalf("local output/filter incorrect: %s", local)
	}
	select {
	case request := <-received:
		if len(request.ResourceLogs) != 1 {
			t.Fatalf("resources: %d", len(request.ResourceLogs))
		}
		resource := request.ResourceLogs[0]
		foundService := false
		for _, attr := range resource.Resource.Attributes {
			if attr.Key == "service.name" && attr.Value.GetStringValue() == "magister-calendar" {
				foundService = true
			}
		}
		if !foundService {
			t.Error("missing service.name")
		}
		records := resource.ScopeLogs[0].LogRecords
		if len(records) != 1 || records[0].Body.GetStringValue() != "test sync completed" || records[0].TimeUnixNano == 0 {
			t.Fatalf("unexpected OTLP records: %v", records)
		}
		if len(records[0].Attributes) != 2 {
			t.Errorf("expected inherited app and grouped job attributes: %v", records[0].Attributes)
		}
	default:
		t.Fatalf("shutdown returned without exporting queued log; local logs: %s", local)
	}
}

func TestTelemetryCanBeDisabled(t *testing.T) {
	local := slog.NewJSONHandler(io.Discard, nil)
	handler, shutdown, err := withTelemetry(local, &Config{}, slog.LevelInfo)
	if err != nil || handler != local {
		t.Fatal("disabled telemetry should retain original handler")
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// TestTelemetrySmoke is opt-in and emits one diagnostic log only. It never loads
// application config/credentials or calls the Magister/Google synchronization.
func TestTelemetrySmoke(t *testing.T) {
	endpoint := os.Getenv("MAGISTER_OTLP_SMOKE_ENDPOINT")
	if endpoint == "" {
		t.Skip("set MAGISTER_OTLP_SMOKE_ENDPOINT for a live OTLP-only diagnostic")
	}
	handler, shutdown, err := withTelemetry(slog.NewJSONHandler(io.Discard, nil), &Config{OTLPLogsEndpoint: endpoint}, slog.LevelInfo)
	if err != nil {
		t.Fatal(err)
	}
	slog.New(handler).Info("OpenTelemetry deployment verification", "verification", true)
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	if err := shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}
