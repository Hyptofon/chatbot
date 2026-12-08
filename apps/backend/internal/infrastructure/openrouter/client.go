// Package openrouter implements the domain.LLMClient interface using the
// OpenRouter API (https://openrouter.ai). It provides text embedding,
// streaming chat completion, vision completion, structured JSON generation,
// live model catalog resolution, and runtime availability health tracking.
package openrouter

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"university-chatbot/backend/internal/domain"
	"university-chatbot/backend/internal/infrastructure/utils"
)

const (
	openRouterAPI = "https://openrouter.ai/api/v1/chat/completions"
	defaultModel  = "openai/gpt-oss-120b:free"
)

// Client is the OpenRouter API client implementing domain.LLMClient.
// All HTTP calls use a 60-second timeout and retry up to 3 times on 429/503.
type Client struct {
	apiKey        string               // OpenRouter API key.
	mu            sync.RWMutex         // Guards selectionMode, model, visionModel.
	selectionMode SelectionMode        // "auto_free" or "explicit".
	model         string               // Explicit chat model identifier (default: openai/gpt-oss-120b:free).
	visionModel   string               // Configured vision model identifier (optional).
	httpClient    *http.Client         // HTTP client with 60s timeout.
	health        *ModelHealthRegistry // Runtime model health tracker.
	registry      *ModelRegistry       // Cached OpenRouter model catalog.
	chatEndpoint  string               // Overridable chat completions endpoint (tests).
}

// NewClient creates a new OpenRouter client with an integrated model registry and health tracker.
func NewClient(apiKey string) *Client {
	health := NewModelHealthRegistry()
	httpClient := &http.Client{Timeout: 60 * time.Second}
	return &Client{
		apiKey:        apiKey,
		selectionMode: SelectionModeAutoFree,
		model:         defaultModel,
		visionModel:   "",
		httpClient:    httpClient,
		health:        health,
		registry:      NewModelRegistry(apiKey, &http.Client{Timeout: 10 * time.Second}, health),
		chatEndpoint:  openRouterAPI,
	}
}

// Registry returns the OpenRouter ModelRegistry used by this client.
func (c *Client) Registry() *ModelRegistry {
	return c.registry
}

// HealthRegistry returns the ModelHealthRegistry used by this client.
func (c *Client) HealthRegistry() *ModelHealthRegistry {
	return c.health
}

// SetEndpointsForTest overrides the OpenRouter models and chat endpoints (for unit tests).
func (c *Client) SetEndpointsForTest(modelsURL, chatURL string) {
	if modelsURL != "" {
		c.registry.endpoint = modelsURL
	}
	if chatURL != "" {
		c.chatEndpoint = chatURL
	}
}

// SetSelectionConfig updates the active selection mode, explicit chat model, and vision model.
func (c *Client) SetSelectionConfig(mode SelectionMode, activeModel, visionModel string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if mode == SelectionModeExplicit {
		c.selectionMode = SelectionModeExplicit
	} else {
		c.selectionMode = SelectionModeAutoFree
	}
	if strings.TrimSpace(activeModel) != "" {
		c.model = strings.TrimSpace(activeModel)
	}
	if strings.TrimSpace(visionModel) != "" {
		c.visionModel = strings.TrimSpace(visionModel)
	}
}

// GetSelectionConfig returns the persisted selection mode, active chat model, and vision model.
func (c *Client) GetSelectionConfig() (SelectionMode, string, string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.selectionMode, c.model, c.visionModel
}

// ResolveEffectiveModel resolves which model ID should handle the request, respecting any
// request-scoped model override in ctx first, then configured explicit/auto_free selection.
func (c *Client) ResolveEffectiveModel(ctx context.Context, requiresVision bool) (string, error) {
	if override := domain.ModelOverrideFromContext(ctx); override != "" {
		resolved, err := c.registry.ResolveModel(ctx, SelectionModeExplicit, override, requiresVision)
		if err != nil {
			return "", err
		}
		return resolved.ID, nil
	}

	c.mu.RLock()
	mode := c.selectionMode
	explicit := c.model
	vision := c.visionModel
	c.mu.RUnlock()

	if requiresVision {
		if vision != "" {
			if info, err := c.registry.ResolveModel(ctx, SelectionModeExplicit, vision, true); err == nil {
				return info.ID, nil
			}
		}
		if mode == SelectionModeExplicit && explicit != "" {
			if info, err := c.registry.ResolveModel(ctx, SelectionModeExplicit, explicit, true); err == nil {
				return info.ID, nil
			}
		}
		info, err := c.registry.ResolveModel(ctx, SelectionModeAutoFree, "", true)
		if err == nil {
			return info.ID, nil
		}
		return "", err
	}

	info, err := c.registry.ResolveModel(ctx, mode, explicit, false)
	if err != nil {
		// If explicit model fails resolution, propagate typed unavailability;
		// if auto-free catalog is somehow empty, fall back to c.model.
		if mode == SelectionModeExplicit {
			return "", err
		}
		if explicit != "" {
			return explicit, nil
		}
		return defaultModel, nil
	}
	return info.ID, nil
}

// doWithRetry executes an HTTP request with exponential backoff retry on transient 429/503,
// recording model health status (404, 429, 5xx) against modelID when non-empty.
func (c *Client) doWithRetry(ctx context.Context, req *http.Request, modelID string, maxAttempts int) (*http.Response, error) {
	var resp *http.Response
	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(math.Pow(2, float64(attempt))) * time.Second
			slog.Warn("Retrying API request", "attempt", attempt+1, "backoff", backoff, "model", modelID)
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			req = req.Clone(ctx)
		}
		resp, err = c.httpClient.Do(req)
		if err != nil {
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			retryAfter := parseRetryAfterHeader(resp.Header.Get("Retry-After"))
			c.health.RecordHTTP429(modelID, retryAfter, "HTTP 429: Перевищено ліміт запитів (Rate Limit)", time.Now())
			resp.Body.Close()
			continue
		}
		if resp.StatusCode == http.StatusServiceUnavailable {
			c.health.RecordTransientFailure(modelID, "UPSTREAM_MODEL_ERROR", "HTTP 503: Сервіс тимчасово недоступний", 15*time.Second, time.Now())
			resp.Body.Close()
			continue
		}
		return resp, nil
	}
	if resp != nil && (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable) {
		resp.Body.Close()
		return nil, domain.ErrLLMOverloaded
	}
	if err != nil && modelID != "" {
		c.health.RecordTransientFailure(modelID, "NETWORK_ERROR", err.Error(), 10*time.Second, time.Now())
	}
	return resp, err
}

func (c *Client) recordHTTPError(modelID string, status int, header http.Header, body []byte) error {
	msg := strings.TrimSpace(string(body))
	if len(msg) > 240 {
		msg = msg[:240]
	}
	switch status {
	case http.StatusNotFound:
		c.health.RecordHTTP404(modelID, msg)
		c.registry.ClearCache()
		return fmt.Errorf("%w: HTTP 404 for %s: %s", domain.ErrModelUnavailable, modelID, msg)
	case http.StatusTooManyRequests:
		retryAfter := parseRetryAfterHeader(header.Get("Retry-After"))
		c.health.RecordHTTP429(modelID, retryAfter, msg, time.Now())
		return fmt.Errorf("%w: HTTP 429 for %s: %s", domain.ErrLLMOverloaded, modelID, msg)
	default:
		if status >= 500 {
			c.health.RecordTransientFailure(modelID, fmt.Sprintf("HTTP_%d", status), msg, 15*time.Second, time.Now())
		}
		return fmt.Errorf("openrouter API error %d: %s", status, msg)
	}
}

func parseRetryAfterHeader(val string) float64 {
	val = strings.TrimSpace(val)
	if val == "" {
		return 0
	}
	sec, err := strconv.ParseFloat(val, 64)
	if err != nil || sec <= 0 {
		return 0
	}
	return sec
}

type orEmbeddingRequest struct {
	Model          string `json:"model"`
	Input          string `json:"input"`
	EncodingFormat string `json:"encoding_format,omitempty"`
}

type orEmbeddingResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
}

// Embed generates a dense vector embedding for the given text using the
// BAAI/bge-m3 model via the OpenRouter embeddings endpoint.
func (c *Client) Embed(ctx context.Context, text string) ([]float32, error) {
	reqBody := orEmbeddingRequest{
		Model:          "baai/bge-m3",
		Input:          text,
		EncodingFormat: "float",
	}

	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://openrouter.ai/api/v1/embeddings", bytes.NewBuffer(jsonData))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)

	resp, err := c.doWithRetry(ctx, req, "", 3)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("openrouter embedding error %d: %s", resp.StatusCode, string(body))
	}

	var orResp orEmbeddingResponse
	if err := json.NewDecoder(resp.Body).Decode(&orResp); err != nil {
		return nil, err
	}

	if len(orResp.Data) == 0 {
		return nil, fmt.Errorf("openrouter returned empty embedding data")
	}

	return orResp.Data[0].Embedding, nil
}

type orMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type orContentPart struct {
	Type     string      `json:"type"`
	Text     string      `json:"text,omitempty"`
	ImageURL *orImageURL `json:"image_url,omitempty"`
	File     *orFilePart `json:"file,omitempty"`
}

type orImageURL struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"`
}

type orFilePart struct {
	Filename string `json:"filename"`
	FileData string `json:"file_data"`
}

type orPDFPlugin struct {
	Engine string `json:"engine"`
}

type orPlugin struct {
	ID  string       `json:"id"`
	PDF *orPDFPlugin `json:"pdf,omitempty"`
}

type orRequest struct {
	Model          string      `json:"model"`
	Messages       []orMessage `json:"messages"`
	Stream         bool        `json:"stream,omitempty"`
	MaxTokens      int         `json:"max_tokens,omitempty"`
	ResponseFormat *orFormat   `json:"response_format,omitempty"`
	Plugins        []orPlugin  `json:"plugins,omitempty"`
}

type orFormat struct {
	Type string `json:"type"`
}

type orResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type orStreamResponse struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
	} `json:"choices"`
	Error *struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// StreamAnswer sends a chat completion request with streaming enabled and
// writes each token as an SSE "data:" line to w. If the LLM returns no
// content, a localized fallback message is emitted instead.
func (c *Client) StreamAnswer(
	ctx context.Context,
	systemPrompt, userQuery, docContext string,
	lang domain.Language,
	w io.Writer,
) error {
	modelID, err := c.ResolveEffectiveModel(ctx, false)
	if err != nil {
		return err
	}

	var promptBuilder strings.Builder
	if docContext != "" {
		promptBuilder.WriteString("Інформація:\n\n")
		promptBuilder.WriteString(docContext)
		promptBuilder.WriteString("\n\n---\n\nЗапитання: ")
	}
	promptBuilder.WriteString(userQuery)

	reqBody := orRequest{
		Model: modelID,
		Messages: []orMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: promptBuilder.String()},
		},
		Stream: true,
	}

	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.chatEndpoint, bytes.NewBuffer(jsonData))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("X-Title", "AI Chatbot")

	started := time.Now()
	resp, err := c.doWithRetry(ctx, req, modelID, 3)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return c.recordHTTPError(modelID, resp.StatusCode, resp.Header, body)
	}

	scanner := bufio.NewScanner(resp.Body)
	var textEmitted bool
	var recordedSuccess bool

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			break
		}

		var chunk orStreamResponse
		if err := json.Unmarshal([]byte(data), &chunk); err == nil {
			if chunk.Error != nil {
				errMsg := strings.TrimSpace(chunk.Error.Message)
				codeStr := fmt.Sprintf("%v", chunk.Error.Code)
				lower := strings.ToLower(errMsg + " " + codeStr)
				switch {
				case strings.Contains(lower, "429") || strings.Contains(lower, "rate"):
					c.health.RecordHTTP429(modelID, 0, errMsg, time.Now())
					return fmt.Errorf("%w: %s", domain.ErrLLMOverloaded, errMsg)
				case strings.Contains(lower, "404") || strings.Contains(lower, "not found") || strings.Contains(lower, "no endpoints"):
					c.health.RecordHTTP404(modelID, errMsg)
					c.registry.ClearCache()
					return fmt.Errorf("%w: %s", domain.ErrModelUnavailable, errMsg)
				default:
					c.health.RecordTransientFailure(modelID, codeStr, errMsg, 15*time.Second, time.Now())
					return fmt.Errorf("openrouter SSE error %s: %s", codeStr, errMsg)
				}
			}

			if len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "" {
				if !recordedSuccess {
					recordedSuccess = true
					c.health.RecordSuccess(modelID, time.Now(), float64(time.Since(started).Milliseconds()))
				}
				textEmitted = true
				content := chunk.Choices[0].Delta.Content
				token := strings.ReplaceAll(content, "\n", "\\n")
				fmt.Fprintf(w, "data: %s\n\n", token)
				if f, ok := w.(interface{ Flush() }); ok {
					f.Flush()
				}
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return err
	}

	if !recordedSuccess {
		c.health.RecordSuccess(modelID, time.Now(), float64(time.Since(started).Milliseconds()))
	}

	if !textEmitted {
		fallbackText := domain.FallbackResponseUA
		if lang == domain.LangEn {
			fallbackText = domain.FallbackResponseEN
		}
		fallbackText = strings.ReplaceAll(fallbackText, "\n", "\\n")
		fmt.Fprintf(w, "data: %s\n\n", fallbackText)
		if f, ok := w.(interface{ Flush() }); ok {
			f.Flush()
		}
	}

	return nil
}

// GenerateJSON sends a non-streaming chat completion with response_format
// set to json_object, then unmarshals the response into result using SafeJSONUnmarshal.
func (c *Client) GenerateJSON(ctx context.Context, prompt string, result any) error {
	modelID, err := c.ResolveEffectiveModel(ctx, false)
	if err != nil {
		return err
	}

	reqBody := orRequest{
		Model: modelID,
		Messages: []orMessage{
			{Role: "user", Content: prompt},
		},
		ResponseFormat: &orFormat{Type: "json_object"},
	}

	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.chatEndpoint, bytes.NewBuffer(jsonData))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("X-Title", "AI Chatbot")

	started := time.Now()
	resp, err := c.doWithRetry(ctx, req, modelID, 3)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return c.recordHTTPError(modelID, resp.StatusCode, resp.Header, body)
	}

	var orResp orResponse
	if err := json.NewDecoder(resp.Body).Decode(&orResp); err != nil {
		return err
	}
	if orResp.Error != nil {
		c.health.RecordTransientFailure(modelID, fmt.Sprintf("%v", orResp.Error.Code), orResp.Error.Message, 15*time.Second, time.Now())
		return fmt.Errorf("openrouter error %v: %s", orResp.Error.Code, orResp.Error.Message)
	}

	if len(orResp.Choices) == 0 {
		return fmt.Errorf("openrouter returned empty response")
	}

	c.health.RecordSuccess(modelID, time.Now(), float64(time.Since(started).Milliseconds()))
	rawJSON := orResp.Choices[0].Message.Content
	return utils.SafeJSONUnmarshal([]byte(rawJSON), result)
}

// CompleteVision sends a multimodal prompt with one or more image data URLs using
// the requested or configured Vision-capable model.
func (c *Client) CompleteVision(ctx context.Context, modelID, prompt string, imageDataURLs []string) (string, error) {
	targetModel := strings.TrimSpace(modelID)
	if targetModel == "" {
		resolved, err := c.ResolveEffectiveModel(ctx, true)
		if err != nil {
			return "", err
		}
		targetModel = resolved
	} else {
		if info, ok := c.registry.FindModel(ctx, targetModel); ok && !info.SupportsVision {
			return "", fmt.Errorf("%w: модель %q не підтримує Vision", domain.ErrModelIncompatible, targetModel)
		}
	}

	parts := make([]orContentPart, 0, 1+len(imageDataURLs))
	parts = append(parts, orContentPart{Type: "text", Text: prompt})
	for _, url := range imageDataURLs {
		if strings.TrimSpace(url) != "" {
			parts = append(parts, orContentPart{
				Type:     "image_url",
				ImageURL: &orImageURL{URL: url, Detail: "auto"},
			})
		}
	}

	reqBody := orRequest{
		Model: targetModel,
		Messages: []orMessage{
			{Role: "user", Content: parts},
		},
		MaxTokens: 2048,
	}

	return c.executeMultimodalRequest(ctx, targetModel, reqBody)
}

// ExtractPDFText sends a PDF document directly to OpenRouter using the multimodal
// "file" content block (no local pdftoppm/tesseract needed). Multi-page PDFs (>4 pages)
// are split in memory into 4-page batches via pdfcpu so long tables/curricula are never truncated.
// If OpenRouter's default engine returns HTTP 402 (e.g. mistral-ocr on a $0 balance), it retries
// with the free "cloudflare-ai" file-parser engine.
func (c *Client) ExtractPDFText(ctx context.Context, filename string, pdfBytes []byte) (string, error) {
	if len(pdfBytes) == 0 {
		return "", fmt.Errorf("empty PDF file")
	}

	targetModel, err := c.ResolveEffectiveModel(ctx, true)
	if err != nil {
		targetModel, err = c.ResolveEffectiveModel(ctx, false)
		if err != nil {
			return "", err
		}
	}

	if strings.TrimSpace(filename) == "" {
		filename = "document.pdf"
	}

	batches := splitPDFIntoPageBatches(ctx, pdfBytes, 4)
	if len(batches) <= 1 {
		return c.extractPDFBatch(ctx, targetModel, filename, pdfBytes)
	}

	var combined strings.Builder
	for i, batch := range batches {
		partName := fmt.Sprintf("%s#p%d-%d", filename, batch.startPage, batch.endPage)
		text, bErr := c.extractPDFBatch(ctx, targetModel, partName, batch.bytes)
		if bErr != nil {
			return "", fmt.Errorf("pages %d-%d: %w", batch.startPage, batch.endPage, bErr)
		}
		if strings.TrimSpace(text) != "" {
			if combined.Len() > 0 {
				combined.WriteString("\n\n")
			}
			combined.WriteString(strings.TrimSpace(text))
		}
		slog.Info("Extracted PDF page batch", "filename", filename, "batch", i+1, "total_batches", len(batches), "pages", fmt.Sprintf("%d-%d", batch.startPage, batch.endPage), "chars", len(text))
	}
	return combined.String(), nil
}

type pdfPageBatch struct {
	startPage int
	endPage   int
	bytes     []byte
}

func splitPDFIntoPageBatches(ctx context.Context, pdfBytes []byte, batchSize int) []pdfPageBatch {
	if batchSize <= 0 {
		batchSize = 4
	}
	conf := model.NewDefaultConfiguration()
	conf.ValidationMode = model.ValidationRelaxed

	pageCount, err := api.PageCount(ctx, bytes.NewReader(pdfBytes), conf)
	if err != nil || pageCount <= batchSize {
		return nil
	}

	var batches []pdfPageBatch
	for start := 1; start <= pageCount; start += batchSize {
		end := start + batchSize - 1
		if end > pageCount {
			end = pageCount
		}
		var buf bytes.Buffer
		sel := []string{fmt.Sprintf("%d-%d", start, end)}
		if trimErr := api.Trim(ctx, bytes.NewReader(pdfBytes), &buf, sel, conf); trimErr != nil || buf.Len() == 0 {
			return nil
		}
		batches = append(batches, pdfPageBatch{
			startPage: start,
			endPage:   end,
			bytes:     buf.Bytes(),
		})
	}
	return batches
}

func (c *Client) extractPDFBatch(ctx context.Context, targetModel, filename string, pdfBytes []byte) (string, error) {
	dataURL := "data:application/pdf;base64," + base64.StdEncoding.EncodeToString(pdfBytes)

	parts := []orContentPart{
		{
			Type: "text",
			Text: domain.PDFExtractionPrompt,
		},
		{
			Type: "file",
			File: &orFilePart{
				Filename: filename,
				FileData: dataURL,
			},
		},
	}

	reqBody := orRequest{
		Model: targetModel,
		Messages: []orMessage{
			{Role: "user", Content: parts},
		},
		MaxTokens: 16384,
	}

	text, err := c.executeMultimodalRequest(ctx, targetModel, reqBody)
	if err != nil && strings.Contains(err.Error(), "402") {
		slog.Info("OpenRouter PDF default engine returned 402, retrying with cloudflare-ai free engine", "model", targetModel)
		reqBody.Plugins = []orPlugin{{ID: "file-parser", PDF: &orPDFPlugin{Engine: "cloudflare-ai"}}}
		return c.executeMultimodalRequest(ctx, targetModel, reqBody)
	}
	return text, err
}

func (c *Client) executeMultimodalRequest(ctx context.Context, targetModel string, reqBody orRequest) (string, error) {
	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.chatEndpoint, bytes.NewBuffer(jsonData))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("X-Title", "AI Chatbot")

	started := time.Now()
	resp, err := c.doWithRetry(ctx, req, targetModel, 2)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", c.recordHTTPError(targetModel, resp.StatusCode, resp.Header, body)
	}

	var orResp orResponse
	if err := json.NewDecoder(resp.Body).Decode(&orResp); err != nil {
		return "", err
	}
	if orResp.Error != nil {
		c.health.RecordTransientFailure(targetModel, fmt.Sprintf("%v", orResp.Error.Code), orResp.Error.Message, 15*time.Second, time.Now())
		return "", fmt.Errorf("openrouter multimodal error %v: %s", orResp.Error.Code, orResp.Error.Message)
	}
	if len(orResp.Choices) == 0 {
		return "", fmt.Errorf("openrouter multimodal returned empty choices")
	}

	c.health.RecordSuccess(targetModel, time.Now(), float64(time.Since(started).Milliseconds()))
	return strings.TrimSpace(orResp.Choices[0].Message.Content), nil
}

// ProbeModel performs a single minimal chat completion (max_tokens: 1) against OpenRouter
// to verify whether modelID is actively responding right now, updating ModelHealthRegistry.
func (c *Client) ProbeModel(ctx context.Context, modelID string) *ModelInfo {
	modelID = strings.TrimSpace(modelID)
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	reqBody := orRequest{
		Model: modelID,
		Messages: []orMessage{
			{Role: "user", Content: "ping"},
		},
		MaxTokens: 1,
	}

	jsonData, err := json.Marshal(reqBody)
	if err == nil {
		req, reqErr := http.NewRequestWithContext(probeCtx, http.MethodPost, c.chatEndpoint, bytes.NewBuffer(jsonData))
		if reqErr == nil {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+c.apiKey)
			req.Header.Set("X-Title", "AI Chatbot")

			started := time.Now()
			resp, doErr := c.httpClient.Do(req)
			if doErr != nil {
				c.health.RecordTransientFailure(modelID, "NETWORK_ERROR", doErr.Error(), 10*time.Second, time.Now())
			} else {
				body, _ := io.ReadAll(resp.Body)
				resp.Body.Close()

				if resp.StatusCode == http.StatusOK {
					var orResp orResponse
					if jErr := json.Unmarshal(body, &orResp); jErr == nil && orResp.Error != nil {
						errMsg := orResp.Error.Message
						codeStr := fmt.Sprintf("%v", orResp.Error.Code)
						if strings.Contains(codeStr, "404") || strings.Contains(strings.ToLower(errMsg), "not found") {
							c.health.RecordHTTP404(modelID, errMsg)
						} else if strings.Contains(codeStr, "429") || strings.Contains(strings.ToLower(errMsg), "rate") {
							c.health.RecordHTTP429(modelID, 0, errMsg, time.Now())
						} else {
							c.health.RecordTransientFailure(modelID, codeStr, errMsg, 15*time.Second, time.Now())
						}
					} else {
						c.health.RecordSuccess(modelID, time.Now(), float64(time.Since(started).Milliseconds()))
					}
				} else {
					_ = c.recordHTTPError(modelID, resp.StatusCode, resp.Header, body)
				}
			}
		}
	}

	return c.registry.InspectConfiguredModel(ctx, modelID)
}
