package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestNormalizeIconOrder(t *testing.T) {
	tests := []struct {
		in   []string
		want string
	}{
		{nil, ""},
		{[]string{}, ""},
		{[]string{"catalog"}, "catalog,initials"},
		{[]string{"favicon", "catalog"}, "favicon,catalog,initials"},
		// initials принудительно последний, дубликаты убраны.
		{[]string{"initials", "catalog", "catalog"}, "catalog,initials"},
		// неизвестные этапы отбрасываются.
		{[]string{"bogus", "iconify"}, "iconify,initials"},
		// регистр и пробелы нормализуются.
		{[]string{" Catalog ", "ICONIFY"}, "catalog,iconify,initials"},
	}
	for _, tc := range tests {
		got := strings.Join(normalizeIconOrder(tc.in), ",")
		if got != tc.want {
			t.Errorf("normalizeIconOrder(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestEffectiveIconOrderDefault(t *testing.T) {
	got := strings.Join(effectiveIconOrder(nil), ",")
	want := "catalog,iconify,favicon,initials"
	if got != want {
		t.Fatalf("default order = %q, want %q", got, want)
	}
}

func TestValidateSettings(t *testing.T) {
	if _, err := validateSettings(Settings{IconOrder: []string{"nope"}}); err == nil {
		t.Error("unknown stage must be rejected")
	}
	if _, err := validateSettings(Settings{FaviconMode: "weird"}); err == nil {
		t.Error("unknown favicon mode must be rejected")
	}
	if _, err := validateSettings(Settings{FaviconCacheTTL: "12"}); err == nil {
		t.Error("invalid duration must be rejected")
	}
	if _, err := validateSettings(Settings{FaviconCacheTTL: "-1h"}); err == nil {
		t.Error("negative duration must be rejected")
	}
	ok, err := validateSettings(Settings{IconOrder: []string{"favicon"}, FaviconMode: "PROXY", FaviconCacheTTL: "30m"})
	if err != nil {
		t.Fatalf("valid settings rejected: %v", err)
	}
	if ok.FaviconMode != FaviconModeProxy {
		t.Errorf("mode not normalized: %q", ok.FaviconMode)
	}
	if strings.Join(ok.IconOrder, ",") != "favicon,initials" {
		t.Errorf("order not normalized: %v", ok.IconOrder)
	}
}

func TestParseIconLinks(t *testing.T) {
	base, _ := url.Parse("https://example.com/app/page")

	tests := []struct {
		name string
		html string
		want string
	}{
		{
			"apple-touch-icon wins",
			`<head><link rel="icon" href="/favicon-32.png" sizes="32x32"><link rel="apple-touch-icon" href="/apple.png"></head>`,
			"https://example.com/apple.png",
		},
		{
			"largest size preferred",
			`<link rel="icon" href="/small.png" sizes="16x16"><link rel="icon" href="/big.png" sizes="192x192">`,
			"https://example.com/big.png",
		},
		{
			"svg any preferred",
			`<link rel="icon" href="/favicon.ico"><link rel="icon" type="image/svg+xml" href="/icon.svg" sizes="any">`,
			"https://example.com/icon.svg",
		},
		{
			"relative path resolved",
			`<link rel="shortcut icon" href="assets/fav.ico">`,
			"https://example.com/app/assets/fav.ico",
		},
		{
			"data uri ignored",
			`<link rel="icon" href="data:image/png;base64,AAAA">`,
			"",
		},
		{
			"no icon link",
			`<head><title>x</title></head>`,
			"",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseIconLinks([]byte(tc.html), base)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseBaseHref(t *testing.T) {
	got := parseBaseHref([]byte(`<head><base href="/deep/"></head>`))
	if got != "/deep/" {
		t.Fatalf("base = %q", got)
	}
	if parseBaseHref([]byte("<head></head>")) != "" {
		t.Fatal("expected empty base")
	}
}

func TestFaviconDiscoverPrefersLink(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<head><link rel="icon" href="/assets/icon.svg" sizes="any"></head>`))
	}))
	defer srv.Close()

	initHTTPTransports()
	f := newFaviconResolver()
	got := f.lookup(context.Background(), srv.URL, false)
	want := srv.URL + "/assets/icon.svg"
	if got != want {
		t.Fatalf("lookup = %q, want %q", got, want)
	}
}

func TestFaviconDiscoverFallbackGuess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<head><title>no icons here</title></head>`))
	}))
	defer srv.Close()

	initHTTPTransports()
	f := newFaviconResolver()
	got := f.lookup(context.Background(), srv.URL, false)
	if want := srv.URL + "/favicon.ico"; got != want {
		t.Fatalf("fallback = %q, want %q", got, want)
	}
}

func TestFaviconCache(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<link rel="icon" href="/i.png">`))
	}))
	defer srv.Close()

	initHTTPTransports()
	f := newFaviconResolver()
	f.setTTL(time.Hour)
	_ = f.lookup(context.Background(), srv.URL, false)
	_ = f.lookup(context.Background(), srv.URL, false)
	if hits != 1 {
		t.Fatalf("expected a single fetch thanks to cache, got %d", hits)
	}
}

func TestFaviconInvalidURL(t *testing.T) {
	initHTTPTransports()
	f := newFaviconResolver()
	for _, u := range []string{"", "ftp://x", "not a url", "javascript:alert(1)"} {
		if got := f.lookup(context.Background(), u, false); got != "" {
			t.Errorf("lookup(%q) = %q, want empty", u, got)
		}
	}
}

func TestIsBlockedFaviconHost(t *testing.T) {
	// Блокируем: cloud metadata (link-local), multicast, unspecified.
	blocked := []string{"169.254.169.254", "169.254.1.1", "fe80::1", "0.0.0.0", "224.0.0.1", "ff02::1"}
	for _, h := range blocked {
		if !isBlockedFaviconHost(h) {
			t.Errorf("%s must be blocked", h)
		}
	}
	// Разрешаем локальные сервисы дашборда и публичные адреса.
	allowed := []string{"127.0.0.1:8080", "::1", "192.168.1.10", "10.0.0.5", "172.16.0.1", "8.8.8.8", "example.com"}
	for _, h := range allowed {
		if isBlockedFaviconHost(h) {
			t.Errorf("%s must be allowed", h)
		}
	}
}

func TestStandardFaviconCandidates(t *testing.T) {
	got := standardFaviconCandidates("https://example.com/app?x=1")
	if len(got) == 0 || got[0] != "https://example.com/favicon.ico" {
		t.Fatalf("unexpected candidates: %v", got)
	}
	if standardFaviconCandidates("ftp://x") != nil {
		t.Fatal("non-http must yield no candidates")
	}
}
