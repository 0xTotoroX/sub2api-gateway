package main

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const adminRequestLimit = 200

type adminOverviewResponse struct {
	GeneratedAt time.Time             `json:"generated_at"`
	Gateway     adminGatewayOverview  `json:"gateway"`
	Catalog     adminCatalogOverview  `json:"catalog"`
	Traffic     requestTrafficSummary `json:"traffic"`
	Groups      []adminGroupOverview  `json:"groups"`
	Routes      []adminRouteOverview  `json:"routes"`
}

type adminGatewayOverview struct {
	Status           string `json:"status"`
	Ready            bool   `json:"ready"`
	UpstreamURL      string `json:"upstream_url"`
	ConfiguredGroups int    `json:"configured_groups"`
	TotalGroups      int    `json:"total_groups"`
	EnabledGroups    int    `json:"enabled_groups"`
	DisabledGroups   int    `json:"disabled_groups"`
	ActiveGroups     int    `json:"active_groups"`
	AvailableGroups  int    `json:"available_groups"`
	MonitorURL       string `json:"monitor_url"`
}

type adminCatalogOverview struct {
	State       string     `json:"state"`
	ModelCount  int        `json:"model_count"`
	RefreshedAt *time.Time `json:"refreshed_at"`
	ExpiresAt   *time.Time `json:"expires_at"`
	Partial     bool       `json:"partial"`
}

type adminGroupOverview struct {
	ID                 int            `json:"id"`
	Name               string         `json:"name"`
	DisplayName        string         `json:"display_name"`
	Platform           string         `json:"platform"`
	KeyConfigured      bool           `json:"key_configured"`
	Enabled            bool           `json:"enabled"`
	Active             bool           `json:"active"`
	WhitelistCount     int            `json:"whitelist_count"`
	EnabledModelCount  int            `json:"enabled_model_count"`
	DisabledModelCount int            `json:"disabled_model_count"`
	PublishedCount     int            `json:"published_count"`
	DiscoveredCount    int            `json:"discovered_count"`
	CatalogState       string         `json:"catalog_state"`
	DirectoryFetchOK   bool           `json:"directory_fetch_ok"`
	CachedAvailable    bool           `json:"cached_available"`
	RetainedAfterError bool           `json:"retained_after_error"`
	LastAttemptAt      *time.Time     `json:"last_attempt_at"`
	LastSuccessAt      *time.Time     `json:"last_success_at"`
	LastError          string         `json:"last_error,omitempty"`
	LastRequest        *requestRecord `json:"last_request,omitempty"`
}

type adminRouteOverview struct {
	Model        string         `json:"model"`
	GroupID      int            `json:"group_id"`
	GroupName    string         `json:"group_name"`
	Platform     string         `json:"platform"`
	Configured   bool           `json:"configured"`
	GroupEnabled bool           `json:"group_enabled"`
	ModelEnabled bool           `json:"model_enabled"`
	Published    bool           `json:"published"`
	Discovered   bool           `json:"discovered"`
	CatalogState string         `json:"catalog_state"`
	LastRequest  *requestRecord `json:"last_request,omitempty"`
}

type adminResolveRequest struct {
	Model    string `json:"model"`
	Endpoint string `json:"endpoint"`
}

type adminResolveResponse struct {
	Matched             bool              `json:"matched"`
	Model               string            `json:"model"`
	Endpoint            string            `json:"endpoint"`
	UpstreamPath        string            `json:"upstream_path"`
	Group               *adminRouteTarget `json:"group,omitempty"`
	KeyConfigured       bool              `json:"key_configured"`
	GroupEnabled        bool              `json:"group_enabled"`
	ModelEnabled        bool              `json:"model_enabled"`
	Discovered          bool              `json:"discovered"`
	CatalogState        string            `json:"catalog_state"`
	Routable            bool              `json:"routable"`
	CompatibilityFilter string            `json:"compatibility_filter,omitempty"`
	Reason              string            `json:"reason,omitempty"`
}

type adminRouteTarget struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Platform    string `json:"platform"`
}

type adminClientConfigResponse struct {
	ProviderName       string `json:"provider_name"`
	BaseURL            string `json:"base_url"`
	APIKey             string `json:"api_key"`
	DefaultModel       string `json:"default_model"`
	WireAPI            string `json:"wire_api"`
	SupportsWebSockets bool   `json:"supports_websockets"`
}

type adminSettingsResponse struct {
	UpstreamURL string               `json:"upstream_url"`
	Persisted   bool                 `json:"persisted"`
	Groups      []adminSettingsGroup `json:"groups"`
}

type adminSettingsGroup struct {
	ID            int    `json:"id"`
	Name          string `json:"name"`
	DisplayName   string `json:"display_name"`
	Platform      string `json:"platform"`
	KeyConfigured bool   `json:"key_configured"`
	KeySource     string `json:"key_source"`
}

type adminSettingsUpdateRequest struct {
	UpstreamURL string                     `json:"upstream_url"`
	Groups      []adminSettingsGroupUpdate `json:"groups"`
}

type adminSettingsGroupUpdate struct {
	ID       int    `json:"id"`
	Key      string `json:"key"`
	ClearKey bool   `json:"clear_key"`
}

type adminSettingsUpdateResponse struct {
	Status       string                `json:"status"`
	ModelCount   int                   `json:"model_count"`
	RefreshError string                `json:"refresh_error,omitempty"`
	Settings     adminSettingsResponse `json:"settings"`
}

type adminEnabledRequest struct {
	Enabled *bool `json:"enabled"`
}

type adminModelEnabledRequest struct {
	GroupID int    `json:"group_id"`
	Model   string `json:"model"`
	Enabled *bool  `json:"enabled"`
}

type adminControlUpdateResponse struct {
	Status       string `json:"status"`
	GroupID      int    `json:"group_id"`
	Model        string `json:"model,omitempty"`
	Enabled      bool   `json:"enabled"`
	ModelCount   int    `json:"model_count"`
	RefreshError string `json:"refresh_error,omitempty"`
}

func (g *Gateway) handleAdminOverview(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, g.adminOverview(time.Now()))
}

func (g *Gateway) adminOverview(now time.Time) adminOverviewResponse {
	cfg := g.snapshotConfig()
	control := g.snapshotRouteControlState()
	g.cacheMu.Lock()
	cache := cloneModelCache(g.cache)
	g.cacheMu.Unlock()

	latestModels := g.requests.latestByModel()
	latestGroups := g.requests.latestByGroup()
	configuredGroups := 0
	availableGroups := 0
	enabledGroups := 0
	activeGroups := 0
	groups := make([]adminGroupOverview, 0, len(cfg.Groups))
	routes := make([]adminRouteOverview, 0)
	for _, group := range cfg.Groups {
		groupControl := controlGroup(control, group.ID)
		enabled := groupControl.Enabled
		active := groupIsActive(group, groupControl)
		if enabled {
			enabledGroups++
		}
		if active {
			activeGroups++
		}
		if active && group.Key != "" {
			configuredGroups++
		}
		state := cache.GroupStates[group.ID]
		cached := cache.GroupModels[group.ID]
		publishedCount := publishedModelCount(group, groupControl, cached)
		if active && state.Available && publishedCount > 0 {
			availableGroups++
		}
		catalogState := adminGroupCatalogState(now, cache, group, state, groupControl)
		discovered := discoveredModelSet(cached)
		enabledModels := enabledModelCount(group, groupControl)
		disabledModels := disabledModelCount(group, groupControl)
		groupOverview := adminGroupOverview{
			ID:                 group.ID,
			Name:               group.Name,
			DisplayName:        group.DisplayName,
			Platform:           group.Platform,
			KeyConfigured:      group.Key != "",
			Enabled:            enabled,
			Active:             active,
			WhitelistCount:     len(group.Models),
			EnabledModelCount:  enabledModels,
			DisabledModelCount: disabledModels,
			PublishedCount:     publishedCount,
			DiscoveredCount:    len(discovered),
			CatalogState:       catalogState,
			DirectoryFetchOK:   !state.LastAttemptAt.IsZero() && state.Error == "",
			CachedAvailable:    state.Available,
			RetainedAfterError: state.Available && state.Error != "",
			LastAttemptAt:      timePointer(state.LastAttemptAt),
			LastSuccessAt:      timePointer(state.LastSuccessAt),
			LastError:          state.Error,
		}
		if record, ok := latestGroups[group.ID]; ok {
			recordCopy := record
			groupOverview.LastRequest = &recordCopy
		}
		groups = append(groups, groupOverview)

		seedSet := make(map[string]struct{}, len(group.Models))
		routeModels := make([]string, 0, len(group.Models)+len(discovered))
		for _, model := range group.Models {
			seedSet[model] = struct{}{}
			routeModels = append(routeModels, model)
		}
		discoveredIDs := make([]string, 0, len(discovered))
		for model := range discovered {
			discoveredIDs = append(discoveredIDs, model)
		}
		sort.Strings(discoveredIDs)
		for _, model := range discoveredIDs {
			if _, ok := seedSet[model]; ok {
				continue
			}
			routeModels = append(routeModels, model)
		}
		for _, model := range routeModels {
			_, inSeed := seedSet[model]
			modelEnabled := modelIsPublished(groupControl, model)
			route := adminRouteOverview{
				Model:        model,
				GroupID:      group.ID,
				GroupName:    group.DisplayName,
				Platform:     group.Platform,
				Configured:   inSeed,
				GroupEnabled: enabled,
				ModelEnabled: modelEnabled,
				CatalogState: catalogState,
			}
			_, route.Discovered = discovered[model]
			route.Published = active && modelEnabled && route.Discovered && state.Available
			if record, ok := latestModels[model]; ok {
				recordCopy := record
				route.LastRequest = &recordCopy
			}
			routes = append(routes, route)
		}
	}

	catalogState := adminCatalogState(now, cache, activeGroups)
	status := "ok"
	ready := activeGroups > 0 && availableGroups > 0 && len(cache.Models) > 0
	if activeGroups == 0 {
		status = "idle"
	} else if !ready {
		status = "failed"
	} else if configuredGroups != activeGroups || availableGroups != activeGroups || catalogState != "fresh" {
		status = "degraded"
	}
	return adminOverviewResponse{
		GeneratedAt: now.UTC(),
		Gateway: adminGatewayOverview{
			Status:           status,
			Ready:            ready,
			UpstreamURL:      sanitizedURL(cfg.UpstreamURL),
			ConfiguredGroups: configuredGroups,
			TotalGroups:      len(cfg.Groups),
			EnabledGroups:    enabledGroups,
			DisabledGroups:   len(cfg.Groups) - enabledGroups,
			ActiveGroups:     activeGroups,
			AvailableGroups:  availableGroups,
			MonitorURL:       adminMonitorURL(cfg.UpstreamURL),
		},
		Catalog: adminCatalogOverview{
			State:       catalogState,
			ModelCount:  len(cache.Models),
			RefreshedAt: timePointer(cache.RefreshedAt),
			ExpiresAt:   timePointer(cache.ExpiresAt),
			Partial:     hasPartialModelFailure(cache.GroupStates),
		},
		Traffic: g.requests.summary(),
		Groups:  groups,
		Routes:  routes,
	}
}

func (g *Gateway) handleAdminRequests(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value <= 0 || value > adminRequestLimit {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "limit must be between 1 and 200", "limit")
			return
		}
		limit = value
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data":  g.requests.list(limit),
		"limit": limit,
	})
}

func (g *Gateway) handleAdminResolve(w http.ResponseWriter, r *http.Request) {
	if !authorizeAdminPost(w, r) {
		return
	}
	body, err := readBody(r.Body, 64<<10)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "failed to read request body", "")
		return
	}
	var request adminResolveRequest
	if err := decodeSingleJSON(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "request body must be valid JSON", "")
		return
	}
	if strings.TrimSpace(request.Model) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "model is required", "model")
		return
	}
	endpoint, path, ok := normalizeAdminEndpoint(request.Endpoint)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "unsupported endpoint", "endpoint")
		return
	}

	cfg := g.snapshotConfig()
	g.cacheMu.Lock()
	cache := cloneModelCache(g.cache)
	g.cacheMu.Unlock()
	controlState := g.snapshotRouteControlState()
	group, matched, disabledOwner := groupForModel(cfg, controlState, cache, request.Model)
	response := adminResolveResponse{
		Matched:      matched,
		Model:        request.Model,
		Endpoint:     endpoint,
		UpstreamPath: path,
	}
	if !matched {
		if disabledOwner.ID != 0 {
			response.Group = &adminRouteTarget{
				ID:          disabledOwner.ID,
				Name:        disabledOwner.Name,
				DisplayName: disabledOwner.DisplayName,
				Platform:    disabledOwner.Platform,
			}
			response.CatalogState = "disabled"
			response.Reason = "group_disabled"
			writeJSON(w, http.StatusOK, response)
			return
		}
		response.CatalogState = "not_configured"
		response.Reason = "model_not_configured"
		writeJSON(w, http.StatusOK, response)
		return
	}

	state := cache.GroupStates[group.ID]
	control, controlKnown := g.routeControlForGroup(group.ID)
	response.Group = &adminRouteTarget{
		ID:          group.ID,
		Name:        group.Name,
		DisplayName: group.DisplayName,
		Platform:    group.Platform,
	}
	response.KeyConfigured = group.Key != ""
	response.GroupEnabled = controlKnown && control.Enabled
	response.ModelEnabled = controlKnown && modelIsPublished(control, request.Model)
	response.CatalogState = adminGroupCatalogState(time.Now(), cache, group, state, control)
	_, response.Discovered = discoveredModelSet(cache.GroupModels[group.ID])[request.Model]
	// Publish switches only affect catalog exposure, not direct inference routability.
	response.Routable = response.GroupEnabled && response.KeyConfigured && response.Discovered && state.Available
	if endpoint == "responses" && strings.EqualFold(group.Platform, "anthropic") {
		response.CompatibilityFilter = "anthropic_hosted_search,anthropic_namespace_flatten"
	}
	switch {
	case !response.GroupEnabled:
		response.Reason = "group_disabled"
	case !response.KeyConfigured:
		response.Reason = "group_key_missing"
	case !response.Discovered:
		response.Reason = "model_not_in_catalog"
	case !state.Available:
		response.Reason = "group_unavailable"
	case !response.ModelEnabled:
		response.Reason = "unpublished"
	}
	writeJSON(w, http.StatusOK, response)
}

func (g *Gateway) handleAdminRefresh(w http.ResponseWriter, r *http.Request) {
	if !authorizeAdminPost(w, r) {
		return
	}
	g.refreshAndWrite(w, r)
}

func (g *Gateway) handleAdminClientConfig(w http.ResponseWriter, r *http.Request) {
	if !authorizeAdminPost(w, r) {
		return
	}
	cfg := g.snapshotConfig()
	control := g.snapshotRouteControlState()
	writeJSON(w, http.StatusOK, adminClientConfigResponse{
		ProviderName:       "Sub2API Gateway",
		BaseURL:            adminBaseURL(r),
		APIKey:             cfg.RouterToken,
		DefaultModel:       adminDefaultModel(cfg, control),
		WireAPI:            "responses",
		SupportsWebSockets: false,
	})
}

func (g *Gateway) handleAdminSettings(w http.ResponseWriter, _ *http.Request) {
	cfg := g.snapshotConfig()
	response, err := adminSettingsSnapshot(cfg)
	if err != nil {
		g.logger.Error("runtime_settings_read_failed", "error", err)
		writeError(w, http.StatusInternalServerError, "server_error", "failed to read runtime settings", "")
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func (g *Gateway) handleAdminSettingsUpdate(w http.ResponseWriter, r *http.Request) {
	if !authorizeAdminPost(w, r) {
		return
	}
	body, err := readBody(r.Body, 128<<10)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "failed to read request body", "")
		return
	}
	var request adminSettingsUpdateRequest
	if err := decodeSingleJSON(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "request body must be valid JSON", "")
		return
	}

	current := g.snapshotConfig()
	if strings.TrimSpace(current.SettingsPath) == "" {
		writeError(w, http.StatusServiceUnavailable, "server_error", "runtime settings persistence is not configured", "")
		return
	}
	settings, found, err := loadRuntimeSettings(current.SettingsPath)
	if err != nil {
		g.logger.Error("runtime_settings_load_failed", "error", err)
		writeError(w, http.StatusInternalServerError, "server_error", "failed to load runtime settings", "")
		return
	}
	if !found {
		settings = runtimeSettings{
			Version:   runtimeSettingsVersion,
			GroupKeys: make(map[string]string),
		}
	}
	if settings.GroupKeys == nil {
		settings.GroupKeys = make(map[string]string)
	}

	next := cloneConfig(current)
	next.UpstreamURL = strings.TrimSpace(request.UpstreamURL)
	settings.UpstreamURL = next.UpstreamURL
	configured := make(map[int]int, len(next.Groups))
	for index, group := range next.Groups {
		configured[group.ID] = index
	}
	seen := make(map[int]struct{}, len(request.Groups))
	for _, update := range request.Groups {
		index, ok := configured[update.ID]
		if !ok || update.ID <= 0 {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "settings contain an unknown group id", "group_id")
			return
		}
		if _, duplicate := seen[update.ID]; duplicate {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "settings contain a duplicate group id", "group_id")
			return
		}
		seen[update.ID] = struct{}{}
		key := strings.TrimSpace(update.Key)
		if len(key) > 8192 {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "group key is too long", "key")
			return
		}
		if update.ClearKey && key != "" {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "clear_key and key cannot be set together", "key")
			return
		}
		if !update.ClearKey && key == "" {
			continue
		}
		settings.GroupKeys[strconv.Itoa(update.ID)] = key
		next.Groups[index].Key = key
		next.Groups[index].KeySource = "settings"
	}
	if err := validateConfig(next); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", err.Error(), "")
		return
	}
	if err := persistRuntimeSettings(current.SettingsPath, settings); err != nil {
		g.logger.Error("runtime_settings_persist_failed", "error", err)
		writeError(w, http.StatusInternalServerError, "server_error", "failed to save runtime settings", "")
		return
	}

	g.configMu.Lock()
	g.config = cloneConfig(next)
	g.configMu.Unlock()
	g.invalidateModelCache()
	models, _, refreshErr := g.models(r.Context(), true)
	status := "saved"
	refreshError := ""
	if refreshErr != nil {
		status = "saved_refresh_failed"
		refreshError = refreshErr.Error()
	}
	response, snapshotErr := adminSettingsSnapshot(next)
	if snapshotErr != nil {
		g.logger.Error("runtime_settings_snapshot_failed", "error", snapshotErr)
		writeError(w, http.StatusInternalServerError, "server_error", "settings were saved but could not be read back", "")
		return
	}
	writeJSON(w, http.StatusOK, adminSettingsUpdateResponse{
		Status:       status,
		ModelCount:   len(models),
		RefreshError: refreshError,
		Settings:     response,
	})
}

func adminSettingsSnapshot(cfg Config) (adminSettingsResponse, error) {
	_, persisted, err := loadRuntimeSettings(cfg.SettingsPath)
	if err != nil {
		return adminSettingsResponse{}, err
	}
	groups := make([]adminSettingsGroup, 0, len(cfg.Groups))
	for _, group := range cfg.Groups {
		source := group.KeySource
		if source == "" {
			source = "missing"
		}
		groups = append(groups, adminSettingsGroup{
			ID:            group.ID,
			Name:          group.Name,
			DisplayName:   group.DisplayName,
			Platform:      group.Platform,
			KeyConfigured: group.Key != "",
			KeySource:     source,
		})
	}
	return adminSettingsResponse{
		UpstreamURL: sanitizedURL(cfg.UpstreamURL),
		Persisted:   persisted,
		Groups:      groups,
	}, nil
}

func (g *Gateway) handleAdminGroupEnabled(w http.ResponseWriter, r *http.Request) {
	if !authorizeAdminPost(w, r) {
		return
	}
	groupID, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || groupID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "group id must be a positive integer", "group_id")
		return
	}
	body, err := readBody(r.Body, 64<<10)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "failed to read request body", "")
		return
	}
	var request adminEnabledRequest
	if err := decodeSingleJSON(body, &request); err != nil || request.Enabled == nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "enabled must be a boolean", "enabled")
		return
	}
	cfg := g.snapshotConfig()
	if err := g.setGroupEnabled(cfg, groupID, *request.Enabled); err != nil {
		writeError(w, http.StatusNotFound, "invalid_request_error", err.Error(), "group_id")
		return
	}
	g.writeAdminControlUpdate(w, r, groupID, "", *request.Enabled)
}

func (g *Gateway) handleAdminModelEnabled(w http.ResponseWriter, r *http.Request) {
	if !authorizeAdminPost(w, r) {
		return
	}
	body, err := readBody(r.Body, 64<<10)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "failed to read request body", "")
		return
	}
	var request adminModelEnabledRequest
	if err := decodeSingleJSON(body, &request); err != nil || request.GroupID <= 0 || strings.TrimSpace(request.Model) == "" || request.Enabled == nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "group_id, model, and boolean enabled are required", "")
		return
	}
	cfg := g.snapshotConfig()
	if err := g.setModelEnabled(cfg, request.GroupID, request.Model, *request.Enabled); err != nil {
		writeError(w, http.StatusNotFound, "invalid_request_error", err.Error(), "model")
		return
	}
	g.writeAdminControlUpdate(w, r, request.GroupID, request.Model, *request.Enabled)
}

func (g *Gateway) writeAdminControlUpdate(w http.ResponseWriter, r *http.Request, groupID int, model string, enabled bool) {
	models, _, err := g.models(r.Context(), true)
	response := adminControlUpdateResponse{
		Status:     "applied",
		GroupID:    groupID,
		Model:      model,
		Enabled:    enabled,
		ModelCount: len(models),
	}
	if err != nil {
		response.Status = "applied_refresh_failed"
		response.RefreshError = err.Error()
	}
	writeJSON(w, http.StatusOK, response)
}

func authorizeAdminPost(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("X-Gateway-Admin") != "dashboard" {
		writeError(w, http.StatusForbidden, "permission_error", "admin request marker is required", "")
		return false
	}
	origin, err := url.Parse(strings.TrimSpace(r.Header.Get("Origin")))
	expectedScheme := "http"
	if r.TLS != nil {
		expectedScheme = "https"
	}
	if err != nil || origin.Host == "" || !strings.EqualFold(origin.Host, r.Host) || !strings.EqualFold(origin.Scheme, expectedScheme) {
		writeError(w, http.StatusForbidden, "permission_error", "same-origin admin request is required", "")
		return false
	}
	return true
}

func adminBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/v1"
}

func adminMonitorURL(upstream string) string {
	target, err := url.Parse(strings.TrimSpace(upstream))
	if err != nil || target.Hostname() == "" {
		return ""
	}
	host := target.Hostname()
	if host == "sub2api" || host == "host.docker.internal" || host == "localhost" {
		host = "127.0.0.1"
	}
	if port := target.Port(); port != "" {
		target.Host = net.JoinHostPort(host, port)
	} else {
		target.Host = host
	}
	target.User = nil
	target.Path = "/admin/channels/monitor"
	target.RawPath = ""
	target.RawQuery = ""
	target.Fragment = ""
	return target.String()
}

func adminDefaultModel(cfg Config, control routeControlState) string {
	const preferred = "gpt-5.6-terra"
	for _, group := range cfg.Groups {
		groupControl := controlGroup(control, group.ID)
		for _, model := range group.Models {
			if model == preferred && modelIsEnabled(groupControl, model) {
				return preferred
			}
		}
	}
	for _, group := range cfg.Groups {
		groupControl := controlGroup(control, group.ID)
		for _, model := range group.Models {
			if modelIsEnabled(groupControl, model) {
				return model
			}
		}
	}
	return ""
}

func adminSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

func adminCatalogState(now time.Time, cache modelCache, activeGroups int) string {
	switch {
	case activeGroups == 0:
		return "idle"
	case cache.RefreshedAt.IsZero():
		return "unknown"
	case len(cache.Models) == 0:
		return "empty"
	case hasPartialModelFailure(cache.GroupStates):
		return "partial"
	case !cache.ExpiresAt.IsZero() && !now.Before(cache.ExpiresAt):
		return "expired"
	default:
		return "fresh"
	}
}

func adminGroupCatalogState(now time.Time, cache modelCache, group GroupConfig, state modelGroupState, control groupControlState) string {
	switch {
	case !control.Enabled:
		return "disabled"
	case !groupIsActive(group, control):
		return "inactive"
	case group.Key == "":
		return "unconfigured"
	case state.LastAttemptAt.IsZero() && state.LastSuccessAt.IsZero():
		return "unknown"
	case state.Error != "" && state.Available:
		return "retained"
	case state.Error != "":
		return "error"
	case state.Count == 0:
		return "empty"
	case !state.Available:
		return "unavailable"
	case !cache.ExpiresAt.IsZero() && !now.Before(cache.ExpiresAt):
		return "expired"
	default:
		return "fresh"
	}
}

func discoveredModelSet(group cachedGroupModels) map[string]struct{} {
	models := make(map[string]struct{}, len(group.Models))
	for _, model := range group.Models {
		models[model.ID] = struct{}{}
	}
	return models
}

func timePointer(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	value = value.UTC()
	return &value
}

func normalizeAdminEndpoint(value string) (string, string, bool) {
	switch strings.TrimSpace(value) {
	case "responses", "/v1/responses", "":
		return "responses", "/v1/responses", true
	case "chat_completions", "/v1/chat/completions":
		return "chat_completions", "/v1/chat/completions", true
	default:
		return "", "", false
	}
}

func adminEndpointName(path string) string {
	name, _, ok := normalizeAdminEndpoint(path)
	if ok {
		return name
	}
	return strings.TrimPrefix(path, "/v1/")
}

func decodeSingleJSON(body []byte, value any) error {
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	if err := decoder.Decode(value); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("multiple JSON values")
	}
	return nil
}
