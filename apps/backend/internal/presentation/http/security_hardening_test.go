package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"university-chatbot/backend/internal/infrastructure/auth"
	"university-chatbot/backend/internal/infrastructure/sqlite"
)

func TestSecurity_PasswordLoginSuccessAndFailure(t *testing.T) {
	f, err := os.CreateTemp("", "test-pw-*.db")
	if err != nil {
		t.Fatalf("failed to create temp file: %v", err)
	}
	dbPath := f.Name()
	f.Close()
	defer os.Remove(dbPath)

	db, err := sqlite.InitDB(dbPath)
	if err != nil {
		t.Fatalf("failed to init db: %v", err)
	}
	defer db.Close()

	jwtSvc := auth.NewJWTService("secret-key-that-is-at-least-32-bytes-long!")
	settingsRepo := sqlite.NewAdminSettingsRepo(db)

	h := NewAdminHandler(
		jwtSvc, "super-secret-password",
		nil, nil, nil, nil, nil, nil,
		settingsRepo, false, "/admin/auth/refresh",
	)

	// 1. Wrong password -> 401
	reqFail := httptest.NewRequest("POST", "/admin/auth/login", strings.NewReader(`{"password":"wrong"}`))
	reqFail.Header.Set("Content-Type", "application/json")
	rrFail := httptest.NewRecorder()
	h.HandleLogin(rrFail, reqFail)

	if rrFail.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for wrong password, got %d", rrFail.Code)
	}

	// 2. Empty password -> 401
	reqEmpty := httptest.NewRequest("POST", "/admin/auth/login", strings.NewReader(`{"password":""}`))
	reqEmpty.Header.Set("Content-Type", "application/json")
	rrEmpty := httptest.NewRecorder()
	h.HandleLogin(rrEmpty, reqEmpty)

	if rrEmpty.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for empty password, got %d", rrEmpty.Code)
	}

	// 3. Valid password -> 200 + JWT
	reqOk := httptest.NewRequest("POST", "/admin/auth/login", strings.NewReader(`{"password":"super-secret-password"}`))
	reqOk.Header.Set("Content-Type", "application/json")
	rrOk := httptest.NewRecorder()
	h.HandleLogin(rrOk, reqOk)

	if rrOk.Code != http.StatusOK {
		t.Fatalf("Expected 200 for valid password, got %d: %s", rrOk.Code, rrOk.Body.String())
	}

	var resp map[string]any
	if err := json.NewDecoder(rrOk.Body).Decode(&resp); err != nil {
		t.Fatalf("decode login response: %v", err)
	}
	token, _ := resp["token"].(string)
	if token == "" {
		t.Fatalf("Expected non-empty JWT token in login response")
	}

	// 4. Verify token passes AdminAuthMiddleware
	protected := AdminAuthMiddleware(jwtSvc)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	reqAuth := httptest.NewRequest("GET", "/admin/me", nil)
	reqAuth.Header.Set("Authorization", "Bearer "+token)
	rrAuth := httptest.NewRecorder()
	protected.ServeHTTP(rrAuth, reqAuth)

	if rrAuth.Code != http.StatusOK {
		t.Errorf("Expected 200 from protected route with valid JWT, got %d", rrAuth.Code)
	}
}

func TestSecurity_UnauthenticatedRejected(t *testing.T) {
	jwtSvc := auth.NewJWTService("secret-key-that-is-at-least-32-bytes-long!")

	handler := AdminAuthMiddleware(jwtSvc)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/admin/me", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 Unauthorized without JWT, got %d", rr.Code)
	}
}
