package auth

import (
	"crypto/subtle"
	"net/http"
)

const (
	// CSRFCookieName stores the CSRF token cookie (readable by client JS/HTMX for hx-headers).
	CSRFCookieName = "trudesk_csrf"
	// CSRFHeaderName is the expected header on HTMX/fetch state-changing requests.
	CSRFHeaderName = "X-CSRF-Token"
	// CSRFFormField is the expected form field on standard HTML POST forms.
	CSRFFormField = "_csrf"
)

// CSRFMiddleware enforces double-submit cookie CSRF protection on state-changing HTTP methods
// (POST, PUT, PATCH, DELETE). Tokens are accepted from X-CSRF-Token header or _csrf form field.
func CSRFMiddleware(secure bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cookie, err := r.Cookie(CSRFCookieName)
			csrfToken := ""
			if err == nil && cookie.Value != "" {
				csrfToken = cookie.Value
			}

			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
				if csrfToken == "" {
					token, genErr := generateOpaqueToken(32)
					if genErr == nil {
						http.SetCookie(w, &http.Cookie{
							Name:     CSRFCookieName,
							Value:    token,
							Path:     "/",
							HttpOnly: false, // Required so HTMX/Alpine can echo it in X-CSRF-Token
							Secure:   secure,
							SameSite: http.SameSiteLaxMode,
						})
					}
				}
				next.ServeHTTP(w, r)
				return
			}

			if csrfToken == "" {
				http.Error(w, "CSRF token missing", http.StatusForbidden)
				return
			}

			provided := r.Header.Get(CSRFHeaderName)
			if provided == "" {
				provided = r.FormValue(CSRFFormField)
			}

			if provided == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(csrfToken)) != 1 {
				http.Error(w, "CSRF token invalid", http.StatusForbidden)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
