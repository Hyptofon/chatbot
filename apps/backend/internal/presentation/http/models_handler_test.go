package http

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"university-chatbot/backend/internal/infrastructure/openrouter"
)

func newTestModelsHandler(t *testing.T) (*ModelsHandler, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/models" {
			_, _ = w.Write([]byte(`{
				"data": [
					{
						"id": "openai/gpt-oss-120b:free",
						"name": "GPT-OSS 120B (Free)",
						"context_length": 131072,
						"pricing": {"prompt": "0", "completion": "0"},
						"architecture": {"input_modalities": ["text"], "output_modalities": ["text"]}
					},
					{
						"id": "google/gemini-2.0-flash-exp:free",
						"name": "Gemini 2.0 Flash Vision (Free)",
						"context_length": 1000000,
						"pricing": {"prompt": "0", "completion": "0"},
						"architecture": {"input_modalities": ["text", "image"], "output_modalities": ["text"]}
					},
					{
						"id": "vendor/model:batch",
						"name": "Batch Only Model",
						"context_length": 32768,
						"pricing": {"prompt": "0", "completion": "0"},
						"architecture": {"input_modalities": ["text"], "output_modalities": ["text"]}
					}
				]
			}`))
			return
		}
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model == "retired/dead-model" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":404,"message":"Model not found"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))

	client := openrouter.NewClient("sk-test")
	client.SetEndpointsForTest(srv.URL+"/models", srv.URL+"/chat")
	return NewModelsHandler(client, nil, nil), srv
}

func TestModelsHandlerListAndSelectionValidation(t *testing.T) {
	h, srv := newTestModelsHandler(t)
	defer srv.Close()

	// 1. Public list returns live models with capabilities
	req := httptest.NewRequest(http.MethodGet, "/api/v1/models", nil)
	rec := httptest.NewRecorder()
	h.HandlePublicListModels(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var listResp ModelsResponse
	if err := json.NewDecoder(rec.Body).Decode(&listResp); err != nil {
		t.Fatalf("decode listResp: %v", err)
	}
	if listResp.Source != "api" || len(listResp.Models) != 3 {
		t.Fatalf("expected 3 models from api, got source=%s len=%d", listResp.Source, len(listResp.Models))
	}

	// 2. Reject setting batch-only model as explicit chat model
	batchPayload, _ := json.Marshal(map[string]string{
		"selection_mode":  "explicit",
		"active_model_id": "vendor/model:batch",
	})
	reqBatch := httptest.NewRequest(http.MethodPut, "/admin/models/selection", bytes.NewReader(batchPayload))
	recBatch := httptest.NewRecorder()
	h.HandleAdminSetSelection(recBatch, reqBatch)
	if recBatch.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for batch-only model, got %d", recBatch.Code)
	}

	// 3. Reject setting non-vision model as vision_model_id
	nonVisPayload, _ := json.Marshal(map[string]string{
		"selection_mode":  "explicit",
		"active_model_id": "openai/gpt-oss-120b:free",
		"vision_model_id": "openai/gpt-oss-120b:free",
	})
	reqNonVis := httptest.NewRequest(http.MethodPut, "/admin/models/selection", bytes.NewReader(nonVisPayload))
	recNonVis := httptest.NewRecorder()
	h.HandleAdminSetSelection(recNonVis, reqNonVis)
	if recNonVis.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-vision model assigned as vision, got %d", recNonVis.Code)
	}

	// 4. Accept valid vision-capable explicit selection
	okPayload, _ := json.Marshal(map[string]string{
		"selection_mode":  "explicit",
		"active_model_id": "google/gemini-2.0-flash-exp:free",
		"vision_model_id": "google/gemini-2.0-flash-exp:free",
	})
	reqOK := httptest.NewRequest(http.MethodPut, "/admin/models/selection", bytes.NewReader(okPayload))
	recOK := httptest.NewRecorder()
	h.HandleAdminSetSelection(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid selection, got %d: %s", recOK.Code, recOK.Body.String())
	}
	var updated ModelsResponse
	if err := json.NewDecoder(recOK.Body).Decode(&updated); err != nil {
		t.Fatalf("decode updated: %v", err)
	}
	if updated.SelectionMode != openrouter.SelectionModeExplicit || updated.ActiveModelID != "google/gemini-2.0-flash-exp:free" {
		t.Fatalf("unexpected updated selection: %+v", updated)
	}
	if updated.ActiveModel == nil || !updated.ActiveModel.SupportsVision {
		t.Fatalf("expected ActiveModel with SupportsVision=true, got %+v", updated.ActiveModel)
	}
}

func TestModelsHandlerProbeLiveAndRemoved(t *testing.T) {
	h, srv := newTestModelsHandler(t)
	defer srv.Close()

	// Probe healthy model
	okBody, _ := json.Marshal(map[string]string{"model_id": "google/gemini-2.0-flash-exp:free"})
	req := httptest.NewRequest(http.MethodPost, "/admin/models/probe", bytes.NewReader(okBody))
	rec := httptest.NewRecorder()
	h.HandleAdminProbeModel(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var probeResp struct {
		Model *openrouter.ModelInfo `json:"model"`
	}
	_ = json.NewDecoder(rec.Body).Decode(&probeResp)
	if probeResp.Model == nil || probeResp.Model.AvailabilityState != openrouter.AvailabilityAvailable {
		t.Fatalf("expected available after probe, got %+v", probeResp.Model)
	}

	// Probe retired/dead 404 model
	deadBody, _ := json.Marshal(map[string]string{"model_id": "retired/dead-model"})
	reqDead := httptest.NewRequest(http.MethodPost, "/admin/models/probe", bytes.NewReader(deadBody))
	recDead := httptest.NewRecorder()
	h.HandleAdminProbeModel(recDead, reqDead)
	var deadResp struct {
		Model *openrouter.ModelInfo `json:"model"`
	}
	_ = json.NewDecoder(recDead.Body).Decode(&deadResp)
	if deadResp.Model == nil || deadResp.Model.AvailabilityState != openrouter.AvailabilityRemoved {
		t.Fatalf("expected removed after 404 probe, got %+v", deadResp.Model)
	}
}
