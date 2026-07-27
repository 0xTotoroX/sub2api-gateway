package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	gatewayName       = "sub2api-model-router"
	maxModelIDBytes   = 512
	maxSSEFrameBytes  = 1 << 20
	errorSourceHeader = "X-Gateway-Error-Source"
	errorPhaseHeader  = "X-Gateway-Error-Phase"
	errorCodeHeader   = "X-Gateway-Error-Code"
)

type Option func(*Gateway)

func WithHTTPClient(client *http.Client) Option {
	return func(g *Gateway) {
		if client != nil {
			g.client = clientWithoutRedirects(client)
		}
	}
}

func WithLogger(logger *slog.Logger) Option {
	return func(g *Gateway) {
		if logger != nil {
			g.logger = logger
		}
	}
}

func WithConfigLoader(loader func() (Config, error)) Option {
	return func(g *Gateway) {
		g.configLoader = loader
	}
}

type Gateway struct {
	configMu sync.RWMutex
	config   Config

	controlMu        sync.RWMutex
	control          routeControlState
	controlPath      string
	controlPersisted bool

	cacheMu sync.Mutex
	cache   modelCache

	refreshMu    sync.Mutex
	client       *http.Client
	logger       *slog.Logger
	configLoader func() (Config, error)
	requests     *requestStore
	handler      http.Handler
	outputLimits *outputLimitCatalog
}

type modelCache struct {
	Models      []Model
	ExpiresAt   time.Time
	RefreshedAt time.Time
	GroupStates map[int]modelGroupState
	GroupModels map[int]cachedGroupModels
}

type modelGroupState struct {
	Count         int
	Error         string
	LastAttemptAt time.Time
	LastSuccessAt time.Time
	Available     bool
}

type cachedGroupModels struct {
	Models        []Model
	LastSuccessAt time.Time
}

type Model struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created,omitempty"`
	OwnedBy string `json:"owned_by,omitempty"`
}

type upstreamModelList struct {
	Data []Model `json:"data"`
}

type modelListResponse struct {
	Object string  `json:"object"`
	Data   []Model `json:"data"`
}

type refreshResponse struct {
	Status         string              `json:"status"`
	ModelCount     int                 `json:"model_count"`
	RefreshedAt    time.Time           `json:"refreshed_at"`
	ConfigReloaded bool                `json:"config_reloaded"`
	Groups         []refreshGroupState `json:"groups"`
}

type refreshGroupState struct {
	ID               int    `json:"id"`
	Name             string `json:"name"`
	Enabled          bool   `json:"enabled"`
	Active           bool   `json:"active"`
	Count            int    `json:"model_count"`
	Healthy          bool   `json:"healthy"`
	DirectoryFetchOK bool   `json:"directory_fetch_ok"`
	Available        bool   `json:"available"`
	Error            string `json:"error,omitempty"`
}

func NewGateway(cfg Config, options ...Option) (*Gateway, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	control, persisted, err := loadRouteControlState(cfg.StatePath, cfg)
	if err != nil {
		return nil, err
	}
	g := &Gateway{
		config:           cloneConfig(cfg),
		control:          control,
		controlPath:      strings.TrimSpace(cfg.StatePath),
		controlPersisted: persisted,
		client:           clientWithoutRedirects(nil),
		logger:           slog.Default(),
		requests:         newRequestStore(defaultRequestHistoryLimit),
		outputLimits:     newOutputLimitCatalog(),
	}
	for _, option := range options {
		option(g)
	}
	g.handler = g.routes()
	return g, nil
}

func (g *Gateway) Handler() http.Handler {
	return g.handler
}

func (g *Gateway) StartBackgroundRefresh(ctx context.Context) {
	go func() {
		for {
			cfg := g.snapshotConfig()
			interval := time.Duration(cfg.ModelCacheTTLSeconds) * time.Second
			timer := time.NewTimer(interval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			if _, _, err := g.models(ctx, true); err != nil {
				g.logger.Warn("background_model_refresh_failed", "error", err)
			}
		}
	}()
}

func (g *Gateway) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/admin", http.StatusFound)
	})
	mux.HandleFunc("GET /health", g.handleHealth)
	mux.HandleFunc("GET /v1/models", g.handleModels)
	mux.HandleFunc("POST /v1/responses", g.handleProxy)
	mux.HandleFunc("POST /v1/chat/completions", g.handleProxy)
	mux.HandleFunc("POST /admin/refresh", g.handleRefresh)
	mux.Handle("GET /admin/api/overview", adminSecurityHeaders(http.HandlerFunc(g.handleAdminOverview)))
	mux.Handle("GET /admin/api/requests", adminSecurityHeaders(http.HandlerFunc(g.handleAdminRequests)))
	mux.Handle("POST /admin/api/resolve", adminSecurityHeaders(http.HandlerFunc(g.handleAdminResolve)))
	mux.Handle("POST /admin/api/refresh", adminSecurityHeaders(http.HandlerFunc(g.handleAdminRefresh)))
	mux.Handle("POST /admin/api/client-config", adminSecurityHeaders(http.HandlerFunc(g.handleAdminClientConfig)))
	mux.Handle("GET /admin/api/settings", adminSecurityHeaders(http.HandlerFunc(g.handleAdminSettings)))
	mux.Handle("POST /admin/api/settings", adminSecurityHeaders(http.HandlerFunc(g.handleAdminSettingsUpdate)))
	mux.Handle("POST /admin/api/groups/{id}/enabled", adminSecurityHeaders(http.HandlerFunc(g.handleAdminGroupEnabled)))
	mux.Handle("POST /admin/api/models/enabled", adminSecurityHeaders(http.HandlerFunc(g.handleAdminModelEnabled)))
	adminWeb := adminSecurityHeaders(adminWebHandler())
	mux.Handle("GET /admin", adminWeb)
	mux.Handle("GET /admin/", adminWeb)
	return requestIDMiddleware(g.httpDiagnosticsMiddleware(mux))
}

func (g *Gateway) handleHealth(w http.ResponseWriter, _ *http.Request) {
	cfg := g.snapshotConfig()
	control := g.snapshotRouteControlState()
	g.cacheMu.Lock()
	cache := cloneModelCache(g.cache)
	g.cacheMu.Unlock()

	type groupHealth struct {
		ID               int       `json:"id"`
		Name             string    `json:"name"`
		Platform         string    `json:"platform"`
		KeyEnv           string    `json:"key_env"`
		KeyConfigured    bool      `json:"key_configured"`
		Enabled          bool      `json:"enabled"`
		Active           bool      `json:"active"`
		WhitelistSize    int       `json:"whitelist_size"`
		EnabledModels    int       `json:"enabled_models"`
		DisabledModels   int       `json:"disabled_models"`
		DiscoveredModels int       `json:"discovered_models"`
		CachedModels     int       `json:"cached_models"`
		Available        bool      `json:"available"`
		LastSuccessAt    time.Time `json:"last_success_at,omitempty"`
		LastError        string    `json:"last_error,omitempty"`
	}
	groups := make([]groupHealth, 0, len(cfg.Groups))
	configuredGroups := 0
	availableGroups := 0
	enabledGroups := 0
	activeGroups := 0
	for _, group := range cfg.Groups {
		groupControl := controlGroup(control, group.ID)
		enabled := groupControl.Enabled
		active := groupIsActive(group, groupControl)
		state := cache.GroupStates[group.ID]
		cached := cache.GroupModels[group.ID]
		if enabled {
			enabledGroups++
		}
		if active {
			activeGroups++
		}
		if active && group.Key != "" {
			configuredGroups++
		}
		if active && state.Available && publishedModelCount(group, groupControl, cached) > 0 {
			availableGroups++
		}
		enabledModels := enabledModelCount(group, groupControl)
		groups = append(groups, groupHealth{
			ID:               group.ID,
			Name:             group.Name,
			Platform:         group.Platform,
			KeyEnv:           group.KeyEnv,
			KeyConfigured:    group.Key != "",
			Enabled:          enabled,
			Active:           active,
			WhitelistSize:    len(group.Models),
			EnabledModels:    enabledModels,
			DisabledModels:   disabledModelCount(group, groupControl),
			DiscoveredModels: len(cached.Models),
			CachedModels:     publishedModelCount(group, groupControl, cached),
			Available:        active && state.Available,
			LastSuccessAt:    state.LastSuccessAt,
			LastError:        state.Error,
		})
	}

	ready := activeGroups > 0 && availableGroups > 0 && len(cache.Models) > 0
	status := "ok"
	switch {
	case activeGroups == 0:
		status = "idle"
	case !ready || configuredGroups != activeGroups || availableGroups != activeGroups || hasPartialModelFailure(cache.GroupStates):
		status = "degraded"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":                status,
		"ready":                 ready,
		"upstream_url":          sanitizedURL(cfg.UpstreamURL),
		"configured_groups":     configuredGroups,
		"total_groups":          len(cfg.Groups),
		"enabled_groups":        enabledGroups,
		"disabled_groups":       len(cfg.Groups) - enabledGroups,
		"active_groups":         activeGroups,
		"available_groups":      availableGroups,
		"admin_refresh_enabled": cfg.RouterToken != "",
		"model_cache": map[string]any{
			"model_count":  len(cache.Models),
			"refreshed_at": cache.RefreshedAt,
			"expires_at":   cache.ExpiresAt,
		},
		"groups": groups,
	})
}

func (g *Gateway) handleModels(w http.ResponseWriter, r *http.Request) {
	if !g.authorizeClient(w, r) {
		return
	}
	models, cache, err := g.models(r.Context(), false)
	if err != nil {
		g.logger.Error("model_list_failed", "error", err)
		writeDiagnosticError(w, http.StatusBadGateway, "upstream_error", "model_catalog_unavailable", "failed to refresh model list", "", "upstream", "catalog")
		return
	}
	if hasPartialModelFailure(cache.GroupStates) {
		w.Header().Set("X-Gateway-Partial", "true")
	}
	cfg := g.snapshotConfig()
	w.Header().Set("Cache-Control", "private, max-age="+strconv.Itoa(cfg.ModelCacheTTLSeconds))
	writeJSON(w, http.StatusOK, modelListResponse{Object: "list", Data: append([]Model{}, models...)})
}

func (g *Gateway) handleProxy(w http.ResponseWriter, r *http.Request) {
	requestStartedAt := time.Now()
	cfg := g.snapshotConfig()
	if !validBearer(r.Header.Get("Authorization"), cfg.RouterToken) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="gateway"`)
		g.rejectProxy(w, r, requestStartedAt, GroupConfig{}, "", requestBodySizeHint(r), http.StatusUnauthorized, "authentication_error", "invalid_gateway_token", "invalid gateway token", "")
		return
	}
	body, err := readBody(r.Body, cfg.MaxBodyBytes)
	requestBytes := int64(len(body))
	if err != nil {
		if errors.Is(err, errBodyTooLarge) {
			g.rejectProxy(w, r, requestStartedAt, GroupConfig{}, "", requestBytes, http.StatusRequestEntityTooLarge, "invalid_request_error", "request_body_too_large", "request body is too large", "")
			return
		}
		g.rejectProxy(w, r, requestStartedAt, GroupConfig{}, "", requestBytes, http.StatusBadRequest, "invalid_request_error", "request_body_read_failed", "failed to read request body", "")
		return
	}
	model, err := parseModel(body)
	if err != nil {
		code, param := requestValidationDetails(err)
		g.rejectProxy(w, r, requestStartedAt, GroupConfig{}, "", requestBytes, http.StatusBadRequest, "invalid_request_error", code, err.Error(), param)
		return
	}
	_, cache, err := g.models(r.Context(), false)
	if err != nil {
		g.logger.Error("model_cache_unavailable", "model", model, "error", err)
		g.rejectProxy(w, r, requestStartedAt, GroupConfig{}, model, requestBytes, http.StatusServiceUnavailable, "upstream_error", "catalog_unavailable", "model group is temporarily unavailable", "model")
		return
	}
	controlState := g.snapshotRouteControlState()
	group, known, disabledOwner := groupForModel(cfg, controlState, cache, model)
	if !known {
		if disabledOwner.ID != 0 {
			g.rejectProxy(w, r, requestStartedAt, disabledOwner, model, requestBytes, http.StatusServiceUnavailable, "group_disabled", "group_disabled", "model group is disabled by the gateway", "model")
			return
		}
		g.rejectProxy(w, r, requestStartedAt, GroupConfig{}, model, requestBytes, http.StatusNotFound, "invalid_request_error", "model_not_configured", "model is not available from any enabled upstream group", "model")
		return
	}
	control, controlKnown := g.routeControlForGroup(group.ID)
	if !controlKnown || !control.Enabled {
		g.rejectProxy(w, r, requestStartedAt, group, model, requestBytes, http.StatusServiceUnavailable, "group_disabled", "group_disabled", "model group is disabled by the gateway", "model")
		return
	}
	if group.Key == "" {
		g.rejectProxy(w, r, requestStartedAt, group, model, requestBytes, http.StatusServiceUnavailable, "upstream_error", "group_key_missing", "model group is not configured", "model")
		return
	}
	prepared, err := prepareUpstreamBody(body, group.Platform, r.URL.Path, g.outputLimits)
	if err != nil {
		g.logger.Error("prepare_upstream_body_failed", "group_id", group.ID, "model", model, "error", err)
		g.rejectProxy(w, r, requestStartedAt, group, model, requestBytes, http.StatusBadRequest, "invalid_request_error", "request_filter_failed", "failed to prepare request body", "")
		return
	}
	body = prepared.Body
	namespaceNames := prepared.NamespaceNames
	if !g.groupModelAvailable(group.ID, model) {
		g.rejectProxy(w, r, requestStartedAt, group, model, requestBytes, http.StatusServiceUnavailable, "upstream_error", "model_not_in_catalog", "model group is temporarily unavailable", "model")
		return
	}

	target, err := buildUpstreamURL(cfg.UpstreamURL, r.URL)
	if err != nil {
		g.logger.Error("build_upstream_url_failed", "group_id", group.ID, "model", model, "error", err)
		g.rejectProxy(w, r, requestStartedAt, group, model, requestBytes, http.StatusBadGateway, "upstream_error", "invalid_upstream_url", "invalid upstream configuration", "")
		return
	}
	upstreamRequest, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), bytes.NewReader(body))
	if err != nil {
		g.rejectProxy(w, r, requestStartedAt, group, model, requestBytes, http.StatusInternalServerError, "server_error", "build_upstream_request_failed", "failed to build upstream request", "")
		return
	}
	upstreamRequest.Host = target.Host
	copyRequestHeaders(upstreamRequest.Header, r.Header)
	upstreamRequest.Header.Set("Authorization", "Bearer "+group.Key)
	upstreamRequest.Header.Set("X-Gateway-Group-ID", strconv.Itoa(group.ID))
	appendVia(upstreamRequest.Header)

	upstreamStartedAt := time.Now()
	response, err := g.client.Do(upstreamRequest)
	if err != nil {
		status := http.StatusBadGateway
		code := "upstream_connect_failed"
		if errors.Is(err, context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
			code = "upstream_timeout"
		}
		g.logger.Error("upstream_request_failed",
			"request_id", r.Header.Get("X-Request-ID"),
			"path", r.URL.Path,
			"group_id", group.ID,
			"model", model,
			"error_source", "transport",
			"error_phase", "upstream_connect",
			"error_code", code,
			"duration_ms", time.Since(upstreamStartedAt).Milliseconds(),
			"error", err,
		)
		g.rejectProxy(w, r, requestStartedAt, group, model, requestBytes, status, "upstream_error", code, "upstream request failed", "")
		return
	}
	defer response.Body.Close()

	copyHeaders(w.Header(), response.Header)
	w.Header().Set("X-Request-ID", r.Header.Get("X-Request-ID"))
	errorCode := ""
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		errorCode = "upstream_http_" + strconv.Itoa(response.StatusCode)
		setErrorDiagnostics(w, "upstream", "upstream_response", errorCode)
	}
	w.WriteHeader(response.StatusCode)
	var metrics responseMetrics
	var copied int64
	var copyErr error
	if len(namespaceNames) > 0 {
		metrics, copied, copyErr = copyResponseWithNamespaceRestore(w, response.Body, isSSE(response.Header), requestStartedAt, namespaceNames)
	} else {
		metrics, copied, copyErr = copyResponse(w, response.Body, isSSE(response.Header), requestStartedAt)
	}
	total := time.Since(requestStartedAt)
	terminalCancel := metrics.StreamCompleted && errors.Is(copyErr, context.Canceled)
	if copyErr != nil && !terminalCancel {
		errorCode = "response_copy_failed"
	}
	g.recordRequest(r, group, model, requestBytes, response.StatusCode, isSSE(response.Header), metrics, total, errorCode)
	logValues := []any{
		"request_id", r.Header.Get("X-Request-ID"),
		"path", r.URL.Path,
		"group", group.DisplayName,
		"group_id", group.ID,
		"model", model,
		"status", response.StatusCode,
		"stream", isSSE(response.Header),
		"bytes", copied,
		"ttfb_ms", durationMillis(metrics.TTFB),
		"ttft_ms", durationMillis(metrics.TTFT),
		"total_ms", total.Milliseconds(),
	}
	if copyErr != nil && !terminalCancel {
		logValues = append(logValues,
			"error_source", "transport",
			"error_phase", "response_stream",
			"error_code", "response_copy_failed",
			"error", copyErr,
		)
		g.logger.Warn("upstream_response_copy_failed", logValues...)
		return
	}
	if terminalCancel {
		logValues = append(logValues, "stream_end", "client_canceled_after_terminal")
	}
	g.logger.Info("upstream_request_complete", logValues...)
}

func (g *Gateway) rejectProxy(
	w http.ResponseWriter,
	r *http.Request,
	startedAt time.Time,
	group GroupConfig,
	model string,
	requestBytes int64,
	status int,
	kind string,
	code string,
	message string,
	param string,
) {
	source, phase := requestErrorLocation(code)
	g.recordRequest(r, group, model, requestBytes, status, false, responseMetrics{TTFB: -1, TTFT: -1}, time.Since(startedAt), code)
	writeDiagnosticError(w, status, kind, code, message, param, source, phase)
}

func requestBodySizeHint(r *http.Request) int64 {
	if r != nil && r.ContentLength > 0 {
		return r.ContentLength
	}
	return 0
}

func (g *Gateway) handleRefresh(w http.ResponseWriter, r *http.Request) {
	cfg := g.snapshotConfig()
	if !validBearer(r.Header.Get("Authorization"), cfg.RouterToken) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="gateway-admin"`)
		writeDiagnosticError(w, http.StatusUnauthorized, "authentication_error", "invalid_admin_token", "invalid admin token", "", "gateway", "authentication")
		return
	}
	g.refreshAndWrite(w, r)
}

func (g *Gateway) refreshAndWrite(w http.ResponseWriter, r *http.Request) {
	configReloaded := false
	if g.configLoader != nil {
		next, err := g.configLoader()
		if err != nil {
			g.logger.Error("config_reload_failed", "error", err)
			writeError(w, http.StatusInternalServerError, "server_error", "failed to reload configuration", "")
			return
		}
		if err := validateConfig(next); err != nil {
			g.logger.Error("config_reload_invalid", "error", err)
			writeError(w, http.StatusInternalServerError, "server_error", "reloaded configuration is invalid", "")
			return
		}
		if err := g.reconcileRouteControlForConfig(next); err != nil {
			g.logger.Error("route_control_reconcile_failed", "error", err)
			writeError(w, http.StatusInternalServerError, "server_error", "failed to reconcile route controls", "")
			return
		}
		g.configMu.Lock()
		g.config = cloneConfig(next)
		g.configMu.Unlock()
		configReloaded = true
	}

	models, cache, err := g.models(r.Context(), true)
	if err != nil {
		g.logger.Error("model_refresh_failed", "error", err)
		writeError(w, http.StatusBadGateway, "upstream_error", "failed to refresh model list", "")
		return
	}
	current := g.snapshotConfig()
	control := g.snapshotRouteControlState()
	groups := make([]refreshGroupState, 0, len(current.Groups))
	for _, group := range current.Groups {
		groupControl := controlGroup(control, group.ID)
		active := groupIsActive(group, groupControl)
		state := cache.GroupStates[group.ID]
		directoryFetchOK := active && !state.LastAttemptAt.IsZero() && state.Error == ""
		groups = append(groups, refreshGroupState{
			ID:               group.ID,
			Name:             group.Name,
			Enabled:          groupControl.Enabled,
			Active:           active,
			Count:            state.Count,
			Healthy:          !active || directoryFetchOK && state.Available,
			DirectoryFetchOK: directoryFetchOK,
			Available:        state.Available,
			Error:            state.Error,
		})
	}
	status := "ok"
	if activeGroupCount(current, control) == 0 {
		status = "idle"
	} else if hasPartialModelFailure(cache.GroupStates) {
		status = "partial"
	}
	writeJSON(w, http.StatusOK, refreshResponse{
		Status:         status,
		ModelCount:     len(models),
		RefreshedAt:    cache.RefreshedAt,
		ConfigReloaded: configReloaded,
		Groups:         groups,
	})
}

func (g *Gateway) authorizeClient(w http.ResponseWriter, r *http.Request) bool {
	cfg := g.snapshotConfig()
	if validBearer(r.Header.Get("Authorization"), cfg.RouterToken) {
		return true
	}
	w.Header().Set("WWW-Authenticate", `Bearer realm="gateway"`)
	writeDiagnosticError(w, http.StatusUnauthorized, "authentication_error", "invalid_gateway_token", "invalid gateway token", "", "gateway", "authentication")
	return false
}

func (g *Gateway) groupModelAvailable(groupID int, model string) bool {
	g.cacheMu.Lock()
	defer g.cacheMu.Unlock()
	if !g.cache.GroupStates[groupID].Available {
		return false
	}
	return groupCacheHasModel(g.cache, groupID, model)
}

func (g *Gateway) models(ctx context.Context, force bool) ([]Model, modelCache, error) {
	now := time.Now()
	if !force {
		if cache, ok := g.freshModelCache(now); ok {
			return append([]Model(nil), cache.Models...), cache, nil
		}
	}

	g.refreshMu.Lock()
	defer g.refreshMu.Unlock()
	now = time.Now()
	if !force {
		if cache, ok := g.freshModelCache(now); ok {
			return append([]Model(nil), cache.Models...), cache, nil
		}
	}

	cfg := g.snapshotConfig()
	control := g.snapshotRouteControlState()
	g.cacheMu.Lock()
	previous := cloneModelCache(g.cache)
	g.cacheMu.Unlock()
	models, states, groups := g.fetchModels(ctx, cfg, control, previous, now)
	next := modelCache{
		Models:      append([]Model(nil), models...),
		ExpiresAt:   now.Add(time.Duration(cfg.ModelCacheTTLSeconds) * time.Second),
		RefreshedAt: now,
		GroupStates: states,
		GroupModels: groups,
	}
	g.cacheMu.Lock()
	g.cache = next
	cache := cloneModelCache(g.cache)
	g.cacheMu.Unlock()
	if activeGroupCount(cfg, control) > 0 && len(models) == 0 && allGroupsUnavailable(states) {
		return nil, cache, errors.New("no usable model groups")
	}
	return append([]Model(nil), models...), cache, nil
}

func (g *Gateway) fetchModels(
	ctx context.Context,
	cfg Config,
	control routeControlState,
	previous modelCache,
	now time.Time,
) ([]Model, map[int]modelGroupState, map[int]cachedGroupModels) {
	type result struct {
		group  GroupConfig
		models []Model
		err    error
	}

	states := make(map[int]modelGroupState, len(cfg.Groups))
	groups := cloneGroupModels(previous.GroupModels)
	groups = filterCachedGroupModels(groups, cfg)
	results := make(chan result, len(cfg.Groups))
	var requests sync.WaitGroup
	for _, group := range cfg.Groups {
		groupControl := controlGroup(control, group.ID)
		if !groupIsActive(group, groupControl) {
			continue
		}
		states[group.ID] = modelGroupState{LastAttemptAt: now}
		if group.Key == "" {
			states[group.ID] = modelGroupState{
				Error:         "group_key_missing",
				LastAttemptAt: now,
			}
			delete(groups, group.ID)
			continue
		}
		requests.Add(1)
		go func(group GroupConfig) {
			defer requests.Done()
			models, err := g.fetchGroupModels(ctx, cfg, group)
			results <- result{group: group, models: models, err: err}
		}(group)
	}
	requests.Wait()
	close(results)

	for result := range results {
		state := states[result.group.ID]
		if result.err != nil {
			g.logger.Warn("group_model_fetch_failed", "group_id", result.group.ID, "error", result.err)
			state.Error = classifyModelFetchError(result.err)
			cached, ok := groups[result.group.ID]
			if ok && !cached.LastSuccessAt.IsZero() &&
				now.Sub(cached.LastSuccessAt) <= time.Duration(cfg.ModelCacheRetentionSeconds)*time.Second {
				state.Count = len(cached.Models)
				state.LastSuccessAt = cached.LastSuccessAt
				state.Available = len(cached.Models) > 0
			} else {
				delete(groups, result.group.ID)
			}
			states[result.group.ID] = state
			continue
		}
		state.Count = len(result.models)
		state.LastSuccessAt = now
		state.Available = len(result.models) > 0
		if state.Available {
			groups[result.group.ID] = cachedGroupModels{
				Models:        append([]Model(nil), result.models...),
				LastSuccessAt: now,
			}
		} else {
			delete(groups, result.group.ID)
		}
		states[result.group.ID] = state
	}

	modelByID := make(map[string]Model)
	for _, group := range cfg.Groups {
		groupControl := controlGroup(control, group.ID)
		if !groupIsActive(group, groupControl) {
			continue
		}
		for _, model := range groups[group.ID].Models {
			if !modelIsPublished(groupControl, model.ID) {
				continue
			}
			modelByID[model.ID] = model
		}
	}
	models := make([]Model, 0, len(modelByID))
	for _, model := range modelByID {
		models = append(models, model)
	}
	sort.Slice(models, func(i, j int) bool {
		return models[i].ID < models[j].ID
	})
	return models, states, groups
}

func (g *Gateway) fetchGroupModels(ctx context.Context, cfg Config, group GroupConfig) ([]Model, error) {
	requestURL, err := buildUpstreamURL(cfg.UpstreamURL, &url.URL{Path: "/v1/models"})
	if err != nil {
		return nil, err
	}
	timeout := time.Duration(cfg.ModelFetchTimeoutSeconds) * time.Second
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, requestURL.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+group.Key)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-Gateway-Group-ID", strconv.Itoa(group.ID))
	appendVia(request.Header)

	response, err := g.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
		return nil, upstreamStatusError(response.StatusCode)
	}
	var payload upstreamModelList
	decoder := json.NewDecoder(io.LimitReader(response.Body, 2<<20))
	if err := decoder.Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode model list: %w", err)
	}

	filtered := make([]Model, 0, len(payload.Data))
	seen := make(map[string]struct{}, len(payload.Data))
	for _, model := range payload.Data {
		model.ID = strings.TrimSpace(model.ID)
		if model.ID == "" {
			continue
		}
		if _, duplicate := seen[model.ID]; duplicate {
			continue
		}
		seen[model.ID] = struct{}{}
		if model.Object == "" {
			model.Object = "model"
		}
		if model.OwnedBy == "" {
			model.OwnedBy = group.DisplayName
		}
		filtered = append(filtered, model)
	}
	return filtered, nil
}

func (g *Gateway) snapshotConfig() Config {
	g.configMu.RLock()
	defer g.configMu.RUnlock()
	return cloneConfig(g.config)
}

func (g *Gateway) freshModelCache(now time.Time) (modelCache, bool) {
	g.cacheMu.Lock()
	defer g.cacheMu.Unlock()
	if g.cache.RefreshedAt.IsZero() || !now.Before(g.cache.ExpiresAt) {
		return modelCache{}, false
	}
	return cloneModelCache(g.cache), true
}

func (g *Gateway) invalidateModelCache() {
	g.cacheMu.Lock()
	g.cache = modelCache{}
	g.cacheMu.Unlock()
}

func filterCachedGroupModels(groups map[int]cachedGroupModels, cfg Config) map[int]cachedGroupModels {
	knownGroups := make(map[int]struct{}, len(cfg.Groups))
	for _, group := range cfg.Groups {
		knownGroups[group.ID] = struct{}{}
	}
	filtered := make(map[int]cachedGroupModels, len(groups))
	for id, cached := range groups {
		if _, ok := knownGroups[id]; !ok {
			continue
		}
		cached.Models = append([]Model(nil), cached.Models...)
		filtered[id] = cached
	}
	return filtered
}

func modelRefreshRetryDelay(cfg Config) time.Duration {
	delay := 30 * time.Second
	ttl := time.Duration(cfg.ModelCacheTTLSeconds) * time.Second
	if ttl < delay {
		return ttl
	}
	return delay
}

func groupCacheHasModel(cache modelCache, groupID int, model string) bool {
	for _, candidate := range cache.GroupModels[groupID].Models {
		if candidate.ID == model {
			return true
		}
	}
	return false
}

// groupForModel resolves inference ownership from the live upstream cache.
// Static group.Models are only a preference when that group also discovered the model.
// The third return value is a disabled group that owns the model when no enabled owner exists.
func groupForModel(cfg Config, control routeControlState, cache modelCache, model string) (GroupConfig, bool, GroupConfig) {
	var disabledOwner GroupConfig
	// Prefer seed ownership among enabled groups that currently expose the model.
	for _, group := range cfg.Groups {
		seedOwned := false
		for _, allowed := range group.Models {
			if model == allowed {
				seedOwned = true
				break
			}
		}
		if !seedOwned || !groupCacheHasModel(cache, group.ID, model) {
			continue
		}
		if controlGroup(control, group.ID).Enabled {
			return group, true, GroupConfig{}
		}
		if disabledOwner.ID == 0 {
			disabledOwner = group
		}
	}
	// Fall back to first discovered group in config order.
	for _, group := range cfg.Groups {
		if !groupCacheHasModel(cache, group.ID, model) {
			continue
		}
		if controlGroup(control, group.ID).Enabled {
			return group, true, GroupConfig{}
		}
		if disabledOwner.ID == 0 {
			disabledOwner = group
		}
	}
	return GroupConfig{}, false, disabledOwner
}

var errBodyTooLarge = errors.New("request body too large")

type requestValidationError struct {
	Code    string
	Message string
}

func (e requestValidationError) Error() string {
	return e.Message
}

func requestValidationDetails(err error) (code, param string) {
	var validation requestValidationError
	if errors.As(err, &validation) {
		if strings.HasPrefix(validation.Code, "model_") {
			return validation.Code, "model"
		}
		return validation.Code, ""
	}
	return "invalid_request_body", ""
}

func readBody(body io.Reader, limit int64) ([]byte, error) {
	if limit == 0 {
		return io.ReadAll(body)
	}
	limited := io.LimitReader(body, limit+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return data, err
	}
	if int64(len(data)) > limit {
		return data, errBodyTooLarge
	}
	return data, nil
}

func parseModel(body []byte) (string, error) {
	var request struct {
		Model json.RawMessage `json:"model"`
	}
	if len(body) == 0 {
		return "", requestValidationError{Code: "request_body_empty", Message: "request body is empty"}
	}
	if err := json.Unmarshal(body, &request); err != nil {
		return "", requestValidationError{Code: "request_body_invalid_json", Message: "request body must be valid JSON"}
	}
	if len(request.Model) == 0 {
		return "", requestValidationError{Code: "model_missing", Message: "model is required"}
	}
	var model string
	if err := json.Unmarshal(request.Model, &model); err != nil || strings.TrimSpace(model) == "" {
		return "", requestValidationError{Code: "model_invalid", Message: "model must be a non-empty string"}
	}
	if len(model) > maxModelIDBytes {
		return "", requestValidationError{Code: "model_too_long", Message: fmt.Sprintf("model must not exceed %d bytes", maxModelIDBytes)}
	}
	return model, nil
}

func buildUpstreamURL(base string, incoming *url.URL) (*url.URL, error) {
	target, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return nil, err
	}
	target.Path = joinUpstreamPath(target.Path, incoming.Path)
	target.RawPath = ""
	target.RawQuery = incoming.RawQuery
	target.Fragment = ""
	return target, nil
}

func joinUpstreamPath(basePath, requestPath string) string {
	basePath = strings.TrimRight(basePath, "/")
	if basePath == "" {
		if strings.HasPrefix(requestPath, "/") {
			return requestPath
		}
		return "/" + requestPath
	}
	if basePath == "/v1" && (requestPath == "/v1" || strings.HasPrefix(requestPath, "/v1/")) {
		requestPath = strings.TrimPrefix(requestPath, "/v1")
	}
	return basePath + "/" + strings.TrimLeft(requestPath, "/")
}

var hopByHopHeaders = map[string]struct{}{
	"Connection":          {},
	"Proxy-Connection":    {},
	"Keep-Alive":          {},
	"Proxy-Authenticate":  {},
	"Proxy-Authorization": {},
	"Te":                  {},
	"Trailer":             {},
	"Transfer-Encoding":   {},
	"Upgrade":             {},
}

func copyHeaders(destination, source http.Header) {
	connectionHeaders := make(map[string]struct{})
	for _, value := range source.Values("Connection") {
		for _, name := range strings.Split(value, ",") {
			if name = http.CanonicalHeaderKey(strings.TrimSpace(name)); name != "" {
				connectionHeaders[name] = struct{}{}
			}
		}
	}
	for name, values := range source {
		canonical := http.CanonicalHeaderKey(name)
		if canonical == "Authorization" || canonical == "Content-Length" || canonical == "X-Request-Id" || canonical == errorSourceHeader || canonical == errorPhaseHeader || canonical == errorCodeHeader {
			continue
		}
		if _, blocked := hopByHopHeaders[canonical]; blocked {
			continue
		}
		if _, blocked := connectionHeaders[canonical]; blocked {
			continue
		}
		destination.Del(canonical)
		for _, value := range values {
			destination.Add(canonical, value)
		}
	}
}

func copyRequestHeaders(destination, source http.Header) {
	connectionHeaders := make(map[string]struct{})
	for _, value := range source.Values("Connection") {
		for _, name := range strings.Split(value, ",") {
			if name = http.CanonicalHeaderKey(strings.TrimSpace(name)); name != "" {
				connectionHeaders[name] = struct{}{}
			}
		}
	}
	for name, values := range source {
		canonical := http.CanonicalHeaderKey(name)
		if _, allowed := forwardedRequestHeaders[canonical]; !allowed {
			continue
		}
		if _, blocked := hopByHopHeaders[canonical]; blocked {
			continue
		}
		if _, blocked := connectionHeaders[canonical]; blocked {
			continue
		}
		destination.Del(canonical)
		for _, value := range values {
			destination.Add(canonical, value)
		}
	}
}

var forwardedRequestHeaders = map[string]struct{}{
	"Accept":          {},
	"Content-Type":    {},
	"Idempotency-Key": {},
	"Openai-Beta":     {},
	"User-Agent":      {},
	"X-Request-Id":    {},
}

func appendVia(header http.Header) {
	const value = "1.1 " + gatewayName
	if current := strings.TrimSpace(header.Get("Via")); current != "" {
		header.Set("Via", current+", "+value)
		return
	}
	header.Set("Via", value)
}

func isSSE(header http.Header) bool {
	contentType := strings.ToLower(header.Get("Content-Type"))
	return strings.HasPrefix(contentType, "text/event-stream")
}

type responseMetrics struct {
	TTFB            time.Duration
	TTFT            time.Duration
	StreamCompleted bool
}


func copyResponseWithNamespaceRestore(w http.ResponseWriter, body io.Reader, flush bool, startedAt time.Time, names map[string]namespacedToolName) (responseMetrics, int64, error) {
	metrics := responseMetrics{TTFB: -1, TTFT: -1}
	payload, err := io.ReadAll(body)
	if err != nil {
		return metrics, 0, err
	}
	metrics.TTFB = time.Since(startedAt)
	restored := payload
	if flush {
		if next, changed, restoreErr := restoreNamespaceSSE(payload, names); restoreErr != nil {
			return metrics, 0, restoreErr
		} else if changed {
			restored = next
		}
		parser := sseParser{}
		visibleText := parser.consume(restored)
		visibleText = parser.finish() || visibleText
		if visibleText {
			metrics.TTFT = time.Since(startedAt)
		}
		metrics.StreamCompleted = parser.completed
	} else {
		if next, changed, restoreErr := restoreResponsesNamespacePayload(payload, names); restoreErr != nil {
			return metrics, 0, restoreErr
		} else if changed {
			restored = next
		}
	}
	written, writeErr := w.Write(restored)
	if writeErr != nil {
		return metrics, int64(written), writeErr
	}
	if written != len(restored) {
		return metrics, int64(written), io.ErrShortWrite
	}
	if flush {
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}
	return metrics, int64(written), nil
}

func copyResponse(w http.ResponseWriter, body io.Reader, flush bool, startedAt time.Time) (responseMetrics, int64, error) {
	metrics := responseMetrics{TTFB: -1, TTFT: -1}
	var copied int64
	buffer := make([]byte, 32<<10)
	flusher, _ := w.(http.Flusher)
	parser := sseParser{}
	for {
		count, readErr := body.Read(buffer)
		if count > 0 {
			if metrics.TTFB < 0 {
				metrics.TTFB = time.Since(startedAt)
			}
			written, writeErr := w.Write(buffer[:count])
			copied += int64(written)
			if writeErr != nil {
				return metrics, copied, writeErr
			}
			if written != count {
				return metrics, copied, io.ErrShortWrite
			}
			if flush && flusher != nil {
				flusher.Flush()
			}
			if flush {
				visibleText := parser.consume(buffer[:count])
				if metrics.TTFT < 0 && visibleText {
					metrics.TTFT = time.Since(startedAt)
				}
				metrics.StreamCompleted = parser.completed
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				if flush {
					visibleText := parser.finish()
					if metrics.TTFT < 0 && visibleText {
						metrics.TTFT = time.Since(startedAt)
					}
					metrics.StreamCompleted = parser.completed
				}
				return metrics, copied, nil
			}
			return metrics, copied, readErr
		}
	}
}

type sseParser struct {
	buffer    []byte
	disabled  bool
	completed bool
}

func (p *sseParser) consume(chunk []byte) bool {
	if p.disabled {
		return false
	}
	p.buffer = append(p.buffer, chunk...)
	visibleText := false
	for {
		index, delimiterLength := sseFrameBoundary(p.buffer)
		if index < 0 {
			if len(p.buffer) > maxSSEFrameBytes {
				p.buffer = nil
				p.disabled = true
			}
			return visibleText
		}
		if index > maxSSEFrameBytes {
			p.buffer = nil
			p.disabled = true
			return visibleText
		}
		frame := p.buffer[:index]
		p.buffer = p.buffer[index+delimiterLength:]
		if sseFrameIsTerminal(frame) {
			p.completed = true
		}
		if sseFrameHasVisibleText(frame) {
			visibleText = true
		}
	}
}

func (p *sseParser) finish() bool {
	if p.disabled || len(p.buffer) == 0 || len(p.buffer) > maxSSEFrameBytes {
		p.buffer = nil
		return false
	}
	frame := p.buffer
	p.buffer = nil
	if sseFrameIsTerminal(frame) {
		p.completed = true
	}
	return sseFrameHasVisibleText(frame)
}

func sseFrameIsTerminal(frame []byte) bool {
	normalized := strings.ReplaceAll(string(frame), "\r\n", "\n")
	var dataLines []string
	for _, line := range strings.Split(normalized, "\n") {
		if strings.HasPrefix(line, "event:") && strings.TrimSpace(strings.TrimPrefix(line, "event:")) == "response.completed" {
			return true
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	payload := strings.TrimSpace(strings.Join(dataLines, "\n"))
	if payload == "[DONE]" {
		return true
	}
	var event struct {
		Type string `json:"type"`
	}
	return json.Unmarshal([]byte(payload), &event) == nil && event.Type == "response.completed"
}

func sseFrameBoundary(buffer []byte) (int, int) {
	if index := bytes.Index(buffer, []byte("\n\n")); index >= 0 {
		return index, 2
	}
	if index := bytes.Index(buffer, []byte("\r\n\r\n")); index >= 0 {
		return index, 4
	}
	return -1, 0
}

func sseFrameHasVisibleText(frame []byte) bool {
	normalized := strings.ReplaceAll(string(frame), "\r\n", "\n")
	var dataLines []string
	for _, line := range strings.Split(normalized, "\n") {
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	payload := strings.TrimSpace(strings.Join(dataLines, "\n"))
	if payload == "" || payload == "[DONE]" {
		return false
	}
	var event map[string]any
	if err := json.Unmarshal([]byte(payload), &event); err != nil {
		return false
	}
	return eventHasVisibleText(event)
}

func eventHasVisibleText(event map[string]any) bool {
	if eventType, _ := event["type"].(string); eventType != "" {
		if eventType != "response.output_text.delta" {
			return false
		}
		delta, _ := event["delta"].(string)
		return strings.TrimSpace(delta) != ""
	}
	if delta, ok := event["delta"].(string); ok && strings.TrimSpace(delta) != "" {
		return true
	}
	if delta, ok := event["delta"].(map[string]any); ok {
		for _, key := range []string{"text", "content"} {
			if value, _ := delta[key].(string); strings.TrimSpace(value) != "" {
				return true
			}
		}
	}
	choices, _ := event["choices"].([]any)
	for _, rawChoice := range choices {
		choice, _ := rawChoice.(map[string]any)
		delta, _ := choice["delta"].(map[string]any)
		if content, _ := delta["content"].(string); strings.TrimSpace(content) != "" {
			return true
		}
	}
	return false
}

func clientWithoutRedirects(client *http.Client) *http.Client {
	if client == nil {
		client = &http.Client{Transport: http.DefaultTransport}
	}
	cloned := *client
	cloned.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &cloned
}

func durationMillis(value time.Duration) int64 {
	if value < 0 {
		return -1
	}
	return value.Milliseconds()
}

func validBearer(header, token string) bool {
	if token == "" {
		return false
	}
	fields := strings.Fields(header)
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		return false
	}
	provided := fields[1]
	return len(provided) == len(token) &&
		subtle.ConstantTimeCompare([]byte(provided), []byte(token)) == 1
}

func writeError(w http.ResponseWriter, status int, kind, message, param string) {
	writeErrorWithCode(w, status, kind, "", message, param)
}

func writeDiagnosticError(w http.ResponseWriter, status int, kind, code, message, param, source, phase string) {
	setErrorDiagnostics(w, source, phase, code)
	writeErrorWithCode(w, status, kind, code, message, param)
}

func writeErrorWithCode(w http.ResponseWriter, status int, kind, code, message, param string) {
	errorBody := map[string]any{
		"type":    kind,
		"message": message,
	}
	if code != "" {
		errorBody["code"] = code
	}
	if param != "" {
		errorBody["param"] = param
	}
	writeJSON(w, status, map[string]any{"error": errorBody})
}

func setErrorDiagnostics(w http.ResponseWriter, source, phase, code string) {
	if source != "" {
		w.Header().Set(errorSourceHeader, source)
	}
	if phase != "" {
		w.Header().Set(errorPhaseHeader, phase)
	}
	if code != "" {
		w.Header().Set(errorCodeHeader, code)
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID := strings.TrimSpace(r.Header.Get("X-Request-ID"))
		if requestID == "" || len(requestID) > 128 {
			requestID = fmt.Sprintf("gw-%d-%d", time.Now().UnixNano(), requestIDCounter.Add(1))
		}
		r.Header.Set("X-Request-ID", requestID)
		w.Header().Set("X-Request-ID", requestID)
		next.ServeHTTP(w, r)
	})
}

type diagnosticResponseWriter struct {
	http.ResponseWriter
	status int
}

func (w *diagnosticResponseWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *diagnosticResponseWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(data)
}

func (w *diagnosticResponseWriter) Flush() {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *diagnosticResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (g *Gateway) httpDiagnosticsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startedAt := time.Now()
		tracked := &diagnosticResponseWriter{ResponseWriter: w}
		next.ServeHTTP(tracked, r)
		status := tracked.status
		if status == 0 {
			status = http.StatusOK
		}
		if status < http.StatusMultipleChoices {
			return
		}
		source := w.Header().Get(errorSourceHeader)
		phase := w.Header().Get(errorPhaseHeader)
		code := w.Header().Get(errorCodeHeader)
		if source == "" {
			source = "gateway"
		}
		if phase == "" {
			phase = gatewayErrorPhase(r.URL.Path)
		}
		if code == "" {
			code = fmt.Sprintf("gateway_http_%d", status)
		}
		message := "gateway_http_error"
		if status < http.StatusBadRequest {
			message = "gateway_http_redirect"
		}
		g.logger.Warn(message,
			"request_id", r.Header.Get("X-Request-ID"),
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"error_source", source,
			"error_phase", phase,
			"error_code", code,
			"total_ms", time.Since(startedAt).Milliseconds(),
		)
	})
}

func gatewayErrorPhase(path string) string {
	switch {
	case path == "/v1/models":
		return "catalog"
	case path == "/v1/responses" || path == "/v1/chat/completions":
		return "proxy"
	case strings.HasPrefix(path, "/admin"):
		return "admin"
	default:
		return "routing"
	}
}

var requestIDCounter atomic.Uint64

func sanitizedURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "invalid"
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

func hasPartialModelFailure(states map[int]modelGroupState) bool {
	for _, state := range states {
		if state.Error != "" || !state.Available {
			return true
		}
	}
	return false
}

func allGroupsUnavailable(states map[int]modelGroupState) bool {
	if len(states) == 0 {
		return true
	}
	for _, state := range states {
		if state.Available {
			return false
		}
	}
	return true
}

func classifyModelFetchError(err error) string {
	var status upstreamStatusError
	if errors.As(err, &status) {
		return fmt.Sprintf("upstream_http_%d", int(status))
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "upstream_timeout"
	}
	return "upstream_unavailable"
}

type upstreamStatusError int

func (e upstreamStatusError) Error() string {
	return fmt.Sprintf("upstream returned HTTP %d", int(e))
}

func cloneModelCache(cache modelCache) modelCache {
	cloned := cache
	cloned.Models = append([]Model(nil), cache.Models...)
	cloned.GroupStates = cloneGroupStates(cache.GroupStates)
	cloned.GroupModels = cloneGroupModels(cache.GroupModels)
	return cloned
}

func cloneGroupStates(states map[int]modelGroupState) map[int]modelGroupState {
	cloned := make(map[int]modelGroupState, len(states))
	for id, state := range states {
		cloned[id] = state
	}
	return cloned
}

func cloneGroupModels(groups map[int]cachedGroupModels) map[int]cachedGroupModels {
	cloned := make(map[int]cachedGroupModels, len(groups))
	for id, group := range groups {
		cloned[id] = cachedGroupModels{
			Models:        append([]Model(nil), group.Models...),
			LastSuccessAt: group.LastSuccessAt,
		}
	}
	return cloned
}
