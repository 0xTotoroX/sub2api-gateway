package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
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
	WhitelistCount     int            `json:"whitelist_count"`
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

func (g *Gateway) handleAdminOverview(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, g.adminOverview(time.Now()))
}

func (g *Gateway) adminOverview(now time.Time) adminOverviewResponse {
	cfg := g.snapshotConfig()
	g.cacheMu.Lock()
	cache := cloneModelCache(g.cache)
	g.cacheMu.Unlock()

	latestModels := g.requests.latestByModel()
	latestGroups := g.requests.latestByGroup()
	configuredGroups := 0
	availableGroups := 0
	groups := make([]adminGroupOverview, 0, len(cfg.Groups))
	routes := make([]adminRouteOverview, 0)
	for _, group := range cfg.Groups {
		if group.Key != "" {
			configuredGroups++
		}
		state := cache.GroupStates[group.ID]
		if state.Available {
			availableGroups++
		}
		catalogState := adminGroupCatalogState(now, cache, group, state)
		discovered := discoveredModelSet(cache.GroupModels[group.ID])
		groupOverview := adminGroupOverview{
			ID:                 group.ID,
			Name:               group.Name,
			DisplayName:        group.DisplayName,
			Platform:           group.Platform,
			KeyConfigured:      group.Key != "",
			WhitelistCount:     len(group.Models),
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

		for _, model := range group.Models {
			route := adminRouteOverview{
				Model:        model,
				GroupID:      group.ID,
				GroupName:    group.DisplayName,
				Platform:     group.Platform,
				Configured:   true,
				CatalogState: catalogState,
			}
			_, route.Discovered = discovered[model]
			if record, ok := latestModels[model]; ok {
				recordCopy := record
				route.LastRequest = &recordCopy
			}
			routes = append(routes, route)
		}
	}

	catalogState := adminCatalogState(now, cache)
	status := "ok"
	if configuredGroups == 0 || len(cache.Models) == 0 {
		status = "failed"
	} else if configuredGroups != len(cfg.Groups) || availableGroups != len(cfg.Groups) || catalogState != "fresh" {
		status = "degraded"
	}
	return adminOverviewResponse{
		GeneratedAt: now.UTC(),
		Gateway: adminGatewayOverview{
			Status:           status,
			Ready:            configuredGroups > 0 && len(cache.Models) > 0,
			UpstreamURL:      sanitizedURL(cfg.UpstreamURL),
			ConfiguredGroups: configuredGroups,
			TotalGroups:      len(cfg.Groups),
			MonitorURL:       "http://127.0.0.1:8080/admin/channels/monitor",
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
	group, matched := groupForModel(cfg, request.Model)
	response := adminResolveResponse{
		Matched:      matched,
		Model:        request.Model,
		Endpoint:     endpoint,
		UpstreamPath: path,
	}
	if !matched {
		response.CatalogState = "not_configured"
		response.Reason = "model_not_configured"
		writeJSON(w, http.StatusOK, response)
		return
	}

	g.cacheMu.Lock()
	cache := cloneModelCache(g.cache)
	g.cacheMu.Unlock()
	state := cache.GroupStates[group.ID]
	response.Group = &adminRouteTarget{
		ID:          group.ID,
		Name:        group.Name,
		DisplayName: group.DisplayName,
		Platform:    group.Platform,
	}
	response.KeyConfigured = group.Key != ""
	response.CatalogState = adminGroupCatalogState(time.Now(), cache, group, state)
	_, response.Discovered = discoveredModelSet(cache.GroupModels[group.ID])[request.Model]
	response.Routable = response.KeyConfigured && response.Discovered && state.Available
	if endpoint == "responses" && strings.EqualFold(group.Platform, "anthropic") {
		response.CompatibilityFilter = "anthropic_hosted_search"
	}
	switch {
	case !response.KeyConfigured:
		response.Reason = "group_key_missing"
	case !response.Discovered:
		response.Reason = "model_not_in_catalog"
	case !state.Available:
		response.Reason = "group_unavailable"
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
	writeJSON(w, http.StatusOK, adminClientConfigResponse{
		ProviderName:       "Sub2API Router",
		BaseURL:            adminBaseURL(r),
		APIKey:             cfg.RouterToken,
		DefaultModel:       adminDefaultModel(cfg),
		WireAPI:            "responses",
		SupportsWebSockets: false,
	})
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

func adminDefaultModel(cfg Config) string {
	const preferred = "gpt-5.6-terra"
	for _, group := range cfg.Groups {
		for _, model := range group.Models {
			if model == preferred {
				return preferred
			}
		}
	}
	for _, group := range cfg.Groups {
		if len(group.Models) > 0 {
			return group.Models[0]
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

func adminCatalogState(now time.Time, cache modelCache) string {
	switch {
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

func adminGroupCatalogState(now time.Time, cache modelCache, group GroupConfig, state modelGroupState) string {
	switch {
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
