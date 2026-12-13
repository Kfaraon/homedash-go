package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminSettingsGetPut(t *testing.T) {
	app, _ := newTestApp(t, defaultGroups())
	h := app.buildRouter()

	// GET возвращает порядок по умолчанию.
	rr := doJSON(t, h, http.MethodGet, "/api/admin/settings", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET settings: %d", rr.Code)
	}
	var got struct {
		Settings Settings `json:"settings"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if strings.Join(got.Settings.IconOrder, ",") != "catalog,iconify,favicon,initials" {
		t.Fatalf("default order = %v", got.Settings.IconOrder)
	}

	// PUT сохраняет новый порядок и режим.
	body := `{"settings":{"icon_order":["favicon","catalog"],"favicon_mode":"proxy","favicon_cache_ttl":"6h"}}`
	rr = doJSON(t, h, http.MethodPut, "/api/admin/settings", body, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT settings: %d (%s)", rr.Code, rr.Body.String())
	}

	s := app.GetSettings()
	if strings.Join(s.IconOrder, ",") != "favicon,catalog,initials" {
		t.Fatalf("saved order = %v", s.IconOrder)
	}
	if s.faviconModeOrDefault() != FaviconModeProxy {
		t.Fatalf("saved mode = %q", s.FaviconMode)
	}
}

func TestAdminSettingsRejectsInvalid(t *testing.T) {
	app, _ := newTestApp(t, defaultGroups())
	h := app.buildRouter()

	cases := []string{
		`{"settings":{"icon_order":["nope"]}}`,
		`{"settings":{"favicon_mode":"weird"}}`,
		`{"settings":{"favicon_cache_ttl":"abc"}}`,
	}
	for _, body := range cases {
		rr := doJSON(t, h, http.MethodPut, "/api/admin/settings", body, nil)
		if rr.Code != http.StatusBadRequest {
			t.Errorf("body %s: got %d, want 400", body, rr.Code)
		}
	}
}

func TestAdminIconCandidatesPreview(t *testing.T) {
	app, _ := newTestApp(t, defaultGroups())
	h := app.buildRouter()

	rr := doJSON(t, h, http.MethodGet,
		"/api/admin/icon-candidates?name=Zzz+Unknown&url=https://example.com", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("icon-candidates: %d", rr.Code)
	}
	var got struct {
		Candidates []string `json:"candidates"`
		Color      string   `json:"color"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got.Candidates) == 0 {
		t.Fatal("expected candidates")
	}
	joined := strings.Join(got.Candidates, " ")
	if !strings.Contains(joined, "example.com/favicon.ico") {
		t.Fatalf("favicon candidate missing: %v", got.Candidates)
	}
	if !strings.HasPrefix(got.Candidates[len(got.Candidates)-1], "data:image/svg+xml") {
		t.Fatalf("initials must be last: %v", got.Candidates)
	}
	if got.Color == "" {
		t.Fatal("color must be present")
	}
}

func TestAdminIconCandidatesRequiresName(t *testing.T) {
	app, _ := newTestApp(t, defaultGroups())
	h := app.buildRouter()

	rr := doJSON(t, h, http.MethodGet, "/api/admin/icon-candidates", "", nil)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("got %d, want 400", rr.Code)
	}
}

func TestFaviconEndpointValidation(t *testing.T) {
	app, _ := newTestApp(t, defaultGroups())
	h := app.buildRouter()

	// Некорректная схема.
	rr := doJSON(t, h, http.MethodGet, "/api/favicon?url=ftp://x", "", nil)
	if rr.Code != http.StatusBadRequest {
		t.Errorf("ftp scheme: got %d, want 400", rr.Code)
	}
	// Cloud metadata заблокирован.
	rr = doJSON(t, h, http.MethodGet, "/api/favicon?url=http://169.254.169.254/", "", nil)
	if rr.Code != http.StatusForbidden {
		t.Errorf("metadata: got %d, want 403", rr.Code)
	}
}

func TestFaviconEndpointServesLocalIcon(t *testing.T) {
	// Локальный «сайт» с иконкой в <link>.
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<link rel="icon" href="/fav.svg" sizes="any">`))
		case "/fav.svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer site.Close()

	app, _ := newTestApp(t, defaultGroups())
	h := app.buildRouter()

	// redirect по умолчанию
	rr := doJSON(t, h, http.MethodGet, "/api/favicon?url="+site.URL, "", nil)
	if rr.Code != http.StatusFound {
		t.Fatalf("redirect: got %d, want 302", rr.Code)
	}
	if loc := rr.Header().Get("Location"); !strings.HasSuffix(loc, "/fav.svg") {
		t.Fatalf("location = %q", loc)
	}

	// proxy отдаёт байты
	rr = doJSON(t, h, http.MethodGet, "/api/favicon?url="+site.URL+"&mode=proxy", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("proxy: got %d, want 200 (%s)", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); !strings.Contains(ct, "image/svg") {
		t.Fatalf("content type = %q", ct)
	}
	if !strings.Contains(rr.Body.String(), "<svg") {
		t.Fatalf("unexpected body: %q", rr.Body.String())
	}
}

func TestServiceIconOrderPersisted(t *testing.T) {
	app, cfg := newTestApp(t, defaultGroups())
	h := app.buildRouter()

	body := `{"group_name":"Test","old_name":"Local","new_service":{"name":"Local","url":"http://127.0.0.1:1","icon_order":["favicon","initials"]}}`
	rr := doJSON(t, h, http.MethodPut, "/api/admin/service", body, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("update service: %d (%s)", rr.Code, rr.Body.String())
	}

	app2, err := NewApp()
	if err != nil {
		t.Fatalf("reload app: %v", err)
	}
	_ = app2
	t.Setenv("CONFIG_FILE", cfg)
	groups, err := loadGroups(cfg)
	if err != nil {
		t.Fatalf("load groups: %v", err)
	}
	if got := strings.Join(groups[0].Services[0].IconOrder, ","); got != "favicon,initials" {
		t.Fatalf("icon_order not persisted: %q", got)
	}
}
