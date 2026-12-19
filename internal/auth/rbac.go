package auth

import (
	"context"
	"net/http"
	"slices"
	"strings"
)

type contextKey string

const userContextKey contextKey = "authenticated_user"

// WithUser attaches an AuthenticatedUser to the request context.
func WithUser(ctx context.Context, user AuthenticatedUser) context.Context {
	return context.WithValue(ctx, userContextKey, user)
}

// UserFromContext retrieves the AuthenticatedUser from context, if present.
func UserFromContext(ctx context.Context) (AuthenticatedUser, bool) {
	u, ok := ctx.Value(userContextKey).(AuthenticatedUser)
	return u, ok
}

// RequireAuth validates the session cookie against PostgreSQL and attaches the user to context.
// Missing, expired, or deactivated user sessions receive 401 Unauthorized.
func RequireAuth(sessions *SessionStore) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cookie, err := r.Cookie(SessionCookieName)
			if err != nil || cookie.Value == "" {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}

			user, err := sessions.Resolve(r.Context(), cookie.Value)
			if err != nil {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}

			next.ServeHTTP(w, r.WithContext(WithUser(r.Context(), user)))
		})
	}
}

// RequireRole allows only users whose normalized role matches one of allowedRoles.
// Unauthorized roles receive 403 Forbidden.
func RequireRole(allowedRoles ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, ok := UserFromContext(r.Context())
			if !ok {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}

			if !slices.Contains(allowedRoles, strings.ToLower(user.RoleNormalized)) {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// RequireAdmin allows only Admin users.
func RequireAdmin() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, ok := UserFromContext(r.Context())
			if !ok {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			if !user.IsAdmin {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireStaff allows Admin, Supervisor, or Support Agent accounts (blocks Customer accounts).
func RequireStaff() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, ok := UserFromContext(r.Context())
			if !ok {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			if !user.IsAdmin && !user.IsAgent {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// CanAccessTicket enforces strict Customer Isolation (UAT-04) and department-level staff scoping:
//   - Admin / Supervisor: full access.
//   - Support Agent: access if owner, assignee, or member of the ticket's department team.
//   - Customer: strictly own tickets only.
func CanAccessTicket(user AuthenticatedUser, ticketOwnerID, ticketAssigneeID string, inDepartmentTeam bool) bool {
	if !user.IsActive {
		return false
	}
	if user.IsAdmin || strings.EqualFold(user.RoleNormalized, "supervisor") {
		return true
	}
	if user.IsAgent {
		return user.ID == ticketOwnerID || (ticketAssigneeID != "" && user.ID == ticketAssigneeID) || inDepartmentTeam
	}
	// Customer role: strict isolation
	return user.ID == ticketOwnerID
}
