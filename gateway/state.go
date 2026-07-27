package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const routerStateVersion = 1

type routeControlState struct {
	Groups map[int]groupControlState
}

type groupControlState struct {
	Enabled bool
	Models  map[string]bool
}

type persistedRouteControlState struct {
	Version   int                                   `json:"version"`
	Groups    map[string]persistedGroupControlState `json:"groups"`
	UpdatedAt time.Time                             `json:"updated_at"`
}

type persistedGroupControlState struct {
	Enabled bool            `json:"enabled"`
	Models  map[string]bool `json:"models"`
}

func loadRouteControlState(path string, cfg Config) (routeControlState, bool, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return defaultRouteControlState(cfg), false, nil
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return defaultRouteControlState(cfg), false, nil
	}
	if err != nil {
		return routeControlState{}, false, fmt.Errorf("open gateway state: %w", err)
	}
	defer file.Close()

	var stored persistedRouteControlState
	decoder := json.NewDecoder(io.LimitReader(file, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&stored); err != nil {
		return routeControlState{}, false, fmt.Errorf("decode gateway state: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return routeControlState{}, false, errors.New("decode gateway state: multiple JSON values")
		}
		return routeControlState{}, false, fmt.Errorf("decode gateway state trailing data: %w", err)
	}
	if stored.Version != routerStateVersion {
		return routeControlState{}, false, fmt.Errorf("unsupported gateway state version %d", stored.Version)
	}
	if err := validatePersistedRouteControlState(stored, cfg); err != nil {
		return routeControlState{}, false, err
	}
	return routeControlStateFromPersisted(stored, cfg), true, nil
}

func validatePersistedRouteControlState(stored persistedRouteControlState, cfg Config) error {
	configured := make(map[int]GroupConfig, len(cfg.Groups))
	for _, group := range cfg.Groups {
		configured[group.ID] = group
	}

	groupKeys := make([]string, 0, len(stored.Groups))
	for rawID := range stored.Groups {
		groupKeys = append(groupKeys, rawID)
	}
	sort.Strings(groupKeys)
	for _, rawID := range groupKeys {
		groupID, err := strconv.Atoi(rawID)
		if err != nil || groupID <= 0 || strconv.Itoa(groupID) != rawID {
			return fmt.Errorf("gateway state contains invalid group id %q", rawID)
		}
		group, ok := configured[groupID]
		if !ok {
			return fmt.Errorf("gateway state contains unknown group id %d", groupID)
		}

		_ = group
		models := stored.Groups[rawID].Models
		modelKeys := make([]string, 0, len(models))
		for model := range models {
			modelKeys = append(modelKeys, model)
		}
		sort.Strings(modelKeys)
		for _, model := range modelKeys {
			if strings.TrimSpace(model) == "" {
				return fmt.Errorf("gateway state group %d contains an empty model id", groupID)
			}
			if len(model) > maxModelIDBytes {
				return fmt.Errorf("gateway state group %d model %q must not exceed %d bytes", groupID, model, maxModelIDBytes)
			}
		}
	}
	return nil
}

func defaultRouteControlState(cfg Config) routeControlState {
	state := routeControlState{Groups: make(map[int]groupControlState, len(cfg.Groups))}
	for _, group := range cfg.Groups {
		models := make(map[string]bool, len(group.Models))
		for _, model := range group.Models {
			models[model] = true
		}
		state.Groups[group.ID] = groupControlState{Enabled: true, Models: models}
	}
	return state
}

func routeControlStateFromPersisted(stored persistedRouteControlState, cfg Config) routeControlState {
	state := routeControlState{Groups: make(map[int]groupControlState, len(cfg.Groups))}
	for _, group := range cfg.Groups {
		persisted, ok := stored.Groups[strconv.Itoa(group.ID)]
		models := make(map[string]bool)
		if ok {
			for model, enabled := range persisted.Models {
				models[model] = enabled
			}
			for _, model := range group.Models {
				if _, known := models[model]; !known {
					models[model] = false
				}
			}
			state.Groups[group.ID] = groupControlState{Enabled: persisted.Enabled, Models: models}
			continue
		}
		for _, model := range group.Models {
			models[model] = false
		}
		state.Groups[group.ID] = groupControlState{Enabled: false, Models: models}
	}
	return state
}

func reconcileRouteControlState(current routeControlState, cfg Config, enableNew bool) routeControlState {
	next := routeControlState{Groups: make(map[int]groupControlState, len(cfg.Groups))}
	for _, group := range cfg.Groups {
		previous, exists := current.Groups[group.ID]
		models := make(map[string]bool)
		if exists {
			for model, enabled := range previous.Models {
				models[model] = enabled
			}
		}
		for _, model := range group.Models {
			if _, known := models[model]; !known {
				models[model] = enableNew
			}
		}
		enabled := enableNew
		if exists {
			enabled = previous.Enabled
		}
		next.Groups[group.ID] = groupControlState{Enabled: enabled, Models: models}
	}
	return next
}

func cloneRouteControlState(state routeControlState) routeControlState {
	cloned := routeControlState{Groups: make(map[int]groupControlState, len(state.Groups))}
	for id, group := range state.Groups {
		models := make(map[string]bool, len(group.Models))
		for model, enabled := range group.Models {
			models[model] = enabled
		}
		cloned.Groups[id] = groupControlState{Enabled: group.Enabled, Models: models}
	}
	return cloned
}

func persistRouteControlState(path string, state routeControlState) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create gateway state directory: %w", err)
	}
	payload := persistedRouteControlState{
		Version:   routerStateVersion,
		Groups:    make(map[string]persistedGroupControlState, len(state.Groups)),
		UpdatedAt: time.Now().UTC(),
	}
	for id, group := range state.Groups {
		models := make(map[string]bool, len(group.Models))
		for model, enabled := range group.Models {
			models[model] = enabled
		}
		payload.Groups[strconv.Itoa(id)] = persistedGroupControlState{
			Enabled: group.Enabled,
			Models:  models,
		}
	}

	temporary, err := os.CreateTemp(directory, ".group-state-*.tmp")
	if err != nil {
		return fmt.Errorf("create gateway state temp file: %w", err)
	}
	temporaryPath := temporary.Name()
	cleanup := func() {
		_ = temporary.Close()
		_ = os.Remove(temporaryPath)
	}
	if err := temporary.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("secure gateway state temp file: %w", err)
	}
	encoder := json.NewEncoder(temporary)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(payload); err != nil {
		cleanup()
		return fmt.Errorf("encode gateway state: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync gateway state: %w", err)
	}
	if err := temporary.Close(); err != nil {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("close gateway state: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("replace gateway state: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("secure gateway state: %w", err)
	}
	return nil
}

func enabledModelCount(group GroupConfig, control groupControlState) int {
	count := 0
	seen := make(map[string]struct{}, len(group.Models)+len(control.Models))
	for _, model := range group.Models {
		seen[model] = struct{}{}
		if modelIsPublished(control, model) {
			count++
		}
	}
	for model := range control.Models {
		if _, ok := seen[model]; ok {
			continue
		}
		if modelIsPublished(control, model) {
			count++
		}
	}
	return count
}

func disabledModelCount(group GroupConfig, control groupControlState) int {
	count := 0
	seen := make(map[string]struct{}, len(group.Models)+len(control.Models))
	for _, model := range group.Models {
		seen[model] = struct{}{}
		if !modelIsPublished(control, model) {
			count++
		}
	}
	for model, enabled := range control.Models {
		if _, ok := seen[model]; ok {
			continue
		}
		if !enabled {
			count++
		}
	}
	return count
}

// groupIsActive means the group itself is open for refresh and inference.
// Per-model publish switches only affect the public catalog.
func groupIsActive(group GroupConfig, control groupControlState) bool {
	_ = group
	return control.Enabled
}

func (g *Gateway) snapshotRouteControlState() routeControlState {
	g.controlMu.RLock()
	defer g.controlMu.RUnlock()
	return cloneRouteControlState(g.control)
}

func (g *Gateway) routeControlForGroup(groupID int) (groupControlState, bool) {
	g.controlMu.RLock()
	defer g.controlMu.RUnlock()
	group, ok := g.control.Groups[groupID]
	if !ok {
		return groupControlState{}, false
	}
	models := make(map[string]bool, len(group.Models))
	for model, enabled := range group.Models {
		models[model] = enabled
	}
	group.Models = models
	return group, true
}

func (g *Gateway) setGroupEnabled(cfg Config, groupID int, enabled bool) error {
	if _, ok := configuredGroupByID(cfg, groupID); !ok {
		return fmt.Errorf("group %d is not configured", groupID)
	}
	return g.updateRouteControlState(func(next *routeControlState) error {
		group := next.Groups[groupID]
		group.Enabled = enabled
		next.Groups[groupID] = group
		return nil
	})
}

func (g *Gateway) setModelEnabled(cfg Config, groupID int, model string, enabled bool) error {
	if _, ok := configuredGroupByID(cfg, groupID); !ok {
		return fmt.Errorf("group %d is not configured", groupID)
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return fmt.Errorf("model id is required")
	}
	if len(model) > maxModelIDBytes {
		return fmt.Errorf("model id must not exceed %d bytes", maxModelIDBytes)
	}
	return g.updateRouteControlState(func(next *routeControlState) error {
		control := next.Groups[groupID]
		if control.Models == nil {
			control.Models = make(map[string]bool)
		}
		control.Models[model] = enabled
		next.Groups[groupID] = control
		return nil
	})
}

func (g *Gateway) updateRouteControlState(update func(*routeControlState) error) error {
	g.controlMu.Lock()
	defer g.controlMu.Unlock()
	next := cloneRouteControlState(g.control)
	if err := update(&next); err != nil {
		return err
	}
	if err := persistRouteControlState(g.controlPath, next); err != nil {
		return err
	}
	g.control = next
	g.controlPersisted = true
	return nil
}

func (g *Gateway) reconcileRouteControlForConfig(cfg Config) error {
	g.controlMu.Lock()
	defer g.controlMu.Unlock()
	next := reconcileRouteControlState(g.control, cfg, !g.controlPersisted)
	if g.controlPersisted {
		if err := persistRouteControlState(g.controlPath, next); err != nil {
			return err
		}
	}
	g.control = next
	return nil
}

func configuredGroupByID(cfg Config, groupID int) (GroupConfig, bool) {
	for _, group := range cfg.Groups {
		if group.ID == groupID {
			return group, true
		}
	}
	return GroupConfig{}, false
}

func controlGroup(state routeControlState, groupID int) groupControlState {
	if group, ok := state.Groups[groupID]; ok {
		return group
	}
	return groupControlState{Models: map[string]bool{}}
}

// modelIsPublished reports whether a model should appear in the public catalog.
// Missing publish flags default to true so newly discovered upstream models are accepted.
func modelIsPublished(control groupControlState, model string) bool {
	if !control.Enabled {
		return false
	}
	enabled, known := control.Models[model]
	if !known {
		return true
	}
	return enabled
}

// modelIsEnabled keeps the historical name for publish checks.
func modelIsEnabled(control groupControlState, model string) bool {
	return modelIsPublished(control, model)
}

func activeGroupCount(cfg Config, state routeControlState) int {
	count := 0
	for _, group := range cfg.Groups {
		if groupIsActive(group, controlGroup(state, group.ID)) {
			count++
		}
	}
	return count
}

func publishedModelCount(group GroupConfig, control groupControlState, cached cachedGroupModels) int {
	_ = group
	if !control.Enabled {
		return 0
	}
	count := 0
	for _, model := range cached.Models {
		if modelIsPublished(control, model.ID) {
			count++
		}
	}
	return count
}

func enabledGroupCount(cfg Config, state routeControlState) int {
	count := 0
	for _, group := range cfg.Groups {
		if controlGroup(state, group.ID).Enabled {
			count++
		}
	}
	return count
}
