package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDefaultRouteControlStateEnablesConfiguredRoutes(t *testing.T) {
	cfg := testConfig("http://upstream.test")
	state := defaultRouteControlState(cfg)
	for _, group := range cfg.Groups {
		control, ok := state.Groups[group.ID]
		if !ok || !control.Enabled {
			t.Fatalf("group %d was not enabled: %#v", group.ID, control)
		}
		for _, model := range group.Models {
			if !control.Models[model] {
				t.Fatalf("model %q in group %d was not enabled", model, group.ID)
			}
		}
	}
}

func TestRouteControlStatePersistsReloadsAndSecuresFile(t *testing.T) {
	cfg := testConfig("http://upstream.test")
	path := filepath.Join(t.TempDir(), "state", "group-state.json")
	cfg.StatePath = path

	gateway := newTestGateway(t, cfg, nil)
	if err := gateway.setGroupEnabled(cfg, 15, false); err != nil {
		t.Fatal(err)
	}
	if err := gateway.setModelEnabled(cfg, 12, "gpt-test", false); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("state permissions = %o, want 600", got)
	}

	reloaded := newTestGateway(t, cfg, nil)
	if control, _ := reloaded.routeControlForGroup(15); control.Enabled {
		t.Fatal("disabled group was re-enabled after reload")
	}
	if control, _ := reloaded.routeControlForGroup(12); control.Models["gpt-test"] {
		t.Fatal("disabled model was re-enabled after reload")
	}
}

func TestPersistedStateKeepsNewRoutesDisabled(t *testing.T) {
	cfg := testConfig("http://upstream.test")
	path := filepath.Join(t.TempDir(), "group-state.json")
	cfg.StatePath = path
	if err := persistRouteControlState(path, defaultRouteControlState(cfg)); err != nil {
		t.Fatal(err)
	}

	cfg.Groups[0].Models = append(cfg.Groups[0].Models, "gpt-new")
	cfg.Groups = append(cfg.Groups, GroupConfig{
		ID: 16, Name: "gemini", Platform: "gemini", KeyEnv: "TEST_GEMINI_KEY", Key: "gemini-secret", Models: []string{"gemini-new"},
	})
	state, persisted, err := loadRouteControlState(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !persisted {
		t.Fatal("existing state was not marked persisted")
	}
	if state.Groups[12].Models["gpt-new"] {
		t.Fatal("new model was enabled despite an existing state file")
	}
	if state.Groups[16].Enabled || state.Groups[16].Models["gemini-new"] {
		t.Fatalf("new group was enabled: %#v", state.Groups[16])
	}
}

func TestLoadRouteControlStateRejectsInvalidFiles(t *testing.T) {
	cfg := testConfig("http://upstream.test")
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{name: "broken json", content: `{`, want: "decode gateway state"},
		{name: "unsupported version", content: `{"version":2,"groups":{}}`, want: "unsupported gateway state version"},
		{name: "invalid group id", content: `{"version":1,"groups":{"012":{"enabled":true,"models":{}}}}`, want: "invalid group id"},
		{name: "unknown group", content: `{"version":1,"groups":{"99":{"enabled":true,"models":{}}}}`, want: "unknown group id"},
		{name: "empty model", content: `{"version":1,"groups":{"12":{"enabled":true,"models":{"":true}}}}`, want: "empty model id"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "group-state.json")
			if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
				t.Fatal(err)
			}
			_, _, err := loadRouteControlState(path, cfg)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want substring %q", err, test.want)
			}
		})
	}
}

func TestDisabledGroupSkipsRefreshAndRetainsLastCatalog(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	failDeepSeek := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Authorization")
		mu.Lock()
		calls[key]++
		shouldFail := failDeepSeek && key == "Bearer deepseek-secret"
		mu.Unlock()
		if shouldFail {
			http.Error(w, "upstream down", http.StatusBadGateway)
			return
		}
		switch key {
		case "Bearer gpt-secret":
			_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"}]}`)
		case "Bearer deepseek-secret":
			_, _ = io.WriteString(w, `{"data":[{"id":"deepseek-test"}]}`)
		default:
			http.Error(w, "bad key", http.StatusUnauthorized)
		}
	}))
	defer upstream.Close()

	cfg := testConfig(upstream.URL)
	gateway := newTestGateway(t, cfg, upstream.Client())
	models, _, err := gateway.models(t.Context(), true)
	if err != nil || len(models) != 2 {
		t.Fatalf("initial refresh models=%v err=%v", models, err)
	}

	if err := gateway.setGroupEnabled(cfg, 15, false); err != nil {
		t.Fatal(err)
	}
	models, cache, err := gateway.models(t.Context(), true)
	if err != nil || len(models) != 1 || models[0].ID != "gpt-test" {
		t.Fatalf("disabled refresh models=%v err=%v", models, err)
	}
	if _, retained := cache.GroupModels[15]; !retained {
		t.Fatal("inactive group lost its last successful catalog")
	}
	mu.Lock()
	deepSeekCalls := calls["Bearer deepseek-secret"]
	mu.Unlock()
	if deepSeekCalls != 1 {
		t.Fatalf("disabled group refresh calls = %d, want 1 initial call only", deepSeekCalls)
	}

	if err := gateway.setGroupEnabled(cfg, 15, true); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	failDeepSeek = true
	mu.Unlock()
	models, cache, err = gateway.models(t.Context(), true)
	if err != nil || len(models) != 2 {
		t.Fatalf("retained refresh models=%v err=%v", models, err)
	}
	if state := cache.GroupStates[15]; !state.Available || state.Error == "" {
		t.Fatalf("re-enabled group did not use retained cache: %#v", state)
	}
}

func TestDisabledRoutesAreNotPublishedButModelStillProxyable(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			key := r.Header.Get("Authorization")
			switch key {
			case "Bearer gpt-secret":
				_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"},{"id":"gpt-extra"}]}`)
			case "Bearer deepseek-secret":
				_, _ = io.WriteString(w, `{"data":[{"id":"deepseek-test"}]}`)
			default:
				http.Error(w, "bad key", http.StatusUnauthorized)
			}
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer upstream.Close()

	cfg := testConfig(upstream.URL)
	gateway := newTestGateway(t, cfg, upstream.Client())
	if _, _, err := gateway.models(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if err := gateway.setGroupEnabled(cfg, 15, false); err != nil {
		t.Fatal(err)
	}
	if err := gateway.setModelEnabled(cfg, 12, "gpt-test", false); err != nil {
		t.Fatal(err)
	}
	if err := gateway.setModelEnabled(cfg, 12, "gpt-extra", false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := gateway.models(t.Context(), true); err != nil {
		t.Fatal(err)
	}

	modelsRequest := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	modelsRequest.Header.Set("Authorization", "Bearer router-secret")
	modelsRecorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(modelsRecorder, modelsRequest)
	if modelsRecorder.Code != http.StatusOK || !strings.Contains(modelsRecorder.Body.String(), `"data":[]`) {
		t.Fatalf("models status=%d body=%s", modelsRecorder.Code, modelsRecorder.Body.String())
	}

	// Group disable still blocks inference.
	deepseekRequest := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"deepseek-test"}`))
	deepseekRequest.Header.Set("Authorization", "Bearer router-secret")
	deepseekRecorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(deepseekRecorder, deepseekRequest)
	if deepseekRecorder.Code != http.StatusServiceUnavailable || !strings.Contains(deepseekRecorder.Body.String(), `"type":"group_disabled"`) {
		t.Fatalf("deepseek status=%d body=%s", deepseekRecorder.Code, deepseekRecorder.Body.String())
	}

	// Model publish switch only hides from catalog; direct inference remains open.
	gptRequest := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-test"}`))
	gptRequest.Header.Set("Authorization", "Bearer router-secret")
	gptRecorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(gptRecorder, gptRequest)
	if gptRecorder.Code != http.StatusOK {
		t.Fatalf("unpublished model proxy status=%d body=%s", gptRecorder.Code, gptRecorder.Body.String())
	}

	extraRequest := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-extra"}`))
	extraRequest.Header.Set("Authorization", "Bearer router-secret")
	extraRecorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(extraRecorder, extraRequest)
	if extraRecorder.Code != http.StatusOK {
		t.Fatalf("discovered unpublished model proxy status=%d body=%s", extraRecorder.Code, extraRecorder.Body.String())
	}

	healthRequest := httptest.NewRequest(http.MethodGet, "/health", nil)
	healthRecorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(healthRecorder, healthRequest)
	var health struct {
		Status string `json:"status"`
		Ready  bool   `json:"ready"`
	}
	if err := json.Unmarshal(healthRecorder.Body.Bytes(), &health); err != nil {
		t.Fatal(err)
	}
	if health.Ready || health.Status == "idle" || health.Status == "ok" {
		t.Fatalf("health = %#v body=%s", health, healthRecorder.Body.String())
	}
}

func TestAdminPublishingControlsRequireSameOriginAndPersist(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"},{"id":"deepseek-test"}]}`)
	}))
	defer upstream.Close()

	cfg := testConfig(upstream.URL)
	cfg.StatePath = filepath.Join(t.TempDir(), "group-state.json")
	gateway := newTestGateway(t, cfg, upstream.Client())
	post := func(path, body, origin, marker string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		request.Host = "127.0.0.1:4000"
		request.Header.Set("Content-Type", "application/json")
		if origin != "" {
			request.Header.Set("Origin", origin)
		}
		if marker != "" {
			request.Header.Set("X-Gateway-Admin", marker)
		}
		recorder := httptest.NewRecorder()
		gateway.Handler().ServeHTTP(recorder, request)
		return recorder
	}

	if response := post("/admin/api/groups/15/enabled", `{"enabled":false}`, "", "dashboard"); response.Code != http.StatusForbidden {
		t.Fatalf("missing origin status = %d", response.Code)
	}
	if response := post("/admin/api/groups/15/enabled", `{"enabled":false}`, "http://127.0.0.1:4000", ""); response.Code != http.StatusForbidden {
		t.Fatalf("missing marker status = %d", response.Code)
	}
	if response := post("/admin/api/groups/15/enabled", `{"enabled":false}`, "http://127.0.0.1:4000", "dashboard"); response.Code != http.StatusOK {
		t.Fatalf("group control status=%d body=%s", response.Code, response.Body.String())
	}
	if response := post("/admin/api/models/enabled", `{"group_id":12,"model":"gpt-test","enabled":false}`, "http://127.0.0.1:4000", "dashboard"); response.Code != http.StatusOK {
		t.Fatalf("model control status=%d body=%s", response.Code, response.Body.String())
	}

	reloaded := newTestGateway(t, cfg, upstream.Client())
	group, _ := reloaded.routeControlForGroup(15)
	gpt, _ := reloaded.routeControlForGroup(12)
	if group.Enabled || gpt.Models["gpt-test"] {
		t.Fatalf("controls were not persisted: group=%#v gpt=%#v", group, gpt)
	}
}

func TestInactiveGroupDoesNotDegradeHealthyGateway(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer deepseek-secret" {
			http.Error(w, "disabled upstream", http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"}]}`)
	}))
	defer upstream.Close()

	cfg := testConfig(upstream.URL)
	gateway := newTestGateway(t, cfg, upstream.Client())
	if err := gateway.setGroupEnabled(cfg, 15, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := gateway.models(t.Context(), true); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodGet, "/health", nil)
	recorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"status":"ok"`) {
		t.Fatalf("health status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestRouteControlStateUpdatedAtIsWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "group-state.json")
	before := time.Now().Add(-time.Second)
	if err := persistRouteControlState(path, defaultRouteControlState(testConfig("http://upstream.test"))); err != nil {
		t.Fatal(err)
	}
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stored persistedRouteControlState
	if err := json.Unmarshal(payload, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.UpdatedAt.Before(before) || stored.UpdatedAt.After(time.Now().Add(time.Second)) {
		t.Fatalf("updated_at = %s", stored.UpdatedAt)
	}
}
