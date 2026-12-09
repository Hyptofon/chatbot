package http

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"university-chatbot/backend/internal/domain"
	"university-chatbot/backend/internal/infrastructure/openrouter"
	"university-chatbot/backend/internal/infrastructure/postgres"
)

const (
	settingSelectionMode = "openrouter_selection_mode"
	settingActiveModel   = "openrouter_active_model"
	settingVisionModel   = "openrouter_vision_model"
)

// ModelsHandler exposes OpenRouter model catalog, capability metadata,
// active selection persistence, and live health probing endpoints.
type ModelsHandler struct {
	orClient          *openrouter.Client
	settingsRepo      *postgres.AdminSettingsRepo
	auditRepo         domain.AuditRepo
	onCacheInvalidate func()
}

// SetOnCacheInvalidate registers a callback invoked when active model settings change.
func (h *ModelsHandler) SetOnCacheInvalidate(fn func()) {
	h.onCacheInvalidate = fn
}

// NewModelsHandler constructs a ModelsHandler.
func NewModelsHandler(
	orClient *openrouter.Client,
	settingsRepo *postgres.AdminSettingsRepo,
	auditRepo domain.AuditRepo,
) *ModelsHandler {
	return &ModelsHandler{
		orClient:     orClient,
		settingsRepo: settingsRepo,
		auditRepo:    auditRepo,
	}
}

// LoadPersistedSelection restores saved OpenRouter model selection from PostgreSQL on startup.
func LoadPersistedSelection(ctx context.Context, settingsRepo *postgres.AdminSettingsRepo, orClient *openrouter.Client) {
	if settingsRepo == nil || orClient == nil {
		return
	}
	modeStr, _ := settingsRepo.Get(ctx, settingSelectionMode)
	activeID, _ := settingsRepo.Get(ctx, settingActiveModel)

	mode := openrouter.SelectionModeAutoFree
	if modeStr == string(openrouter.SelectionModeExplicit) {
		mode = openrouter.SelectionModeExplicit
	}
	if modeStr != "" || activeID != "" {
		orClient.SetSelectionConfig(mode, activeID, "")
		slog.Info("Restored OpenRouter model selection",
			"mode", mode,
			"active_model", activeID,
		)
	}
}

// ModelsResponse is returned by GET /api/v1/models, GET /admin/models, and PUT /admin/models/selection.
type ModelsResponse struct {
	SelectionMode         openrouter.SelectionMode `json:"selection_mode"`
	ActiveModelID         string                   `json:"active_model_id"`
	ResolvedActiveModelID string                   `json:"resolved_active_model_id"`
	ActiveModel           *openrouter.ModelInfo    `json:"active_model,omitempty"`
	VisionModelID         string                   `json:"vision_model_id"`
	VisionModel           *openrouter.ModelInfo    `json:"vision_model,omitempty"`
	LastFetchedAt         int64                    `json:"last_fetched_at"`
	Source                string                   `json:"source"`
	Models                []openrouter.ModelInfo   `json:"models"`
}

func (h *ModelsHandler) buildResponse(ctx context.Context, forceRefresh bool) ModelsResponse {
	reg := h.orClient.Registry()
	cat, err := reg.GetModels(ctx, forceRefresh)
	if err != nil {
		slog.Warn("OpenRouter catalog fetch issue", "error", err, "source", cat.Source)
	}

	mode, configuredActive, configuredVision := h.orClient.GetSelectionConfig()

	resolvedID := configuredActive
	if mode == openrouter.SelectionModeAutoFree {
		if resolved, rErr := reg.ResolveModel(ctx, openrouter.SelectionModeAutoFree, "", false); rErr == nil && resolved != nil {
			resolvedID = resolved.ID
		}
	}

	var activeInfo *openrouter.ModelInfo
	if resolvedID != "" {
		activeInfo = reg.InspectConfiguredModel(ctx, resolvedID)
	}

	var visionInfo *openrouter.ModelInfo
	if configuredVision != "" {
		visionInfo = reg.InspectConfiguredModel(ctx, configuredVision)
	}

	return ModelsResponse{
		SelectionMode:         mode,
		ActiveModelID:         configuredActive,
		ResolvedActiveModelID: resolvedID,
		ActiveModel:           activeInfo,
		VisionModelID:         configuredVision,
		VisionModel:           visionInfo,
		LastFetchedAt:         cat.LastFetchedAt,
		Source:                cat.Source,
		Models:                cat.Models,
	}
}

// HandlePublicListModels serves read-only model metadata + live health for the Chat UI.
// GET /api/v1/models
func (h *ModelsHandler) HandlePublicListModels(w http.ResponseWriter, r *http.Request) {
	resp := h.buildResponse(r.Context(), false)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// HandleAdminListModels returns the full OpenRouter catalog, optionally force-refreshing (?refresh=true).
// GET /admin/models
func (h *ModelsHandler) HandleAdminListModels(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("refresh")))
	force := q == "true" || q == "1"
	resp := h.buildResponse(r.Context(), force)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// HandleAdminSetSelection updates active selection mode, chat model, and/or vision model in PostgreSQL.
// PUT /admin/models/selection
func (h *ModelsHandler) HandleAdminSetSelection(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SelectionMode string `json:"selection_mode"`
		ActiveModelID string `json:"active_model_id"`
		VisionModelID string `json:"vision_model_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid_request", "Invalid JSON body", http.StatusBadRequest)
		return
	}

	curMode, curActive, curVision := h.orClient.GetSelectionConfig()

	nextMode := curMode
	switch strings.TrimSpace(req.SelectionMode) {
	case "":
	case string(openrouter.SelectionModeAutoFree):
		nextMode = openrouter.SelectionModeAutoFree
	case string(openrouter.SelectionModeExplicit):
		nextMode = openrouter.SelectionModeExplicit
	default:
		jsonError(w, "validation_error", "selection_mode must be 'auto_free' or 'explicit'", http.StatusBadRequest)
		return
	}

	nextActive := strings.TrimSpace(req.ActiveModelID)
	if nextActive == "" {
		nextActive = curActive
	}
	nextVision := strings.TrimSpace(req.VisionModelID)
	if nextVision == "" {
		nextVision = curVision
	}

	reg := h.orClient.Registry()
	if nextMode == openrouter.SelectionModeExplicit && nextActive != "" {
		if info, found := reg.FindModel(r.Context(), nextActive); found {
			if info.IsBatchOnly {
				jsonError(w, "model_incompatible", "Batch-only модель не підтримує інтерактивний чат.", http.StatusBadRequest)
				return
			}
		}
	}

	if req.VisionModelID != "" && nextVision != "" {
		if info, found := reg.FindModel(r.Context(), nextVision); found && !info.SupportsVision {
			jsonError(w, "model_incompatible", "Обрана модель не підтримує аналіз зображень (Vision).", http.StatusBadRequest)
			return
		}
	}

	if h.settingsRepo != nil {
		if err := h.settingsRepo.Set(r.Context(), settingSelectionMode, string(nextMode)); err != nil {
			jsonError(w, "db_error", "Failed to save selection_mode", http.StatusInternalServerError)
			return
		}
		if nextActive != "" {
			if err := h.settingsRepo.Set(r.Context(), settingActiveModel, nextActive); err != nil {
				jsonError(w, "db_error", "Failed to save active_model_id", http.StatusInternalServerError)
				return
			}
		}
		if nextVision != "" {
			if err := h.settingsRepo.Set(r.Context(), settingVisionModel, nextVision); err != nil {
				jsonError(w, "db_error", "Failed to save vision_model_id", http.StatusInternalServerError)
				return
			}
		}
	}

	h.orClient.SetSelectionConfig(nextMode, nextActive, nextVision)
	if h.onCacheInvalidate != nil {
		h.onCacheInvalidate()
	}

	if h.auditRepo != nil {
		_ = h.auditRepo.Record(r.Context(), domain.AuditEntry{
			AdminEmail: AdminEmailFromCtx(r.Context()),
			Action:     domain.ActionUpdateModels,
			Target:     nextActive,
			Details:    "mode=" + string(nextMode) + ", vision=" + nextVision,
			IP:         realIP(r),
		})
	}

	resp := h.buildResponse(r.Context(), false)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// HandleAdminProbeModel sends a minimal request to OpenRouter to verify whether a model is active right now.
// POST /admin/models/probe
func (h *ModelsHandler) HandleAdminProbeModel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ModelID string `json:"model_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid_request", "Invalid JSON body", http.StatusBadRequest)
		return
	}
	modelID := strings.TrimSpace(req.ModelID)
	if modelID == "" {
		jsonError(w, "validation_error", "model_id is required", http.StatusBadRequest)
		return
	}

	info := h.orClient.ProbeModel(r.Context(), modelID)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"model": info,
	})
}
