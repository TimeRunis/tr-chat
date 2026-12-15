package main

import (
	_ "embed"
	"errors"
	"os"
	"path/filepath"

	"github.com/TimeRunis/tr-chat/server/internal/config"
)

//go:embed config.example.json
var configTemplate []byte

// Only bootstrap the file beside the executable. An explicit path must exist.
func configPath(path string) (string, error) {
	if path != "" {
		return filepath.Abs(path)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	path = filepath.Join(filepath.Dir(exe), "config.json")
	return path, ensureConfig(path)
}

func ensureConfig(path string) error {
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = file.Write(configTemplate)
	return errors.Join(err, file.Close())
}

func readConfig(path string) (config.Config, error) { return config.Read(path, configTemplate) }
