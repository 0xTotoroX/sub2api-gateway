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
)

func TestRuntimeSettingsOverrideEnvironmentAndUsePrivatePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	settings := runtimeSettings{
		UpstreamURL: "http://runtime.test:9090",
		GroupKeys: map[string]string{
			"12": "runtime-key",
			"15": "",
		},
	}
	if err := persistRuntimeSettings(path, settings); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("settings mode = %o, want 600", info.Mode().Perm())
	}

	cfg := testConfig("http://environment.test:8080")
	cfg.SettingsPath = path
	found, err := applyRuntimeSettings(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !found || cfg.UpstreamURL != "http://runtime.test:9090" {
		t.Fatalf("runtime upstream not applied: found=%v cfg=%#v", found, cfg)
	}
	if cfg.Groups[0].Key != "runtime-key" || cfg.Groups[0].KeySource != "settings" {
		t.Fatalf("runtime key not applied: %#v", cfg.Groups[0])
	}
	if cfg.Groups[1].Key != "" || cfg.Groups[1].KeySource != "settings" {
		t.Fatalf("runtime clear not applied: %#v", cfg.Groups[1])
	}
}

func TestAdminSettingsUpdateIsSameOriginRedactedAndRefreshesWithNewKey(t *testing.T) {
	var mu sync.Mutex
	keysByGroup := make(map[string]string)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		keysByGroup[r.Header.Get("X-Gateway-Group-ID")] = r.Header.Get("Authorization")
		mu.Unlock()
		_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"},{"id":"deepseek-test"}]}`)
	}))
	defer upstream.Close()

	cfg := testConfig(upstream.URL)
	cfg.SettingsPath = filepath.Join(t.TempDir(), "settings.json")
	gateway := newTestGateway(t, cfg, upstream.Client())

	get := httptest.NewRequest(http.MethodGet, "/admin/api/settings", nil)
	getRecorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(getRecorder, get)
	if getRecorder.Code != http.StatusOK {
		t.Fatalf("settings GET status=%d body=%s", getRecorder.Code, getRecorder.Body.String())
	}
	for _, secret := range []string{"gpt-secret", "deepseek-secret"} {
		if strings.Contains(getRecorder.Body.String(), secret) {
			t.Fatalf("settings GET exposed %q", secret)
		}
	}

	body := `{"upstream_url":` + mustJSON(t, upstream.URL) + `,"groups":[{"id":12,"key":"replacement-key"}]}`
	unauthorized := httptest.NewRequest(http.MethodPost, "/admin/api/settings", strings.NewReader(body))
	unauthorizedRecorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(unauthorizedRecorder, unauthorized)
	if unauthorizedRecorder.Code != http.StatusForbidden {
		t.Fatalf("settings POST without origin status=%d", unauthorizedRecorder.Code)
	}

	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4000/admin/api/settings", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://127.0.0.1:4000")
	request.Header.Set("X-Gateway-Admin", "dashboard")
	recorder := httptest.NewRecorder()
	gateway.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("settings POST status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), "replacement-key") {
		t.Fatal("settings POST echoed group key")
	}
	var response adminSettingsUpdateResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Status != "saved" || !response.Settings.Persisted {
		t.Fatalf("settings response=%#v", response)
	}
	mu.Lock()
	gotKey := keysByGroup["12"]
	mu.Unlock()
	if gotKey != "Bearer replacement-key" {
		t.Fatalf("group 12 authorization=%q", gotKey)
	}
	info, err := os.Stat(cfg.SettingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("settings mode=%o", info.Mode().Perm())
	}
}

func TestMissingGroupKeyDoesNotContactUpstream(t *testing.T) {
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"}]}`)
	}))
	defer upstream.Close()
	cfg := testConfig(upstream.URL)
	cfg.Groups[0].Key = ""
	cfg.Groups[1].Key = ""
	gateway := newTestGateway(t, cfg, upstream.Client())
	_, cache, err := gateway.models(t.Context(), true)
	if err == nil {
		t.Fatal("all pending groups unexpectedly produced a usable catalog")
	}
	if calls != 0 {
		t.Fatalf("missing keys contacted upstream %d times", calls)
	}
	if cache.GroupStates[12].Error != "group_key_missing" || cache.GroupStates[15].Error != "group_key_missing" {
		t.Fatalf("missing key states=%#v", cache.GroupStates)
	}
}

func mustJSON(t *testing.T, value string) string {
	t.Helper()
	payload, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(payload)
}
