package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

func saveJSON(path string, value any) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".magister-write-*")
	if err != nil {
		return err
	}
	name := f.Name()
	keepRecovery := false
	defer func() {
		if !keepRecovery {
			os.Remove(name)
		}
	}()
	if err = f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	if _, err = f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(name, path); err != nil {
		keepRecovery = true
		return fmt.Errorf("atomic file replacement failed; completed recovery file retained at %s: %w", name, err)
	}
	return nil
}
