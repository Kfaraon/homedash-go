package main

import (
	"fmt"
	"strings"
	"time"
)

// defaultIconOrder — порядок этапов подбора иконки по умолчанию:
// каталог → iconify → favicon → инициалы. favicon идёт после «библиотеки»
// (каталог + iconify), как и задумано.
var defaultIconOrder = []string{IconStageCatalog, IconStageIconify, IconStageFavicon, IconStageInitials}

// validIconStage reports whether key is a known stage.
func validIconStage(key string) bool {
	for _, k := range iconStageKeys {
		if k == key {
			return true
		}
	}
	return false
}

// normalizeIconOrder приводит порядок к каноническому виду: оставляет только
// известные этапы, убирает дубликаты, гарантирует наличие "initials" последним.
// Пустой результат означает «не задано» — вызывающий использует дефолт.
func normalizeIconOrder(order []string) []string {
	if len(order) == 0 {
		return nil
	}

	seen := make(map[string]bool, len(order))
	out := make([]string, 0, len(order))
	for _, raw := range order {
		k := strings.ToLower(strings.TrimSpace(raw))
		if k == "" || !validIconStage(k) || seen[k] {
			continue
		}
		// initials всегда последний — добавим его отдельно в конце.
		if k == IconStageInitials {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	out = append(out, IconStageInitials)
	return out
}

// effectiveIconOrder возвращает рабочий порядок: нормализованный пользовательский
// или дефолтный, если пользовательский пуст.
func effectiveIconOrder(order []string) []string {
	if n := normalizeIconOrder(order); len(n) > 0 {
		return n
	}
	return append([]string(nil), defaultIconOrder...)
}

// validateSettings проверяет настройки и возвращает нормализованную копию.
func validateSettings(s Settings) (Settings, error) {
	out := s

	if len(s.IconOrder) > 0 {
		for _, raw := range s.IconOrder {
			k := strings.ToLower(strings.TrimSpace(raw))
			if k == "" {
				continue
			}
			if !validIconStage(k) {
				return Settings{}, fmt.Errorf("неизвестный этап подбора иконки: %q (допустимо: %s)",
					raw, strings.Join(iconStageKeys, ", "))
			}
		}
		out.IconOrder = normalizeIconOrder(s.IconOrder)
	}

	if s.FaviconMode != "" {
		m := strings.ToLower(strings.TrimSpace(s.FaviconMode))
		if m != FaviconModeRedirect && m != FaviconModeProxy {
			return Settings{}, fmt.Errorf("неверный favicon_mode: %q (допустимо: %s, %s)",
				s.FaviconMode, FaviconModeRedirect, FaviconModeProxy)
		}
		out.FaviconMode = m
	}

	if s.FaviconCacheTTL != "" {
		d, err := time.ParseDuration(strings.TrimSpace(s.FaviconCacheTTL))
		if err != nil {
			return Settings{}, fmt.Errorf("неверный favicon_cache_ttl: %w", err)
		}
		if d <= 0 {
			return Settings{}, fmt.Errorf("favicon_cache_ttl должен быть положительным")
		}
		out.FaviconCacheTTL = d.String()
	}

	return out, nil
}

// faviconModeOrDefault возвращает режим отдачи favicon.
func (s Settings) faviconModeOrDefault() string {
	if strings.TrimSpace(s.FaviconMode) == "" {
		return FaviconModeRedirect
	}
	return s.FaviconMode
}

// faviconCacheTTLOrDefault возвращает TTL кэша favicon.
func (s Settings) faviconCacheTTLOrDefault(def time.Duration) time.Duration {
	if strings.TrimSpace(s.FaviconCacheTTL) == "" {
		return def
	}
	d, err := time.ParseDuration(s.FaviconCacheTTL)
	if err != nil || d <= 0 {
		return def
	}
	return d
}
