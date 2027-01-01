package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	// Import embedded timezone data to support timezones when the host OS has no tzdata.
	_ "time/tzdata"
)

// Config contains the complete configuration for one scheduled execution.
// Paths are resolved against the JSON file, never cron's working directory.
type Config struct {
	SchoolURL               string        `json:"school_url"`
	PersonID                int64         `json:"person_id"`
	MagisterTokens          string        `json:"magister_token_file"`
	GoogleServiceAccount    string        `json:"google_service_account_file"`
	GoogleTokens            string        `json:"google_token_cache_file"`
	GoogleCalendarID        string        `json:"google_calendar_id"`
	StateDir                string        `json:"state_dir"`
	Timezone                string        `json:"timezone"`
	DaysAhead               int           `json:"days_ahead"`
	DaysBack                int           `json:"days_back"`
	ChunkDays               int           `json:"chunk_days"`
	AllowEmpty              bool          `json:"allow_empty"`
	HTTPTimeout, RunTimeout time.Duration `json:"-"`
	Retry                   RetryPolicy   `json:"-"`
	LogLevel                string        `json:"log_level"`
	LogFile                 string        `json:"log_file"`
	OTLPLogsEndpoint        string        `json:"otlp_logs_endpoint"`
	baseDir                 string
	location                *time.Location
}

// configJSON keeps human-readable durations separate from runtime durations.
// Embedding the alias gives ordinary settings their Config JSON tags.
type configFields Config
type configJSON struct {
	*configFields
	HTTPTimeout string `json:"http_timeout"`
	RunTimeout  string `json:"run_timeout"`
	MaxRetries  int    `json:"http_max_retries"`
	BaseDelay   string `json:"http_retry_base_delay"`
	MaxDelay    string `json:"http_retry_max_delay"`
}

func loadConfig(path string) (*Config, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(absolute)
	if err != nil {
		return nil, errors.New("cannot read configuration file; create config.json from config.example.json in the working directory")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil {
		return nil, errors.New("cannot read JSON configuration")
	}
	if len(data) > 1<<20 {
		return nil, errors.New("configuration must not exceed 1 MiB")
	}
	// Check the flat object before typed decoding: encoding/json otherwise accepts
	// duplicate keys and treats null as an omitted scalar, hiding configuration errors.
	shape := json.NewDecoder(bytes.NewReader(data))
	if token, err := shape.Token(); err != nil || token != json.Delim('{') {
		return nil, errors.New("configuration must be a JSON object")
	}
	seen := make(map[string]bool)
	for shape.More() {
		key, err := shape.Token()
		if err != nil {
			return nil, errors.New("invalid JSON configuration field")
		}
		name, ok := key.(string)
		if !ok || seen[strings.ToLower(name)] {
			return nil, errors.New("duplicate JSON configuration field")
		}
		seen[strings.ToLower(name)] = true
		var value json.RawMessage
		if err := shape.Decode(&value); err != nil {
			return nil, errors.New("invalid JSON configuration value")
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return nil, fmt.Errorf("configuration field %q must not be null", name)
		}
	}
	c := &Config{
		baseDir:              filepath.Dir(absolute),
		MagisterTokens:       "private/mobile-tokens.json",
		GoogleServiceAccount: "private/google-service-account.json",
		GoogleTokens:         "private/google-service-tokens.json",
		StateDir:             "private", Timezone: "Europe/Amsterdam",
		DaysAhead: 21, DaysBack: 1, ChunkDays: 7,
		AllowEmpty: true, LogLevel: "info", LogFile: defaultLogFile,
	}
	raw := &configJSON{configFields: (*configFields)(c), HTTPTimeout: "30s", RunTimeout: "10m", MaxRetries: 3, BaseDelay: "500ms", MaxDelay: "30s"}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return nil, fmt.Errorf("invalid JSON configuration: %w", err)
	}
	if raw == nil {
		return nil, errors.New("configuration must be a JSON object")
	}
	if decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("configuration must contain exactly one JSON object")
	}
	c.SchoolURL = strings.TrimRight(c.SchoolURL, "/")
	for _, setting := range []struct {
		name            string
		value, min, max int
	}{
		{"days_ahead", c.DaysAhead, 1, 365}, {"days_back", c.DaysBack, 0, 31},
		{"chunk_days", c.ChunkDays, 1, 31}, {"http_max_retries", raw.MaxRetries, 0, 10},
	} {
		if setting.value < setting.min || setting.value > setting.max {
			return nil, fmt.Errorf("%s must be an integer between %d and %d", setting.name, setting.min, setting.max)
		}
	}
	duration := func(key, value string, minDuration, maxDuration time.Duration) (time.Duration, error) {
		x, e := time.ParseDuration(value)
		if e != nil || x < minDuration || x > maxDuration {
			return 0, fmt.Errorf("%s must be a duration between %s and %s", key, minDuration, maxDuration)
		}
		return x, nil
	}
	if c.PersonID <= 0 {
		return nil, errors.New("person_id must be the timetable owner's positive person ID")
	}
	if c.HTTPTimeout, err = duration("http_timeout", raw.HTTPTimeout, time.Second, 5*time.Minute); err != nil {
		return nil, err
	}
	if c.RunTimeout, err = duration("run_timeout", raw.RunTimeout, time.Second, 24*time.Hour); err != nil {
		return nil, err
	}
	c.Retry.MaxRetries = raw.MaxRetries
	if c.Retry.BaseDelay, err = duration("http_retry_base_delay", raw.BaseDelay, time.Millisecond, time.Minute); err != nil {
		return nil, err
	}
	if c.Retry.MaxDelay, err = duration("http_retry_max_delay", raw.MaxDelay, time.Millisecond, 5*time.Minute); err != nil {
		return nil, err
	}
	if c.Retry.MaxDelay < c.Retry.BaseDelay {
		return nil, errors.New("http_retry_max_delay must not be less than http_retry_base_delay")
	}
	u, e := url.Parse(c.SchoolURL)
	if e != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || !strings.HasSuffix(strings.ToLower(u.Hostname()), ".magister.net") || (u.Port() != "" && u.Port() != "443") {
		return nil, errors.New("school_url must be an HTTPS school host under magister.net")
	}
	c.SchoolURL = strings.ToLower(c.SchoolURL)
	if c.GoogleCalendarID == "" || strings.TrimSpace(c.GoogleCalendarID) != c.GoogleCalendarID || strings.ContainsAny(c.GoogleCalendarID, "\r\n/?#") {
		return nil, errors.New("google_calendar_id must be your dedicated calendar ID")
	}
	for name, value := range map[string]string{"magister_token_file": c.MagisterTokens, "google_service_account_file": c.GoogleServiceAccount, "google_token_cache_file": c.GoogleTokens, "state_dir": c.StateDir, "log_file": c.LogFile} {
		if strings.TrimSpace(value) == "" {
			return nil, fmt.Errorf("%s must not be empty", name)
		}
	}
	c.location, err = time.LoadLocation(c.Timezone)
	if err != nil {
		return nil, errors.New("timezone is not a recognized IANA timezone")
	}
	if c.LogLevel != "debug" && c.LogLevel != "info" && c.LogLevel != "warn" && c.LogLevel != "error" {
		return nil, errors.New("log_level must be debug, info, warn, or error")
	}
	if c.OTLPLogsEndpoint != "" {
		endpoint, parseErr := url.Parse(c.OTLPLogsEndpoint)
		if parseErr != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
			return nil, errors.New("otlp_logs_endpoint must be a full HTTP(S) logs endpoint without credentials, query, or fragment")
		}
	}
	paths := map[string]bool{absolute: true}
	for _, name := range []string{"last-run.json", "last-success.json"} {
		paths[filepath.Join(c.path(c.StateDir), name)] = true
	}
	for _, path := range []string{c.MagisterTokens, c.GoogleServiceAccount, c.GoogleTokens, c.LogFile} {
		resolved := c.path(path)
		if paths[resolved] {
			return nil, errors.New("credential, token, log, and state file paths must be distinct")
		}
		paths[resolved] = true
	}
	return c, nil
}

func (c *Config) path(name string) string {
	if filepath.IsAbs(name) {
		return filepath.Clean(name)
	}
	return filepath.Join(c.baseDir, name)
}

func dateRange(c *Config, now time.Time) (time.Time, time.Time) {
	local := now.In(c.location)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, c.location)
	from, to := today.AddDate(0, 0, -c.DaysBack), today.AddDate(0, 0, c.DaysAhead)
	return from, to
}
