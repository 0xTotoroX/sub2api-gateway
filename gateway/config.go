package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	defaultConfigPathEnv        = "GATEWAY_CONFIG"
	defaultConfigFilename       = "router.json"
	defaultListenAddrEnv        = "GATEWAY_LISTEN_ADDR"
	defaultUpstreamURLEnv       = "GATEWAY_UPSTREAM_URL"
	defaultStatePathEnv         = "GATEWAY_STATE_PATH"
	defaultSettingsPathEnv      = "GATEWAY_SETTINGS_PATH"
	defaultRouterTokenEnv       = "GATEWAY_ROUTER_TOKEN"
	legacyRouterTokenEnv        = "ROUTER_TOKEN"
	defaultCacheTTLEnv          = "GATEWAY_MODEL_CACHE_TTL_SECONDS"
	defaultModelFetchTimeoutEnv = "GATEWAY_MODEL_FETCH_TIMEOUT_SECONDS"
	defaultCacheRetentionEnv    = "GATEWAY_MODEL_CACHE_RETENTION_SECONDS"
)

type Config struct {
	ListenAddr                 string        `json:"listen_addr"`
	UpstreamURL                string        `json:"upstream_url"`
	StatePath                  string        `json:"state_path,omitempty"`
	SettingsPath               string        `json:"settings_path,omitempty"`
	RouterToken                string        `json:"router_token,omitempty"`
	RouterTokenEnv             string        `json:"router_token_env"`
	ModelCacheTTLSeconds       int           `json:"model_cache_ttl_seconds"`
	ModelFetchTimeoutSeconds   int           `json:"model_fetch_timeout_seconds"`
	ModelCacheRetentionSeconds int           `json:"model_cache_retention_seconds"`
	MaxBodyBytes               int64         `json:"max_body_bytes"`
	Groups                     []GroupConfig `json:"groups"`
}

type GroupConfig struct {
	ID          int      `json:"id"`
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name,omitempty"`
	Platform    string   `json:"platform"`
	KeyEnv      string   `json:"key_env"`
	Models      []string `json:"models"`
	Key         string   `json:"-"`
	KeySource   string   `json:"-"`
}

func DefaultConfig() Config {
	return Config{
		ListenAddr:                 "127.0.0.1:4000",
		UpstreamURL:                "http://127.0.0.1:8080",
		RouterTokenEnv:             defaultRouterTokenEnv,
		ModelCacheTTLSeconds:       300,
		ModelFetchTimeoutSeconds:   15,
		ModelCacheRetentionSeconds: 24 * 60 * 60,
		MaxBodyBytes:               0,
		Groups: []GroupConfig{
			{
				ID:       12,
				Name:     "gpt",
				Platform: "openai",
				KeyEnv:   "SUB2API_KEY_GPT",
				Models: []string{
					"gpt-5.6",
					"gpt-5.6-sol",
					"gpt-5.6-terra",
					"gpt-5.6-luna",
					"gpt-5.5",
					"gpt-5.4",
					"gpt-5.4-mini",
					"gpt-5.3-codex-spark",
					"codex-auto-review",
					"gpt-5.2",
					"gpt-image-1",
					"gpt-image-1.5",
					"gpt-image-2",
				},
			},
			{
				ID:       13,
				Name:     "claude",
				Platform: "anthropic",
				KeyEnv:   "SUB2API_KEY_CLAUDE",
				Models: []string{
					"claude-opus-4-5",
					"claude-opus-4-6",
					"claude-opus-4-7",
					"claude-opus-4-8",
					"claude-haiku-4-5",
					"claude-sonnet-4-6",
					"claude-opus-4-5-20251101",
					"claude-haiku-4-5-20251001",
					"claude-sonnet-4-5-20250929",
					"claude-opus-4-5-20251101-thinking",
					"claude-sonnet-4-5-20250929-thinking",
				},
			},
			{
				ID:       14,
				Name:     "grok",
				Platform: "grok",
				KeyEnv:   "SUB2API_KEY_GROK",
				Models:   []string{"grok-4.5"},
			},
			{
				ID:       15,
				Name:     "deepseek",
				Platform: "openai",
				KeyEnv:   "SUB2API_KEY_DEEPSEEK",
				Models: []string{
					"deepseek-v4-flash",
					"deepseek-v4-pro",
				},
			},
			{
				ID:       16,
				Name:     "gemini",
				Platform: "gemini",
				KeyEnv:   "SUB2API_KEY_GEMINI",
				Models: []string{
					"gemini-2.0-flash",
					"gemini-2.5-flash",
					"gemini-2.5-flash-image",
					"gemini-2.5-pro",
					"gemini-3.5-flash",
					"gemini-3-flash-preview",
					"gemini-3-pro-preview",
					"gemini-3.1-pro-preview",
					"gemini-3.1-flash-image",
				},
			},
		},
	}
}

func LoadRuntimeConfig() (Config, string, error) {
	path := strings.TrimSpace(os.Getenv(defaultConfigPathEnv))
	if path == "" {
		if _, err := os.Stat(defaultConfigFilename); err == nil {
			path = defaultConfigFilename
		} else if !errors.Is(err, os.ErrNotExist) {
			return Config{}, "", fmt.Errorf("stat default config: %w", err)
		}
	}
	if path == "" {
		cfg := DefaultConfig()
		if err := finalizeRuntimeConfig(&cfg); err != nil {
			return Config{}, "", err
		}
		return cfg, "", nil
	}

	cfg, err := LoadConfigFile(path)
	if err != nil {
		return Config{}, path, err
	}
	if err := finalizeRuntimeConfig(&cfg); err != nil {
		return Config{}, path, err
	}
	return cfg, path, nil
}

func finalizeRuntimeConfig(cfg *Config) error {
	if err := applyEnvironment(cfg); err != nil {
		return err
	}
	if _, err := applyRuntimeSettings(cfg); err != nil {
		return err
	}
	return validateConfig(*cfg)
}

func LoadConfigFile(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("open config: %w", err)
	}
	defer f.Close()

	cfg := DefaultConfig()
	decoder := json.NewDecoder(io.LimitReader(f, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode config: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return Config{}, errors.New("decode config: multiple JSON values")
		}
		return Config{}, fmt.Errorf("decode config trailing data: %w", err)
	}
	return cfg, nil
}

func applyEnvironment(cfg *Config) error {
	if value := strings.TrimSpace(os.Getenv(defaultListenAddrEnv)); value != "" {
		cfg.ListenAddr = value
	}
	if value := strings.TrimSpace(os.Getenv(defaultUpstreamURLEnv)); value != "" {
		cfg.UpstreamURL = value
	}
	if value, ok := os.LookupEnv(defaultStatePathEnv); ok {
		cfg.StatePath = strings.TrimSpace(value)
	}
	if value, ok := os.LookupEnv(defaultSettingsPathEnv); ok {
		cfg.SettingsPath = strings.TrimSpace(value)
	}
	if cfg.SettingsPath == "" && cfg.StatePath != "" {
		cfg.SettingsPath = filepath.Join(filepath.Dir(cfg.StatePath), "settings.json")
	}
	if cfg.RouterTokenEnv == "" {
		cfg.RouterTokenEnv = defaultRouterTokenEnv
	}
	if value, ok := os.LookupEnv(cfg.RouterTokenEnv); ok {
		cfg.RouterToken = strings.TrimSpace(value)
	} else if value, ok := os.LookupEnv(legacyRouterTokenEnv); ok {
		cfg.RouterToken = strings.TrimSpace(value)
	}
	if value := strings.TrimSpace(os.Getenv(defaultCacheTTLEnv)); value != "" {
		seconds, err := parsePositiveInt(defaultCacheTTLEnv, value)
		if err != nil {
			return err
		}
		cfg.ModelCacheTTLSeconds = seconds
	}
	if value := strings.TrimSpace(os.Getenv(defaultModelFetchTimeoutEnv)); value != "" {
		seconds, err := parsePositiveInt(defaultModelFetchTimeoutEnv, value)
		if err != nil {
			return err
		}
		cfg.ModelFetchTimeoutSeconds = seconds
	}
	if value := strings.TrimSpace(os.Getenv(defaultCacheRetentionEnv)); value != "" {
		seconds, err := parsePositiveInt(defaultCacheRetentionEnv, value)
		if err != nil {
			return err
		}
		cfg.ModelCacheRetentionSeconds = seconds
	}

	for i := range cfg.Groups {
		cfg.Groups[i].Key = ""
		cfg.Groups[i].KeySource = ""
		if cfg.Groups[i].KeyEnv == "" {
			continue
		}
		cfg.Groups[i].Key = strings.TrimSpace(os.Getenv(cfg.Groups[i].KeyEnv))
		if cfg.Groups[i].Key != "" {
			cfg.Groups[i].KeySource = "environment"
		}
	}
	return nil
}

func parsePositiveInt(name, value string) (int, error) {
	number, err := strconv.Atoi(value)
	if err != nil || number <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", name)
	}
	return number, nil
}

func validateConfig(cfg Config) error {
	if strings.TrimSpace(cfg.ListenAddr) == "" {
		return errors.New("listen_addr is required")
	}
	upstream, err := url.Parse(strings.TrimSpace(cfg.UpstreamURL))
	if err != nil || upstream.Host == "" || (upstream.Scheme != "http" && upstream.Scheme != "https") {
		return errors.New("upstream_url must be an absolute http(s) URL")
	}
	if cfg.ModelCacheTTLSeconds <= 0 {
		return errors.New("model_cache_ttl_seconds must be positive")
	}
	if cfg.ModelFetchTimeoutSeconds <= 0 {
		return errors.New("model_fetch_timeout_seconds must be positive")
	}
	if cfg.ModelCacheRetentionSeconds <= 0 {
		return errors.New("model_cache_retention_seconds must be positive")
	}
	if cfg.MaxBodyBytes < 0 {
		return errors.New("max_body_bytes must be non-negative")
	}
	if strings.TrimSpace(cfg.RouterToken) == "" {
		return errors.New("router token is required")
	}
	if len(cfg.Groups) == 0 {
		return errors.New("at least one group is required")
	}

	ids := make(map[int]struct{}, len(cfg.Groups))
	modelOwners := make(map[string]int)
	for i := range cfg.Groups {
		group := &cfg.Groups[i]
		group.Name = strings.TrimSpace(group.Name)
		group.DisplayName = strings.TrimSpace(group.DisplayName)
		if group.DisplayName == "" {
			group.DisplayName = group.Name
		}
		group.Platform = strings.TrimSpace(group.Platform)
		group.KeyEnv = strings.TrimSpace(group.KeyEnv)
		if group.ID <= 0 {
			return fmt.Errorf("groups[%d].id must be positive", i)
		}
		if _, exists := ids[group.ID]; exists {
			return fmt.Errorf("duplicate group id %d", group.ID)
		}
		ids[group.ID] = struct{}{}
		if group.Name == "" || group.Platform == "" || group.KeyEnv == "" {
			return fmt.Errorf("group %d requires name, platform, and key_env", group.ID)
		}
		// group.Models is an optional seed/preference list, not an inference allowlist.
		seen := make(map[string]struct{}, len(group.Models))
		for modelIndex, model := range group.Models {
			model = strings.TrimSpace(model)
			if model == "" {
				return fmt.Errorf("group %d has an empty model at index %d", group.ID, modelIndex)
			}
			if len(model) > maxModelIDBytes {
				return fmt.Errorf("group %d model at index %d must not exceed %d bytes", group.ID, modelIndex, maxModelIDBytes)
			}
			group.Models[modelIndex] = model
			if _, exists := seen[model]; exists {
				return fmt.Errorf("group %d has duplicate model %q", group.ID, model)
			}
			seen[model] = struct{}{}
			if owner, exists := modelOwners[model]; exists {
				return fmt.Errorf("model %q is assigned to groups %d and %d", model, owner, group.ID)
			}
			modelOwners[model] = group.ID
		}
	}
	return nil
}

func cloneConfig(cfg Config) Config {
	cloned := cfg
	cloned.Groups = make([]GroupConfig, len(cfg.Groups))
	for i := range cfg.Groups {
		cloned.Groups[i] = cfg.Groups[i]
		cloned.Groups[i].Models = append([]string(nil), cfg.Groups[i].Models...)
	}
	return cloned
}
