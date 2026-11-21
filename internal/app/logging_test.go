package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalLoggingAppendsAndFilters(t *testing.T) {
	base := t.TempDir()
	c := &Config{baseDir: base, LogFile: "nested/sync.log", LogLevel: "warn"}
	for i := 0; i < 2; i++ {
		logger, closeLogs, err := newLogging(c)
		if err != nil {
			t.Fatal(err)
		}
		logger.Info("filtered")
		logger.Warn("retained", "attempt", i)
		closeLogs()
	}
	data, err := os.ReadFile(filepath.Join(base, "nested", "sync.log"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(data, []byte("retained")) != 2 || bytes.Contains(data, []byte("filtered")) {
		t.Fatalf("incorrect appended logs: %s", data)
	}
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		fields := strings.Fields(string(line))
		if !strings.HasPrefix(fields[0], "time=") || !strings.HasSuffix(fields[0], "Z") || !bytes.Contains(line, []byte("app=magister-calendar")) || !bytes.Contains(line, []byte("level=WARN")) {
			t.Fatalf("missing metadata or UTC timestamp: %s", line)
		}
	}
}

func TestFailedExportRetainsLocalLogs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest) // Permanent failure, no retries.
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "sync.log")
	logger, closeLogs, err := newLogging(&Config{LogFile: path, LogLevel: "info", OTLPLogsEndpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	logger.Info("job completed despite backend failure")
	closeLogs()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("job completed despite backend failure")) || !bytes.Contains(data, []byte("local logs are retained")) {
		t.Fatalf("missing local record or export diagnostic: %s", data)
	}
}

func TestMainLogsConfigurationFailure(t *testing.T) {
	t.Chdir(t.TempDir())
	if code := Main(); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	data, err := os.ReadFile(defaultLogFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("msg=\"configuration error\"")) || !bytes.Contains(data, []byte("level=ERROR")) {
		t.Fatalf("missing structured startup error: %s", data)
	}
}

func TestConfigLogFileValidation(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "config.json")
	for _, logFile := range []string{"", "config.json", "private/mobile-tokens.json", "private/last-run.json", "nested/sync.log"} {
		data, err := json.Marshal(map[string]any{
			"school_url": "https://school.magister.net", "person_id": 1,
			"google_calendar_id": "calendar", "log_file": logFile,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		c, err := loadConfig(path)
		if logFile == "nested/sync.log" {
			if err != nil || c.path(c.LogFile) != filepath.Join(base, "nested", "sync.log") {
				t.Fatalf("valid log_file rejected or resolved incorrectly: %v", err)
			}
		} else if err == nil {
			t.Fatalf("unsafe log_file %q accepted", logFile)
		}
	}
}
