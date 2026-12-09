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
	openRouterAPI         = "https://openrouter.ai/api/v1/chat/completions"
	defaultModel          = "openai/gpt-oss-120b:free"
	defaultEmbeddingModel = "baai/bge-m3"
)

// Client is the OpenRouter API client implementing domain.LLMClient.
type Client struct {
	apiKey          string               // OpenRouter API key.
	mu              sync.RWMutex         // Guards role model configuration fields.
	selectionMode   SelectionMode        // "auto_free" or "explicit".
	model           string               // Explicit chat answer model identifier.
	visionModel     string               // Configured vision / PDF OCR model identifier.
	extractionModel string               // Optional dedicated extraction model override.
	utilityModel    string               // Optional dedicated rerank/rewrite model override.
	embeddingModel  string               // Dedicated embedding model identifier (default: baai/bge-m3).
	httpClient      *http.Client         // HTTP client for bounded non-streaming calls.
	streamClient    *http.Client         // HTTP client without total body timeout for SSE streams.
	health          *ModelHealthRegistry // Runtime model health tracker.
	registry        *ModelRegistry       // Cached OpenRouter model catalog.
	chatEndpoint    string               // Overridable chat completions endpoint (tests).
}

// NewClient creates a new OpenRouter client with an integrated model registry and health tracker.
func NewClient(apiKey string) *Client {
	health := NewModelHealthRegistry()
	httpClient := &http.Client{Timeout: 60 * time.Second}
	streamTransport := http.DefaultTransport.(*http.Transport).Clone()
	streamTransport.ResponseHeaderTimeout = 45 * time.Second
	streamClient := &http.Client{Transport: streamTransport}
	return &Client{
		apiKey:         apiKey,
		selectionMode:  SelectionModeAutoFree,
		model:          defaultModel,
		visionModel:    "",
		embeddingModel: defaultEmbeddingModel,
		httpClient:     httpClient,
		streamClient:   streamClient,
		health:         health,
		registry:       NewModelRegistry(apiKey, &http.Client{Timeout: 10 * time.Second}, health),
		chatEndpoint:   openRouterAPI,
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

// SetRoleModels configures dedicated extraction, utility, and embedding models separately
// from chat selection so user chat choices do not degrade indexing or retrieval quality.
func (c *Client) SetRoleModels(extractionModel, utilityModel, embeddingModel string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.extractionModel = strings.TrimSpace(extractionModel)
	c.utilityModel = strings.TrimSpace(utilityModel)
	if strings.TrimSpace(embeddingModel) != "" {
		c.embeddingModel = strings.TrimSpace(embeddingModel)
	}
}

// EmbeddingModelName returns the configured embedding model identifier.
func (c *Client) EmbeddingModelName() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.embeddingModel == "" {
		return defaultEmbeddingModel
	}
	return c.embeddingModel
}

// GetModelContextLength returns the context window size (in tokens) reported by OpenRouter
// for modelID, or a conservative default (32768) if unknown.
func (c *Client) GetModelContextLength(ctx context.Context, modelID string) int {
	if strings.TrimSpace(modelID) != "" && c.registry != nil {
		if info, ok := c.registry.FindModel(ctx, modelID); ok && info.ContextLength > 0 {
			return info.ContextLength
		}
	}
	return 32768
}

// ResolveEffectiveModel resolves which model ID should handle the request based on ModelRole
// (Answer, Extraction, Utility), respecting user chat override strictly for answer generation.
func (c *Client) ResolveEffectiveModel(ctx context.Context, requiresVision bool) (string, error) {
	role := domain.ModelRoleFromContext(ctx)

	c.mu.RLock()
	mode := c.selectionMode
	explicit := c.model
	vision := c.visionModel
	extraction := c.extractionModel
	utility := c.utilityModel
	c.mu.RUnlock()

	if role == domain.ModelRoleAnswer {
		if override := domain.ModelOverrideFromContext(ctx); override != "" {
			resolved, err := c.registry.ResolveModel(ctx, SelectionModeExplicit, override, requiresVision)
			if err != nil {
				return "", err
			}
			return resolved.ID, nil
		}
	} else if role == domain.ModelRoleExtraction && extraction != "" {
		if info, err := c.registry.ResolveModel(ctx, SelectionModeExplicit, extraction, requiresVision); err == nil {
			return info.ID, nil
		}
	} else if role == domain.ModelRoleUtility && utility != "" {
		if info, err := c.registry.ResolveModel(ctx, SelectionModeExplicit, utility, requiresVision); err == nil {
			return info.ID, nil
		}
	}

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
	return c.doWithRetryClient(ctx, c.httpClient, req, modelID, maxAttempts)
}

func (c *Client) doWithRetryClient(ctx context.Context, hc *http.Client, req *http.Request, modelID string, maxAttempts int) (*http.Response, error) {
	if hc == nil {
		hc = c.httpClient
	}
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
			if req.GetBody != nil {
				if freshBody, bodyErr := req.GetBody(); bodyErr == nil {
					req.Body = freshBody
				}
			}
		}
		resp, err = hc.Do(req)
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
		FinishReason string `json:"finish_reason"`
		Message      struct {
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
		FinishReason string `json:"finish_reason"`
		Delta        struct {
			Content string `json:"content"`
		} `json:"delta"`
	} `json:"choices"`
	Error *struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// StreamCleanAnswer streams unformatted delta text via onDelta and returns clean accumulated
// text plus actual model & upstream finish_reason without injecting SSE wire framing.
func (c *Client) StreamCleanAnswer(
	ctx context.Context,
	systemPrompt, userQuery, docContext string,
	lang domain.Language,
	onDelta func(delta string) error,
) (domain.StreamResult, error) {
	answerCtx := domain.WithModelRole(ctx, domain.ModelRoleAnswer)
	modelID, err := c.ResolveEffectiveModel(answerCtx, false)
	if err != nil {
		return domain.StreamResult{}, err
	}

	var promptBuilder strings.Builder
	if docContext != "" {
		promptBuilder.WriteString("Context:\n\n")
		promptBuilder.WriteString(docContext)
		promptBuilder.WriteString("\n\n---\n\nQuestion: ")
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
		return domain.StreamResult{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.chatEndpoint, bytes.NewReader(jsonData))
	if err != nil {
		return domain.StreamResult{}, err
	}
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(jsonData)), nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("X-Title", "AI Chatbot")

	started := time.Now()
	// Retries are strictly performed BEFORE streaming starts so partial text is never duplicated.
	resp, err := c.doWithRetryClient(ctx, c.streamClient, req, modelID, 3)
	if err != nil {
		return domain.StreamResult{Model: modelID}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return domain.StreamResult{Model: modelID}, c.recordHTTPError(modelID, resp.StatusCode, resp.Header, body)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	var cleanBuf strings.Builder
	var recordedSuccess bool
	var finishReason string
	var sawDone bool

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			sawDone = true
			break
		}

		var chunk orStreamResponse
		if err := json.Unmarshal([]byte(data), &chunk); err == nil {
			if chunk.Error != nil {
				errMsg := strings.TrimSpace(chunk.Error.Message)
				codeStr := fmt.Sprintf("%v", chunk.Error.Code)
				lower := strings.ToLower(errMsg + " " + codeStr)
				res := domain.StreamResult{Text: cleanBuf.String(), Model: modelID, FinishReason: "error"}
				switch {
				case strings.Contains(lower, "429") || strings.Contains(lower, "rate"):
					c.health.RecordHTTP429(modelID, 0, errMsg, time.Now())
					return res, fmt.Errorf("%w: %s", domain.ErrLLMOverloaded, errMsg)
				case strings.Contains(lower, "404") || strings.Contains(lower, "not found") || strings.Contains(lower, "no endpoints"):
					c.health.RecordHTTP404(modelID, errMsg)
					c.registry.ClearCache()
					return res, fmt.Errorf("%w: %s", domain.ErrModelUnavailable, errMsg)
				default:
					c.health.RecordTransientFailure(modelID, codeStr, errMsg, 15*time.Second, time.Now())
					return res, fmt.Errorf("openrouter SSE error %s: %s", codeStr, errMsg)
				}
			}

			if len(chunk.Choices) > 0 {
				if fr := strings.TrimSpace(chunk.Choices[0].FinishReason); fr != "" {
					finishReason = fr
				}
				content := chunk.Choices[0].Delta.Content
				if content != "" {
					if !recordedSuccess {
						recordedSuccess = true
						c.health.RecordSuccess(modelID, time.Now(), float64(time.Since(started).Milliseconds()))
					}
					cleanBuf.WriteString(content)
					if onDelta != nil {
						if cbErr := onDelta(content); cbErr != nil {
							return domain.StreamResult{Text: cleanBuf.String(), Model: modelID, FinishReason: finishReason}, cbErr
						}
					}
				}
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return domain.StreamResult{Text: cleanBuf.String(), Model: modelID, FinishReason: finishReason}, err
	}

	if !recordedSuccess {
		c.health.RecordSuccess(modelID, time.Now(), float64(time.Since(started).Milliseconds()))
	}

	if cleanBuf.Len() > 0 && !sawDone && finishReason == "" {
		finishReason = "unexpected_eof"
	}

	res := domain.StreamResult{
		Text:         cleanBuf.String(),
		Model:        modelID,
		FinishReason: finishReason,
	}

	if finishReason == "length" {
		return res, domain.ErrResponseTruncated
	}
	if finishReason == "unexpected_eof" {
		return res, fmt.Errorf("openrouter stream closed unexpectedly before [DONE]")
	}
	return res, nil
}

// StreamAnswer implements domain.LLMClient by streaming clean deltas encoded as SSE data lines to w.
func (c *Client) StreamAnswer(
	ctx context.Context,
	systemPrompt, userQuery, docContext string,
	lang domain.Language,
	w io.Writer,
) error {
	writeToken := func(tok string) error {
		escaped := strings.ReplaceAll(tok, "\n", "\\n")
		if _, err := fmt.Fprintf(w, "data: %s\n\n", escaped); err != nil {
			return err
		}
		if f, ok := w.(interface{ Flush() }); ok {
			f.Flush()
		}
		return nil
	}

	res, err := c.StreamCleanAnswer(ctx, systemPrompt, userQuery, docContext, lang, writeToken)
	if err != nil {
		if err == domain.ErrResponseTruncated && res.Text != "" {
			notice := "\n\n[Відповідь частково обрізано через ліміт токенів моделі.]"
			if lang == domain.LangEn {
				notice = "\n\n[Response partially truncated due to model output token limit.]"
			}
			_ = writeToken(notice)
			return err
		}
		return err
	}

	if strings.TrimSpace(res.Text) == "" {
		fallbackText := domain.FallbackResponseUA
		if lang == domain.LangEn {
			fallbackText = domain.FallbackResponseEN
		}
		_ = writeToken(fallbackText)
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

	rawJSON, _, err := c.executeMultimodalRequest(ctx, modelID, reqBody)
	if err != nil && strings.Contains(err.Error(), "error 400") {
		reqBody.ResponseFormat = nil
		rawJSON, _, err = c.executeMultimodalRequest(ctx, modelID, reqBody)
	}
	if err != nil {
		return err
	}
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

	text, _, err := c.executeMultimodalRequest(ctx, targetModel, reqBody)
	return text, err
}

// ErrExtractionTruncated indicates an AI extraction response stopped due to output token limits.
var ErrExtractionTruncated = fmt.Errorf("extraction_truncated")

// ExtractPDFText sends a full PDF document to OpenRouter using adaptive page batches.
func (c *Client) ExtractPDFText(ctx context.Context, filename string, pdfBytes []byte) (string, error) {
	return c.ExtractPDFRange(ctx, filename, pdfBytes, 1, 0)
}

// ExtractPDFRange extracts pages [pageStart..pageEnd] (or the full document if pageEnd <= 0)
// using adaptive batching (starting at 4 pages, halving 4->2->1 on finish_reason="length" truncation).
func (c *Client) ExtractPDFRange(ctx context.Context, filename string, pdfBytes []byte, pageStart, pageEnd int) (string, error) {
	if len(pdfBytes) == 0 {
		return "", fmt.Errorf("empty PDF file")
	}

	extractCtx := domain.WithModelRole(ctx, domain.ModelRoleExtraction)
	targetModel, err := c.ResolveEffectiveModel(extractCtx, false)
	if err != nil {
		return "", err
	}

	if strings.TrimSpace(filename) == "" {
		filename = "document.pdf"
	}

	conf := model.NewDefaultConfiguration()
	conf.ValidationMode = model.ValidationRelaxed
	totalPages, pageCountErr := api.PageCount(ctx, bytes.NewReader(pdfBytes), conf)
	if pageCountErr != nil {
		// Synthetic test payloads or unparseable page trees cannot be split by pdfcpu:
		// process directly only when caller requested the whole document (pageEnd <= 0).
		if pageEnd > 0 {
			return "", fmt.Errorf("pdfcpu page count failed for range %d-%d: %w", pageStart, pageEnd, pageCountErr)
		}
		return c.extractPDFBatchChecked(ctx, targetModel, filename, pdfBytes, 1, 1)
	}

	if pageStart < 1 {
		pageStart = 1
	}
	if pageEnd <= 0 || pageEnd > totalPages {
		pageEnd = totalPages
	}
	if pageStart > pageEnd {
		return "", fmt.Errorf("invalid page range %d-%d (total=%d)", pageStart, pageEnd, totalPages)
	}

	return c.extractRangeAdaptive(ctx, targetModel, filename, pdfBytes, conf, pageStart, pageEnd, 4)
}

func (c *Client) extractRangeAdaptive(
	ctx context.Context,
	targetModel, filename string,
	fullPDF []byte,
	conf *model.Configuration,
	startPage, endPage, batchSize int,
) (string, error) {
	if batchSize < 1 {
		batchSize = 1
	}

	var combined strings.Builder
	for s := startPage; s <= endPage; s += batchSize {
		e := s + batchSize - 1
		if e > endPage {
			e = endPage
		}

		var sliceBuf bytes.Buffer
		sel := []string{fmt.Sprintf("%d-%d", s, e)}
		if trimErr := api.Trim(ctx, bytes.NewReader(fullPDF), &sliceBuf, sel, conf); trimErr != nil || sliceBuf.Len() == 0 {
			return "", fmt.Errorf("pdfcpu trim pages %d-%d failed: %w", s, e, trimErr)
		}

		partName := fmt.Sprintf("%s#p%d-%d", filename, s, e)
		text, err := c.extractPDFBatchChecked(ctx, targetModel, partName, sliceBuf.Bytes(), s, e)
		if err != nil {
			span := e - s + 1
			if span > 1 {
				slog.Warn("PDF batch incomplete/truncated, halving batch size",
					"filename", filename, "pages", fmt.Sprintf("%d-%d", s, e), "error", err)
				subText, subErr := c.extractRangeAdaptive(ctx, targetModel, filename, fullPDF, conf, s, e, span/2)
				if subErr != nil {
					return "", subErr
				}
				if subText != "" {
					if combined.Len() > 0 {
						combined.WriteString("\n\n")
					}
					combined.WriteString(subText)
				}
				continue
			}
			return "", fmt.Errorf("pages %d-%d: %w", s, e, err)
		}

		if strings.TrimSpace(text) != "" {
			if combined.Len() > 0 {
				combined.WriteString("\n\n")
			}
			combined.WriteString(strings.TrimSpace(text))
		}
		slog.Info("Extracted PDF page batch",
			"filename", filename,
			"pages", fmt.Sprintf("%d-%d", s, e),
			"chars", len(text),
		)
	}
	return combined.String(), nil
}

func (c *Client) extractPDFBatchChecked(ctx context.Context, targetModel, filename string, pdfBytes []byte, pageStart, pageEnd int) (string, error) {
	dataURL := "data:application/pdf;base64," + base64.StdEncoding.EncodeToString(pdfBytes)
	prompt := fmt.Sprintf("%s\n\nЦей фрагмент містить сторінки %d–%d документа (всього %d стор.). Нумеруй маркери [[PAGE N]] починаючи з [[PAGE %d]].",
		domain.PDFExtractionPrompt, pageStart, pageEnd, pageEnd-pageStart+1, pageStart)

	parts := []orContentPart{
		{
			Type: "text",
			Text: prompt,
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

	text, finishReason, err := c.executeMultimodalRequest(ctx, targetModel, reqBody)
	if err != nil && strings.Contains(err.Error(), "402") {
		slog.Info("OpenRouter PDF default engine returned 402, retrying with cloudflare-ai free engine", "model", targetModel)
		reqBody.Plugins = []orPlugin{{ID: "file-parser", PDF: &orPDFPlugin{Engine: "cloudflare-ai"}}}
		text, finishReason, err = c.executeMultimodalRequest(ctx, targetModel, reqBody)
	}
	if err != nil {
		return "", err
	}
	if strings.EqualFold(finishReason, "length") {
		return "", fmt.Errorf("%w: finish_reason=length for pages %d-%d", ErrExtractionTruncated, pageStart, pageEnd)
	}
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("empty extraction result for pages %d-%d", pageStart, pageEnd)
	}
	return ensurePageMarkers(text, pageStart, pageEnd), nil
}

func ensurePageMarkers(text string, pageStart, _ int) string {
	trimmed := strings.TrimSpace(text)
	if pageStart <= 0 || strings.Contains(trimmed, "[[PAGE ") {
		return trimmed
	}
	return fmt.Sprintf("[[PAGE %d]]\n%s", pageStart, trimmed)
}

func (c *Client) executeMultimodalRequest(ctx context.Context, targetModel string, reqBody orRequest) (string, string, error) {
	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		return "", "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.chatEndpoint, bytes.NewReader(jsonData))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("X-Title", "AI Chatbot")

	started := time.Now()
	resp, err := c.doWithRetry(ctx, req, targetModel, 2)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", "", c.recordHTTPError(targetModel, resp.StatusCode, resp.Header, body)
	}

	var orResp orResponse
	if err := json.NewDecoder(resp.Body).Decode(&orResp); err != nil {
		return "", "", err
	}
	if orResp.Error != nil {
		c.health.RecordTransientFailure(targetModel, fmt.Sprintf("%v", orResp.Error.Code), orResp.Error.Message, 15*time.Second, time.Now())
		return "", "", fmt.Errorf("openrouter multimodal error %v: %s", orResp.Error.Code, orResp.Error.Message)
	}
	if len(orResp.Choices) == 0 {
		return "", "", fmt.Errorf("openrouter multimodal returned empty choices")
	}

	c.health.RecordSuccess(targetModel, time.Now(), float64(time.Since(started).Milliseconds()))
	return strings.TrimSpace(orResp.Choices[0].Message.Content), strings.TrimSpace(orResp.Choices[0].FinishReason), nil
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
