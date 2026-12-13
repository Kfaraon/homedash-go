package main

import (
	"html/template"
	"strings"
	"time"
)

// ─── Types ───

// Service описывает один сервис для мониторинга
type Service struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	IP        string `json:"ip"`
	Icon      string `json:"icon,omitempty"`
	VerifySSL bool   `json:"verify_ssl"` // default: false (SSL verification disabled unless explicitly enabled)

	// IconOrder переопределяет глобальный порядок этапов подбора иконки именно
	// для этого сервиса. Если задан — глобальные настройки полностью
	// игнорируются. Пустое значение означает «как глобально».
	IconOrder []string `json:"icon_order,omitempty"`
}

// Group — логическая группа сервисов
type Group struct {
	Name     string    `json:"name"`
	Services []Service `json:"services"`
}

// Этапы конвейера подбора иконки.
const (
	IconStageCatalog  = "catalog"  // data/icons.json
	IconStageIconify  = "iconify"  // подбор по имени (selfhst/simple-icons/logos)
	IconStageFavicon  = "favicon"  // иконка с сайта сервиса
	IconStageInitials = "initials" // буквы из названия (всегда последний)
)

// iconStageKeys — допустимые ключи этапов в порядке по умолчанию.
var iconStageKeys = []string{IconStageCatalog, IconStageIconify, IconStageFavicon, IconStageInitials}

// Режимы отдачи иконки с сайта сервиса.
const (
	FaviconModeRedirect = "redirect" // 302 на найденную иконку
	FaviconModeProxy    = "proxy"    // сервер скачивает и отдаёт байты
)

// Settings — глобальные настройки приложения (config.json, ключ "settings").
type Settings struct {
	// IconOrder — порядок этапов подбора иконки. Пустой = порядок по умолчанию.
	IconOrder []string `json:"icon_order,omitempty"`
	// FaviconEnabled — включает этап favicon (поиск иконки на сайте сервиса).
	FaviconEnabled *bool `json:"favicon_enabled,omitempty"`
	// FaviconMode — "redirect" (по умолчанию) или "proxy".
	FaviconMode string `json:"favicon_mode,omitempty"`
	// FaviconCacheTTL — как долго кэшировать результат поиска иконки (строка
	// длительности, например "24h"). Пусто = значение по умолчанию.
	FaviconCacheTTL string `json:"favicon_cache_ttl,omitempty"`
}

// faviconEnabled возвращает значение с учётом дефолта (включено).
func (s Settings) faviconEnabled() bool {
	if s.FaviconEnabled == nil {
		return true
	}
	return *s.FaviconEnabled
}

// isEmpty reports whether no setting is set.
func (s Settings) isEmpty() bool {
	return len(s.IconOrder) == 0 && s.FaviconEnabled == nil &&
		strings.TrimSpace(s.FaviconMode) == "" && strings.TrimSpace(s.FaviconCacheTTL) == ""
}

// effectiveIconOrder возвращает порядок этапов с учётом дефолта.
func (s Settings) effectiveIconOrder() []string {
	return effectiveIconOrder(s.IconOrder)
}

// Status — результат проверки одного сервиса
type Status struct {
	Available bool  `json:"available"`
	HTTP      *bool `json:"http"`
	Ping      *bool `json:"ping"`
}

// AdminData — данные для шаблона админки
type AdminData struct {
	Groups     []Group
	GroupsJSON template.JS
}

// IPCache holds cached public IP with metadata
type IPCache struct {
	IP        string    `json:"ip"`
	Type      string    `json:"type"` // "ipv4" or "ipv6"
	Provider  string    `json:"provider"`
	FetchedAt time.Time `json:"fetched_at"`
}
