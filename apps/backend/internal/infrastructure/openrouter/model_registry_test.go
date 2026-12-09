package openrouter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"university-chatbot/backend/internal/domain"
)

func TestModelRegistryParsesVisionPricingBatchAndHealth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{
			"data": [
				{
					"id": "google/gemini-2.0-flash-exp:free",
					"name": "Gemini 2.0 Flash (Free)",
					"context_length": 1000000,
					"pricing": {"prompt": "0", "completion": "0"},
					"architecture": {"modality": "text+image->text", "input_modalities": ["text", "image"], "output_modalities": ["text"]},
					"supported_parameters": ["stream"]
				},
				{
					"id": "openai/gpt-4o-mini",
					"name": "GPT-4o mini",
					"context_length": 128000,
					"pricing": {"prompt": "0.00000015", "completion": "0.0000006"},
					"architecture": {"input_modalities": ["text", "image"], "output_modalities": ["text"]}
				},
				{
					"id": "some/model:batch",
					"name": "Some Batch Only (Batch)",
					"context_length": 32768,
					"pricing": {"prompt": "0", "completion": "0"},
					"architecture": {"input_modalities": ["text"], "output_modalities": ["text"]}
				},
				{
					"id": "black-forest-labs/flux-1",
					"name": "Flux Image Gen",
					"context_length": 4096,
					"pricing": {"prompt": "0.001", "completion": "0.001"},
					"architecture": {"input_modalities": ["text"], "output_modalities": ["image"]}
				}
			]
		}`))
	}))
	defer srv.Close()

	health := NewModelHealthRegistry()
	reg := NewModelRegistry("test-key", srv.Client(), health)
	reg.endpoint = srv.URL

	cat, err := reg.GetModels(context.Background(), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cat.Source != "api" {
		t.Fatalf("expected source api, got %s", cat.Source)
	}
	if len(cat.Models) != 3 {
		t.Fatalf("expected 3 text-output models (image-gen excluded), got %d", len(cat.Models))
	}

	visionFree := cat.Models[0]
	if !visionFree.SupportsVision || !visionFree.IsFree || visionFree.PricingTier != PricingFree {
		t.Fatalf("expected free vision model, got %+v", visionFree)
	}
	if visionFree.AvailabilityState != AvailabilityUnverified {
		t.Fatalf("expected unverified initially, got %s", visionFree.AvailabilityState)
	}

	paid := cat.Models[1]
	if paid.IsFree || paid.PricingTier != PricingPaid || !paid.SupportsVision {
		t.Fatalf("expected paid vision model, got %+v", paid)
	}

	batch := cat.Models[2]
	if !batch.IsBatchOnly || batch.AvailabilityState != AvailabilityBatchOnly || batch.SupportsInteractiveStreaming {
		t.Fatalf("expected batch-only model, got %+v", batch)
	}

	// Simulate 404 health removal
	health.RecordHTTP404("google/gemini-2.0-flash-exp:free", "No endpoints found")
	catAfter, _ := reg.GetModels(context.Background(), false)
	if catAfter.Models[0].AvailabilityState != AvailabilityRemoved {
		t.Fatalf("expected removed status after 404, got %s", catAfter.Models[0].AvailabilityState)
	}

	// Removed explicit model fails resolution
	_, resErr := reg.ResolveModel(context.Background(), SelectionModeExplicit, "google/gemini-2.0-flash-exp:free", false)
	if !errors.Is(resErr, domain.ErrModelUnavailable) {
		t.Fatalf("expected ErrModelUnavailable for removed model, got %v", resErr)
	}

	// Inspect missing model returns removed state
	missing := reg.InspectConfiguredModel(context.Background(), "retired/nonexistent-model:free")
	if missing.AvailabilityState != AvailabilityRemoved {
		t.Fatalf("expected removed for model missing from live catalog, got %s", missing.AvailabilityState)
	}
}

func TestHealthCooldownExpiresAndProbeRecordsAvailability(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	health := NewModelHealthRegistry()
	health.RecordHTTP429("test/model:free", 10, "rate limit", t0)

	if !health.IsBlocked("test/model:free", t0.Add(5*time.Second)) {
		t.Fatal("expected model to be blocked during cooldown")
	}
	if health.IsBlocked("test/model:free", t0.Add(11*time.Second)) {
		t.Fatal("expected cooldown to expire after Retry-After")
	}
	rec := health.GetHealth("test/model:free", t0.Add(11*time.Second))
	if rec.State != AvailabilityUnverified {
		t.Fatalf("expected unverified after cooldown expiry, got %s", rec.State)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"data":[{"id":"test/model:free","name":"Test Model","context_length":32768,"pricing":{"prompt":"0","completion":"0"},"architecture":{"input_modalities":["text"],"output_modalities":["text"]}}]}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"content":"pong"}}]}`))
	}))
	defer srv.Close()

	client := NewClient("sk-test")
	client.registry.endpoint = srv.URL + "/models"
	client.chatEndpoint = srv.URL + "/chat"

	probed := client.ProbeModel(context.Background(), "test/model:free")
	if probed.AvailabilityState != AvailabilityAvailable {
		t.Fatalf("expected available after successful probe, got %s (%s)", probed.AvailabilityState, probed.LastError)
	}
	if probed.LastVerifiedAt == 0 {
		t.Fatal("expected LastVerifiedAt to be set")
	}
}

func TestStreamAnswerHandlesEmbeddedSSEErrorAndModelOverride(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"data":[{"id":"custom/vision:free","name":"Vision Free","context_length":65536,"pricing":{"prompt":"0","completion":"0"},"architecture":{"input_modalities":["text","image"],"output_modalities":["text"]}}]}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"error\":{\"code\":404,\"message\":\"No endpoints found\"}}\n\n"))
	}))
	defer srv.Close()

	client := NewClient("sk-test")
	client.registry.endpoint = srv.URL + "/models"
	client.chatEndpoint = srv.URL + "/chat"

	ctx := domain.WithModelOverride(context.Background(), "custom/vision:free")
	var buf bytes.Buffer
	err := client.StreamAnswer(ctx, "sys", "hi", "ctx", domain.LangUk, &buf)
	if !errors.Is(err, domain.ErrModelUnavailable) {
		t.Fatalf("expected ErrModelUnavailable from embedded SSE 404, got %v", err)
	}

	h := client.HealthRegistry().GetHealth("custom/vision:free", time.Now())
	if h == nil || h.State != AvailabilityRemoved {
		t.Fatalf("expected health state removed, got %+v", h)
	}
}

func TestExtractPDFTextRetriesWithCloudflareAIOn402(t *testing.T) {
	chatCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"data":[{"id":"google/gemini-2.0-flash-exp:free","name":"Gemini Flash","context_length":100000,"pricing":{"prompt":"0","completion":"0"},"architecture":{"input_modalities":["text","image"],"output_modalities":["text"]}}]}`))
			return
		}
		chatCalls++
		var payload struct {
			Messages []struct {
				Content []struct {
					Type string `json:"type"`
					File *struct {
						Filename string `json:"filename"`
						FileData string `json:"file_data"`
					} `json:"file"`
				} `json:"content"`
			} `json:"messages"`
			Plugins []struct {
				ID  string `json:"id"`
				PDF *struct {
					Engine string `json:"engine"`
				} `json:"pdf"`
			} `json:"plugins"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		if len(payload.Messages) == 0 || len(payload.Messages[0].Content) < 2 || payload.Messages[0].Content[1].Type != "file" {
			t.Fatalf("expected multimodal file block, got %+v", payload)
		}
		if !strings.HasPrefix(payload.Messages[0].Content[1].File.FileData, "data:application/pdf;base64,") {
			t.Fatalf("expected pdf data URL")
		}
		if chatCalls == 1 {
			w.WriteHeader(http.StatusPaymentRequired)
			w.Write([]byte(`{"error":{"code":402,"message":"mistral-ocr requires credits"}}`))
			return
		}
		if len(payload.Plugins) == 0 || payload.Plugins[0].PDF == nil || payload.Plugins[0].PDF.Engine != "cloudflare-ai" {
			t.Fatalf("expected cloudflare-ai plugin fallback on retry, got %+v", payload.Plugins)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"content":"Розпізнаний текст документа"}}]}`))
	}))
	defer srv.Close()

	client := NewClient("sk-test")
	client.SetEndpointsForTest(srv.URL+"/models", srv.URL+"/chat")

	text, err := client.ExtractPDFText(context.Background(), "scan.pdf", []byte("%PDF-1.4 fake bytes"))
	if err != nil {
		t.Fatalf("ExtractPDFText failed: %v", err)
	}
	if !strings.Contains(text, "Розпізнаний текст документа") || !strings.Contains(text, "[[PAGE 1]]") {
		t.Fatalf("unexpected extracted text: %q", text)
	}
	if chatCalls != 2 {
		t.Fatalf("expected 2 calls (initial + cloudflare-ai fallback), got %d", chatCalls)
	}
}

func TestExtractPDFTextRejectsLengthTruncation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"data":[{"id":"google/gemini-2.0-flash-exp:free","name":"Gemini Flash","context_length":100000,"pricing":{"prompt":"0","completion":"0"},"architecture":{"input_modalities":["text","image"],"output_modalities":["text"]}}]}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"finish_reason":"length","message":{"content":"Partial output cut off"}}]}`))
	}))
	defer srv.Close()

	client := NewClient("sk-test")
	client.SetEndpointsForTest(srv.URL+"/models", srv.URL+"/chat")

	_, err := client.ExtractPDFText(context.Background(), "partial.pdf", []byte("%PDF-1.4 synthetic"))
	if !errors.Is(err, ErrExtractionTruncated) {
		t.Fatalf("expected ErrExtractionTruncated when finish_reason=length, got %v", err)
	}
}

func TestStreamCleanAnswer_FinishReasonAndRetryBody(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"openai/gpt-oss-120b:free","name":"GPT OSS","context_length":65536,"pricing":{"prompt":"0","completion":"0"},"architecture":{"input_modalities":["text"],"output_modalities":["text"]}}]}`))
			return
		}
		rawBody, _ := io.ReadAll(r.Body)
		if len(rawBody) == 0 {
			t.Errorf("attempt %d received empty request body after retry", attempts)
		}
		attempts++
		if attempts == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("busy"))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Привіт \"},\"finish_reason\":\"\"}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"світ\"},\"finish_reason\":\"length\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	client := NewClient("sk-test")
	client.SetEndpointsForTest(srv.URL+"/models", srv.URL+"/chat")

	var deltas []string
	res, err := client.StreamCleanAnswer(context.Background(), "sys", "hello", "ctx", domain.LangUk, func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	if !errors.Is(err, domain.ErrResponseTruncated) {
		t.Fatalf("expected ErrResponseTruncated, got %v", err)
	}
	if res.Text != "Привіт світ" || len(deltas) != 2 {
		t.Fatalf("expected clean accumulated tokens, got %q (%v)", res.Text, deltas)
	}
	if attempts != 2 {
		t.Errorf("expected retry replay with non-empty body on 503, attempts=%d", attempts)
	}
}

