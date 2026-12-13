package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"log/slog"
)

// ─── Favicon discovery ───

// faviconEntry — результат поиска иконки на сайте сервиса.
type faviconEntry struct {
	URL       string // абсолютный URL иконки; пусто = не найдено
	FetchedAt time.Time
}

// FaviconResolver ищет и кэширует иконки сайтов сервисов.
type FaviconResolver struct {
	cache    sync.Map // "scheme://host" -> *faviconEntry
	timeout  time.Duration
	maxBytes int64
	ttl      time.Duration
	negTTL   time.Duration
}

// newFaviconResolver создаёт резолвер с таймаутом и лимитом размера из env.
func newFaviconResolver() *FaviconResolver {
	timeout := 3 * time.Second
	if d, err := getPositiveDurationEnv("FAVICON_TIMEOUT", timeout); err == nil {
		timeout = d
	} else {
		slog.Warn("Invalid FAVICON_TIMEOUT, using default", "error", err)
	}
	maxBytes := int64(256 * 1024)
	if n, err := getPositiveIntEnv("FAVICON_MAX_BYTES", int(maxBytes)); err == nil {
		maxBytes = int64(n)
	} else {
		slog.Warn("Invalid FAVICON_MAX_BYTES, using default", "error", err)
	}
	return &FaviconResolver{
		timeout:  timeout,
		maxBytes: maxBytes,
		ttl:      24 * time.Hour,
		negTTL:   time.Hour,
	}
}

// setTTL обновляет TTL кэша (из настроек config.json).
func (f *FaviconResolver) setTTL(ttl time.Duration) {
	if ttl > 0 {
		f.ttl = ttl
	}
}

// lookup возвращает иконку сайта, используя кэш. Пустая строка означает
// «не найдено» (в т.ч. закэшированный отрицательный результат).
func (f *FaviconResolver) lookup(ctx context.Context, pageURL string, verifySSL bool) string {
	u, err := url.Parse(strings.TrimSpace(pageURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	key := u.Scheme + "://" + u.Host

	if v, ok := f.cache.Load(key); ok {
		e := v.(*faviconEntry)
		ttl := f.ttl
		if e.URL == "" {
			ttl = f.negTTL
		}
		if time.Since(e.FetchedAt) < ttl {
			return e.URL
		}
	}

	icon := f.discover(ctx, u, verifySSL)
	f.cache.Store(key, &faviconEntry{URL: icon, FetchedAt: time.Now()})
	return icon
}

// discover скачивает HTML страницы и ищет в нём иконку. При неудаче возвращает
// "<origin>/favicon.ico" как последнюю стандартную догадку, если он существует.
func (f *FaviconResolver) discover(ctx context.Context, pageURL *url.URL, verifySSL bool) string {
	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL.String(), nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "homedash-go/1.0")
	req.Header.Set("Accept", "text/html,application/xhtml+xml")

	client := getHTTPClient(verifySSL)
	resp, err := client.Do(req)
	if err != nil {
		slog.Debug("favicon: page fetch failed", "url", pageURL.String(), "error", err)
		return f.standardGuess(pageURL)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return f.standardGuess(pageURL)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, f.maxBytes))
	if err != nil && len(body) == 0 {
		return f.standardGuess(pageURL)
	}

	// База для относительных ссылок: <base href> или финальный URL после редиректов.
	base := resp.Request.URL
	if b := parseBaseHref(body); b != "" {
		if bu, err := base.Parse(b); err == nil {
			base = bu
		}
	}

	if icon := parseIconLinks(body, base); icon != "" {
		return icon
	}
	return f.standardGuess(pageURL)
}

// standardGuess возвращает <origin>/favicon.ico, если он доступен.
func (f *FaviconResolver) standardGuess(pageURL *url.URL) string {
	guess := &url.URL{Scheme: pageURL.Scheme, Host: pageURL.Host, Path: "/favicon.ico"}
	return guess.String()
}

// ─── HTML parsing ───

var (
	linkTagRe = regexp.MustCompile(`(?is)<link\b[^>]*>`)
	baseTagRe = regexp.MustCompile(`(?is)<base\b[^>]*>`)
	attrRe    = regexp.MustCompile(`(?is)([a-zA-Z-]+)\s*=\s*("([^"]*)"|'([^']*)'|([^\s"'>]+))`)
)

func parseBaseHref(body []byte) string {
	m := baseTagRe.Find(body)
	if m == nil {
		return ""
	}
	attrs := parseAttrs(m)
	return strings.TrimSpace(attrs["href"])
}

// parseAttrs извлекает атрибуты тега в нижнем регистре.
func parseAttrs(tag []byte) map[string]string {
	attrs := make(map[string]string)
	for _, m := range attrRe.FindAllSubmatch(tag, -1) {
		name := strings.ToLower(string(m[1]))
		val := ""
		switch {
		case len(m[3]) > 0:
			val = string(m[3])
		case len(m[4]) > 0:
			val = string(m[4])
		case len(m[5]) > 0:
			val = string(m[5])
		}
		attrs[name] = val
	}
	return attrs
}

// parseIconLinks выбирает лучшую иконку из <link rel="...icon..."> в HTML.
// Приоритет: apple-touch-icon → icon (с наибольшим sizes) → shortcut icon.
func parseIconLinks(body []byte, base *url.URL) string {
	type cand struct {
		href  string
		score int
	}

	var best *cand
	for _, tag := range linkTagRe.FindAll(body, -1) {
		attrs := parseAttrs(tag)
		rel := strings.ToLower(attrs["rel"])
		if !strings.Contains(rel, "icon") {
			continue
		}
		href := strings.TrimSpace(attrs["href"])
		if href == "" || strings.HasPrefix(href, "data:") {
			continue
		}

		// Оценка = «эффективный размер» + бонус за формат.
		// apple-touch-icon обычно 180×180 — считаем его крупным по умолчанию.
		sizes := attrs["sizes"]
		if strings.Contains(rel, "apple-touch-icon") && strings.TrimSpace(sizes) == "" {
			sizes = "180x180"
		}
		score := sizeWeight(sizes) + typeWeight(attrs["type"])
		if strings.Contains(rel, "apple-touch-icon") {
			score += 5
		}

		abs, err := base.Parse(href)
		if err != nil || (abs.Scheme != "http" && abs.Scheme != "https") {
			continue
		}
		if best == nil || score > best.score {
			best = &cand{href: abs.String(), score: score}
		}
	}
	if best == nil {
		return ""
	}
	return best.href
}

// sizeWeight оценивает атрибут sizes (например "32x32" или "any").
func sizeWeight(sizes string) int {
	s := strings.ToLower(strings.TrimSpace(sizes))
	if s == "" {
		return 0
	}
	if strings.Contains(s, "any") {
		return 60 // SVG обычно масштабируется идеально
	}
	max := 0
	for _, part := range strings.Fields(s) {
		dims := strings.SplitN(part, "x", 2)
		if n, err := strconv.Atoi(strings.TrimSpace(dims[0])); err == nil && n > max {
			max = n
		}
	}
	switch {
	case max >= 180:
		return 50
	case max >= 64:
		return 40
	case max >= 32:
		return 25
	case max > 0:
		return 10
	}
	return 0
}

// typeWeight предпочитает SVG и PNG.
func typeWeight(t string) int {
	t = strings.ToLower(strings.TrimSpace(t))
	switch {
	case strings.Contains(t, "svg"):
		return 12
	case strings.Contains(t, "png"):
		return 6
	case strings.Contains(t, "ico"):
		return 2
	}
	return 0
}

// ─── Security helpers ───

// isBlockedFaviconHost блокирует link-local (cloud metadata), multicast и
// unspecified-адреса. Приватные и loopback разрешены: это основной сценарий
// домашнего дашборда (локальные сервисы в LAN).
func isBlockedFaviconHost(host string) bool {
	host = strings.TrimSpace(host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return true
	}

	if ip := net.ParseIP(host); ip != nil {
		return isBlockedIP(ip)
	}

	// Доменное имя: проверим все резолвнутые адреса (защита от DNS-rebinding
	// на cloud metadata). При ошибке резолва не блокируем — соединение
	// просто не установится.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if isBlockedIP(a.IP) {
			return true
		}
	}
	return false
}

// isBlockedIP reports whether the address must not be fetched as a favicon.
// Блокируются link-local (cloud metadata 169.254.169.254), multicast и
// unspecified. Loopback и приватные LAN-адреса разрешены: домашний дашборд
// обычно проверяет локальные сервисы (127.0.0.1, 192.168.x.x).
func isBlockedIP(ip net.IP) bool {
	return ip.IsUnspecified() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() ||
		ip.IsInterfaceLocalMulticast()
}

// ─── HTTP endpoint ───

// ServeFavicon ищет иконку сайта сервиса. Параметры:
//
//	url      — URL сервиса (обязателен, только http/https)
//	insecure — "1", чтобы не проверять TLS-сертификат
//	mode     — переопределение режима: "redirect" или "proxy"
//	mode     — режим
func (app *App) ServeFavicon(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	target, err := url.Parse(raw)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		http.Error(w, "invalid url", http.StatusBadRequest)
		return
	}
	if isBlockedFaviconHost(target.Host) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}

	insecure := r.URL.Query().Get("insecure") == "1"
	verifySSL := !insecure

	settings := app.GetSettings()
	mode := settings.faviconModeOrDefault()
	if m := r.URL.Query().Get("mode"); m != "" {
		if m != FaviconModeRedirect && m != FaviconModeProxy {
			http.Error(w, "invalid mode", http.StatusBadRequest)
			return
		}
		mode = m
	}
	// favicon отключён глобально: считаем, что иконки нет.
	if !settings.faviconEnabled() && r.URL.Query().Get("force") != "1" {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	iconURL := app.favicons.lookup(r.Context(), target.String(), verifySSL)
	if iconURL == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// Иконка может быть на другом хосте (CDN) — проверим и его.
	if iu, err := url.Parse(iconURL); err == nil && isBlockedFaviconHost(iu.Host) {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if mode == FaviconModeProxy {
		app.proxyFavicon(w, r, iconURL, verifySSL)
		return
	}

	http.Redirect(w, r, iconURL, http.StatusFound)
}

// proxyFavicon скачивает иконку на сервере и отдаёт байты. Решает mixed-content
// (HTTPS-дашборд + HTTP-сайт) и обходит hotlink-защиту.
func (app *App) proxyFavicon(w http.ResponseWriter, r *http.Request, iconURL string, verifySSL bool) {
	ctx, cancel := context.WithTimeout(r.Context(), app.favicons.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, iconURL, nil)
	if err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	req.Header.Set("User-Agent", "homedash-go/1.0")
	req.Header.Set("Accept", "image/*")

	resp, err := getHTTPClient(verifySSL).Do(req)
	if err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	ct := strings.ToLower(strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0]))
	if !isImageContentType(ct) {
		slog.Debug("favicon: proxy refused non-image content", "url", iconURL, "content_type", ct)
		w.WriteHeader(http.StatusNoContent)
		return
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, app.favicons.maxBytes))
	if err != nil || len(body) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

var imageContentTypes = map[string]bool{
	"image/svg+xml": true, "image/png": true, "image/x-icon": true,
	"image/vnd.microsoft.icon": true, "image/jpeg": true, "image/gif": true,
	"image/webp": true, "image/avif": true,
}

func isImageContentType(ct string) bool {
	return imageContentTypes[ct]
}

// faviconExtensions — расширения, которые пытаемся использовать в быстрой
// догадке на клиенте (без обращения к серверу).
var faviconExtensions = []string{"/favicon.ico", "/favicon.png", "/favicon.svg", "/apple-touch-icon.png"}

// standardFaviconCandidates возвращает быстрые догадки <origin>/favicon.* для
// использования в клиентской цепочке onerror.
func standardFaviconCandidates(pageURL string) []string {
	u, err := url.Parse(strings.TrimSpace(pageURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil
	}
	origin := u.Scheme + "://" + u.Host
	out := make([]string, 0, len(faviconExtensions))
	for _, ext := range faviconExtensions {
		out = append(out, origin+ext)
	}
	return out
}

// dedupStrings удаляет дубликаты, сохраняя порядок.
func dedupStrings(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, s := range items {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
