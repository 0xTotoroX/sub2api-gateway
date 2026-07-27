package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const runtimeSettingsVersion = 1

type runtimeSettings struct {
	Version     int               `json:"version"`
	UpstreamURL string            `json:"upstream_url"`
	GroupKeys   map[string]string `json:"group_keys,omitempty"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

func applyRuntimeSettings(cfg *Config) (bool, error) {
	settings, found, err := loadRuntimeSettings(cfg.SettingsPath)
	if err != nil || !found {
		return found, err
	}
	if settings.UpstreamURL != "" {
		cfg.UpstreamURL = strings.TrimSpace(settings.UpstreamURL)
	}
	groups := make(map[int]*GroupConfig, len(cfg.Groups))
	for i := range cfg.Groups {
		groups[cfg.Groups[i].ID] = &cfg.Groups[i]
	}
	for rawID, key := range settings.GroupKeys {
		groupID, err := parseRuntimeGroupID(rawID)
		if err != nil {
			return true, err
		}
		group, ok := groups[groupID]
		if !ok {
			return true, fmt.Errorf("runtime settings contain unknown group id %d", groupID)
		}
		group.Key = strings.TrimSpace(key)
		group.KeySource = "settings"
	}
	return true, nil
}

func loadRuntimeSettings(path string) (runtimeSettings, bool, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return runtimeSettings{}, false, nil
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return runtimeSettings{}, false, nil
	}
	if err != nil {
		return runtimeSettings{}, false, fmt.Errorf("open runtime settings: %w", err)
	}
	defer file.Close()

	var settings runtimeSettings
	decoder := json.NewDecoder(io.LimitReader(file, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&settings); err != nil {
		return runtimeSettings{}, true, fmt.Errorf("decode runtime settings: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return runtimeSettings{}, true, errors.New("decode runtime settings: multiple JSON values")
		}
		return runtimeSettings{}, true, fmt.Errorf("decode runtime settings trailing data: %w", err)
	}
	if settings.Version != runtimeSettingsVersion {
		return runtimeSettings{}, true, fmt.Errorf("unsupported runtime settings version %d", settings.Version)
	}
	if settings.GroupKeys == nil {
		settings.GroupKeys = make(map[string]string)
	}
	return settings, true, nil
}

func persistRuntimeSettings(path string, settings runtimeSettings) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("runtime settings path is not configured")
	}
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create runtime settings directory: %w", err)
	}
	settings.Version = runtimeSettingsVersion
	settings.UpdatedAt = time.Now().UTC()
	if settings.GroupKeys == nil {
		settings.GroupKeys = make(map[string]string)
	}

	temporary, err := os.CreateTemp(directory, ".settings-*.tmp")
	if err != nil {
		return fmt.Errorf("create runtime settings temp file: %w", err)
	}
	temporaryPath := temporary.Name()
	cleanup := func() {
		_ = temporary.Close()
		_ = os.Remove(temporaryPath)
	}
	if err := temporary.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("secure runtime settings temp file: %w", err)
	}
	encoder := json.NewEncoder(temporary)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(settings); err != nil {
		cleanup()
		return fmt.Errorf("encode runtime settings: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync runtime settings: %w", err)
	}
	if err := temporary.Close(); err != nil {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("close runtime settings: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("replace runtime settings: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("secure runtime settings: %w", err)
	}
	return nil
}

func parseRuntimeGroupID(raw string) (int, error) {
	groupID, err := strconv.Atoi(raw)
	if err != nil || groupID <= 0 || strconv.Itoa(groupID) != raw {
		return 0, fmt.Errorf("runtime settings contain invalid group id %q", raw)
	}
	return groupID, nil
}
