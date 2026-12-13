package main

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
)

// ─── Admin API: Settings ───

// apiIconCandidates returns icon candidates for the admin preview. It mirrors
// the home page chain so the preview matches what users will see.
func (app *App) apiIconCandidates(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name := strings.TrimSpace(q.Get("name"))
	if name == "" {
		http.Error(w, "name required", http.StatusBadRequest)
		return
	}

	var order []string
	if raw := strings.TrimSpace(q.Get("order")); raw != "" {
		order = strings.Split(raw, ",")
		if _, err := validateSettings(Settings{IconOrder: order}); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	} else {
		// «Как глобально»: используем сохранённый глобальный порядок.
		order = app.GetSettings().IconOrder
	}

	candidates := app.iconResolver.IconCandidates(IconRequest{
		Name:      name,
		Explicit:  strings.TrimSpace(q.Get("icon")),
		URL:       strings.TrimSpace(q.Get("url")),
		Order:     order,
		VerifySSL: q.Get("verify_ssl") == "1",
	})

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{
		"candidates": candidates,
		"color":      app.iconResolver.ResolveColor(name),
	}); err != nil {
		slog.Debug("Failed to encode icon candidates", "error", err)
	}
}

func (app *App) apiAdminSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		app.getSettings(w)
	case http.MethodPut:
		app.putSettings(w, r)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (app *App) getSettings(w http.ResponseWriter) {
	s := app.GetSettings()
	if len(s.IconOrder) == 0 {
		s.IconOrder = effectiveIconOrder(nil)
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{
		"settings":   s,
		"stages":     iconStageKeys,
		"defaults":   defaultIconOrder,
		"modes":      []string{FaviconModeRedirect, FaviconModeProxy},
		"favicon_on": s.faviconEnabled(),
	}); err != nil {
		slog.Debug("Failed to encode settings", "error", err)
	}
}

func (app *App) putSettings(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Settings Settings `json:"settings"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeAdminError(w, adminErr(http.StatusBadRequest, "Некорректный JSON: %v", err))
		return
	}

	if _, err := validateSettings(payload.Settings); err != nil {
		writeAdminError(w, adminErr(http.StatusBadRequest, "%v", err))
		return
	}

	if err := app.SaveSettings(payload.Settings); err != nil {
		writeAdminError(w, err)
		return
	}

	// Иконки могли измениться — сбрасываем кэш резолвера.
	app.iconResolver.ClearCache()

	saved := app.GetSettings()
	if len(saved.IconOrder) == 0 {
		saved.IconOrder = effectiveIconOrder(nil)
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{
		"success":  true,
		"message":  "Настройки сохранены",
		"settings": saved,
	}); err != nil {
		slog.Debug("Failed to encode settings response", "error", err)
	}
}
