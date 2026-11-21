package app

import (
	"log/slog"
	"os"
	"path/filepath"
)

const defaultLogFile = "logs/sync.log"

func openLog(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0640)
}

func localLogger(file *os.File, level slog.Level) *slog.Logger {
	options := &slog.HandlerOptions{Level: level, ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			return slog.Time(slog.TimeKey, a.Value.Time().UTC())
		}
		return a
	}}
	return slog.New(slog.NewTextHandler(file, options))
}

func withLogMetadata(logger *slog.Logger) *slog.Logger {
	return logger.With("app", "magister-calendar")
}

// Startup failures use a known path even when configuration cannot be loaded.
// If this path is also unwritable, the nonzero exit status reports the failure.
func logStartupError(message string, err error) {
	file, openErr := openLog(defaultLogFile)
	if openErr != nil {
		return
	}
	defer file.Close()
	withLogMetadata(localLogger(file, slog.LevelInfo)).Error(message, "error", err)
}

func newLocalLogging(c *Config, level slog.Level) (*slog.Logger, func(), error) {
	file, err := openLog(c.path(c.LogFile))
	if err != nil {
		return nil, nil, err
	}
	return localLogger(file, level), func() { file.Close() }, nil
}

func newLogging(c *Config) (*slog.Logger, func(), error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(c.LogLevel)); err != nil {
		return nil, nil, err
	}
	local, closeLocal, err := newLocalLogging(c, level)
	if err != nil {
		return nil, nil, err
	}
	logger, closeOTel := newOTelLogging(c, local, level)
	slog.SetDefault(logger)
	return logger, func() {
		closeOTel()
		closeLocal()
	}, nil
}
