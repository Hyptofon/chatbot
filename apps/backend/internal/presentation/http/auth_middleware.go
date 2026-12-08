package http

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"university-chatbot/backend/internal/domain"
	"university-chatbot/backend/internal/infrastructure/auth"
)

type contextKey string

const (
	adminUserKey  contextKey = "admin_user"
	adminEmailKey contextKey = "admin_email"
)

// AdminAuthMiddleware creates a chi middleware that authenticates admin requests
// using a JWT issued via password login (Authorization: Bearer or admin_token cookie).
func AdminAuthMiddleware(jwtSvc *auth.JWTService) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var tokenStr string

			if authHeader := r.Header.Get("Authorization"); strings.HasPrefix(authHeader, "Bearer ") {
				tokenStr = strings.TrimPrefix(authHeader, "Bearer ")
			} else if cookie, err := r.Cookie("admin_token"); err == nil && cookie.Value != "" {
				tokenStr = cookie.Value
			}

			if tokenStr == "" {
				jsonError(w, "unauthorized", "Authentication required", http.StatusUnauthorized)
				return
			}

			claims, err := jwtSvc.ValidateToken(tokenStr)
			if err != nil {
				slog.Debug("JWT validation failed", "error", err)
				jsonError(w, "unauthorized", "Invalid or expired token", http.StatusUnauthorized)
				return
			}

			adminUser := &domain.AdminUser{
				ID:     1,
				Email:  claims.Email,
				Role:   domain.RoleSuperAdmin,
				Status: domain.AdminStatusActive,
			}

			ctx := context.WithValue(r.Context(), adminEmailKey, claims.Email)
			ctx = context.WithValue(ctx, adminUserKey, adminUser)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// AdminUserFromCtx extracts the AdminUser struct from request context.
func AdminUserFromCtx(ctx context.Context) *domain.AdminUser {
	if u, ok := ctx.Value(adminUserKey).(*domain.AdminUser); ok && u != nil {
		return u
	}
	return nil
}

// AdminEmailFromCtx extracts the admin identifier from the request context.
func AdminEmailFromCtx(ctx context.Context) string {
	email, _ := ctx.Value(adminEmailKey).(string)
	if email == "" {
		return "admin"
	}
	return email
}

type statusResponseWriter struct {
	http.ResponseWriter
	status int
}

func (sw *statusResponseWriter) WriteHeader(code int) {
	sw.status = code
	sw.ResponseWriter.WriteHeader(code)
}

func (sw *statusResponseWriter) Status() int {
	if sw.status == 0 {
		return http.StatusOK
	}
	return sw.status
}

// AuditMiddleware logs successful admin operations (status < 400) asynchronously.
func AuditMiddleware(auditRepo domain.AuditRepo) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			srw := &statusResponseWriter{ResponseWriter: w}
			next.ServeHTTP(srw, r)

			action := inferAction(r.Method, r.URL.Path)
			if action == "" {
				return
			}
			httpStatus := srw.Status()
			if httpStatus >= 400 {
				return
			}

			adminEmail := AdminEmailFromCtx(r.Context())
			urlPath := r.URL.Path
			ip := realIP(r)

			go func() {
				entry := domain.AuditEntry{
					AdminEmail: adminEmail,
					Action:     domain.AdminAction(action),
					Target:     urlPath,
					Details:    fmt.Sprintf("status=%d", httpStatus),
					IP:         ip,
				}
				if err := auditRepo.Record(context.Background(), entry); err != nil {
					slog.Error("Failed to record audit entry", "error", err)
				}
			}()
		})
	}
}

func inferAction(method, path string) string {
	switch {
	case method == "POST" && strings.Contains(path, "/upload"):
		return string(domain.ActionUploadDocument)
	case method == "DELETE" && strings.Contains(path, "/documents/"):
		return string(domain.ActionDeleteDocument)
	case method == "PATCH" && strings.Contains(path, "/rename"):
		return string(domain.ActionRenameDocument)
	case method == "POST" && strings.Contains(path, "/reindex-all"):
		return string(domain.ActionReindexAll)
	case method == "POST" && strings.Contains(path, "/reindex"):
		return string(domain.ActionReindexDocument)
	case method == "GET" && strings.Contains(path, "/export"):
		return string(domain.ActionExportCSV)
	case method == "GET" && strings.Contains(path, "/analytics"):
		return string(domain.ActionViewAnalytics)
	case method == "GET" && strings.Contains(path, "/audit"):
		return string(domain.ActionViewAuditLog)
	default:
		return ""
	}
}

type authErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func writeAuthError(w http.ResponseWriter, msg string, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(authErrorResponse{
		Error:   "auth_error",
		Message: msg,
	})
}
