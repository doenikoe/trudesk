package i18n

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed locales/*.json
var defaultLocalesFS embed.FS

const (
	// DefaultLocale is the MVP fallback language.
	DefaultLocale = "en"
	// LocaleCookieName stores the visitor's selected locale.
	LocaleCookieName = "trudesk_locale"
)

type contextKey string

const localeContextKey contextKey = "request_locale"

// Catalog holds embedded translation maps keyed by normalized locale code (e.g. "en").
type Catalog struct {
	messages map[string]map[string]string
	fallback string
}

// LoadDefault loads all embedded locale JSON files from internal/i18n/locales.
// Adding a new language later only requires dropping a new JSON file (e.g. locales/id.json).
func LoadDefault() (*Catalog, error) {
	return LoadFromFS(defaultLocalesFS, "locales", DefaultLocale)
}

// LoadFromFS loads translation catalogs from any embed.FS directory.
func LoadFromFS(fsys embed.FS, dir, fallback string) (*Catalog, error) {
	entries, err := fsys.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read locales dir %q: %w", dir, err)
	}

	msgs := make(map[string]map[string]string)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		code := normalizeLocale(strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name())))
		raw, err := fsys.ReadFile(dir + "/" + entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read locale file %q: %w", entry.Name(), err)
		}
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("parse locale file %q: %w", entry.Name(), err)
		}
		if len(m) > 0 {
			msgs[code] = m
		}
	}

	fb := normalizeLocale(fallback)
	if fb == "" {
		fb = DefaultLocale
	}
	return &Catalog{messages: msgs, fallback: fb}, nil
}

// AvailableLocales returns sorted locale codes that have non-empty catalogs loaded.
// Unpopulated locales are automatically hidden from the language switcher.
func (c *Catalog) AvailableLocales() []string {
	if c == nil {
		return []string{DefaultLocale}
	}
	out := make([]string, 0, len(c.messages))
	for k := range c.messages {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// HasLocale reports whether locale exists in the loaded catalog.
func (c *Catalog) HasLocale(locale string) bool {
	if c == nil {
		return false
	}
	_, ok := c.messages[normalizeLocale(locale)]
	return ok
}

// T translates key for locale, falling back to the default locale and finally returning key.
func (c *Catalog) T(locale, key string, args ...any) string {
	if c == nil {
		return formatOrRaw(key, args...)
	}
	norm := normalizeLocale(locale)
	if m, ok := c.messages[norm]; ok {
		if val, found := m[key]; found {
			return formatOrRaw(val, args...)
		}
	}
	if m, ok := c.messages[c.fallback]; ok {
		if val, found := m[key]; found {
			return formatOrRaw(val, args...)
		}
	}
	return formatOrRaw(key, args...)
}

// WithLocale stores the resolved locale in ctx.
func WithLocale(ctx context.Context, locale string) context.Context {
	return context.WithValue(ctx, localeContextKey, normalizeLocale(locale))
}

// LocaleFromContext retrieves the resolved locale from ctx, defaulting to "en".
func LocaleFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(localeContextKey).(string); ok && v != "" {
		return v
	}
	return DefaultLocale
}

// Translate translates key using the locale stored in ctx.
func (c *Catalog) Translate(ctx context.Context, key string, args ...any) string {
	return c.T(LocaleFromContext(ctx), key, args...)
}

// ResolveLocale determines the effective locale in order:
// userPreference -> cookieLocale -> acceptLanguage header -> systemDefault ("en").
// Only locales present in the loaded catalog are returned.
func (c *Catalog) ResolveLocale(userPref, cookieLocale, acceptLang, systemDefault string) string {
	candidates := []string{
		userPref,
		cookieLocale,
		parseAcceptLanguage(acceptLang),
		systemDefault,
		c.fallback,
	}
	for _, cand := range candidates {
		norm := normalizeLocale(cand)
		if norm != "" && c.HasLocale(norm) {
			return norm
		}
	}
	return c.fallback
}

// Middleware resolves the request locale and attaches it to the request context.
func (c *Catalog) Middleware(systemDefault string, userLocaleFn func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			userPref := ""
			if userLocaleFn != nil {
				userPref = userLocaleFn(r)
			}
			cookieLocale := ""
			if ck, err := r.Cookie(LocaleCookieName); err == nil {
				cookieLocale = ck.Value
			}
			resolved := c.ResolveLocale(userPref, cookieLocale, r.Header.Get("Accept-Language"), systemDefault)
			next.ServeHTTP(w, r.WithContext(WithLocale(r.Context(), resolved)))
		})
	}
}

func normalizeLocale(code string) string {
	s := strings.ToLower(strings.TrimSpace(code))
	if idx := strings.IndexAny(s, "-_"); idx > 0 {
		s = s[:idx]
	}
	return s
}

func parseAcceptLanguage(header string) string {
	if strings.TrimSpace(header) == "" {
		return ""
	}
	first := strings.Split(header, ",")[0]
	if idx := strings.Index(first, ";"); idx >= 0 {
		first = first[:idx]
	}
	return normalizeLocale(first)
}

func formatOrRaw(tmpl string, args ...any) string {
	if len(args) == 0 {
		return tmpl
	}
	return fmt.Sprintf(tmpl, args...)
}
