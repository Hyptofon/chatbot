package openrouter

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"university-chatbot/backend/internal/domain"
)

const (
	openRouterModelsAPI  = "https://openrouter.ai/api/v1/models"
	defaultCatalogTTL    = time.Hour
	defaultRateCooldown  = 30 * time.Second
	minRateCooldown      = 5 * time.Second
	maxRateCooldown      = 300 * time.Second
	defaultTransientCool = 15 * time.Second
	defaultVisionModel   = "meta-llama/llama-3.2-11b-vision-instruct:free"
)

// PricingTier classifies a model's cost tier on OpenRouter.
type PricingTier string

const (
	PricingFree    PricingTier = "FREE"
	PricingPaid    PricingTier = "PAID"
	PricingUnknown PricingTier = "UNKNOWN"
)

// AvailabilityState describes whether a model is active/usable right now.
type AvailabilityState string

const (
	AvailabilityAvailable              AvailabilityState = "available"
	AvailabilityUnverified             AvailabilityState = "unverified"
	AvailabilityRateLimited            AvailabilityState = "rate_limited"
	AvailabilityTemporarilyUnavailable AvailabilityState = "temporarily_unavailable"
	AvailabilityBatchOnly              AvailabilityState = "batch_only"
	AvailabilityIncompatible           AvailabilityState = "incompatible"
	AvailabilityRemoved                AvailabilityState = "removed"
)

// SelectionMode determines how the active chat model is picked.
type SelectionMode string

const (
	SelectionModeAutoFree SelectionMode = "auto_free"
	SelectionModeExplicit SelectionMode = "explicit"
)

// ModelPricing stores USD per-token/image/request prices parsed from OpenRouter.
type ModelPricing struct {
	Prompt     float64 `json:"prompt"`
	Completion float64 `json:"completion"`
	Image      float64 `json:"image,omitempty"`
	Request    float64 `json:"request,omitempty"`
}

// ModelInfo describes a parsed OpenRouter model with capability & live availability state.
type ModelInfo struct {
	ID                           string            `json:"id"`
	Name                         string            `json:"name"`
	Provider                     string            `json:"provider,omitempty"`
	Description                  string            `json:"description,omitempty"`
	ContextLength                int               `json:"context_length"`
	MaxCompletionTokens          int               `json:"max_completion_tokens,omitempty"`
	InputModalities              []string          `json:"input_modalities,omitempty"`
	OutputModalities             []string          `json:"output_modalities,omitempty"`
	SupportedParameters          []string          `json:"supported_parameters,omitempty"`
	Created                      int64             `json:"created,omitempty"`
	CanonicalURL                 string            `json:"canonical_url,omitempty"`
	Pricing                      ModelPricing      `json:"pricing"`
	SupportsVision               bool              `json:"supports_vision"`
	SupportsText                 bool              `json:"supports_text"`
	SupportsInteractiveStreaming bool              `json:"supports_interactive_streaming"`
	IsBatchOnly                  bool              `json:"is_batch_only"`
	AvailabilityState            AvailabilityState `json:"availability_state"`
	CooldownUntil                int64             `json:"cooldown_until,omitempty"`
	LatencyMs                    float64           `json:"latency_ms,omitempty"`
	LastError                    string            `json:"last_error,omitempty"`
	LastVerifiedAt               int64             `json:"last_verified_at,omitempty"`
	IsFree                       bool              `json:"is_free"`
	PricingTier                  PricingTier       `json:"pricing_tier"`
	PricingVerified              bool              `json:"pricing_verified"`
}

// ModelCatalog is a cached snapshot of OpenRouter models with source provenance.
type ModelCatalog struct {
	Models        []ModelInfo `json:"models"`
	LastFetchedAt int64       `json:"last_fetched_at"`
	Source        string      `json:"source"` // "api" | "fallback"
}

// ModelHealthRecord tracks runtime verification and error cooldowns for a model ID.
type ModelHealthRecord struct {
	ModelID             string
	State               AvailabilityState
	CooldownUntil       time.Time
	LastErrorCode       string
	LastErrorMessage    string
	LastVerifiedAt      time.Time
	ConsecutiveFailures int
	EWMAFirstTokenMs    float64
	LatencySamples      int
}

// ModelHealthRegistry stores live verification, 404 removals, 429 cooldowns, and EWMA latency.
type ModelHealthRegistry struct {
	mu      sync.RWMutex
	records map[string]*ModelHealthRecord
}

// NewModelHealthRegistry creates an empty runtime health registry.
func NewModelHealthRegistry() *ModelHealthRegistry {
	return &ModelHealthRegistry{
		records: make(map[string]*ModelHealthRecord),
	}
}

// GetHealth returns the current health record for modelID, expiring elapsed cooldowns.
func (r *ModelHealthRegistry) GetHealth(modelID string, now time.Time) *ModelHealthRecord {
	r.mu.Lock()
	defer r.mu.Unlock()

	rec, ok := r.records[modelID]
	if !ok {
		return nil
	}

	if (rec.State == AvailabilityRateLimited || rec.State == AvailabilityTemporarilyUnavailable) &&
		!rec.CooldownUntil.IsZero() && !now.Before(rec.CooldownUntil) {
		state := AvailabilityUnverified
		if !rec.LastVerifiedAt.IsZero() {
			state = AvailabilityAvailable
		}
		rec.State = state
		rec.CooldownUntil = time.Time{}
	}

	copyRec := *rec
	return &copyRec
}

// RecordSuccess marks modelID as actively working and updates its EWMA first-token latency.
func (r *ModelHealthRegistry) RecordSuccess(modelID string, now time.Time, firstTokenLatencyMs float64) {
	if modelID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	prev := r.records[modelID]
	ewma := 0.0
	samples := 0
	if prev != nil {
		ewma = prev.EWMAFirstTokenMs
		samples = prev.LatencySamples
	}
	if firstTokenLatencyMs > 0 {
		clamped := firstTokenLatencyMs
		if clamped < 1 {
			clamped = 1
		}
		if clamped > 60000 {
			clamped = 60000
		}
		if samples == 0 || ewma == 0 {
			ewma = clamped
		} else {
			ewma = 0.35*clamped + 0.65*ewma
		}
		samples++
	}

	r.records[modelID] = &ModelHealthRecord{
		ModelID:          modelID,
		State:            AvailabilityAvailable,
		LastVerifiedAt:   now,
		EWMAFirstTokenMs: ewma,
		LatencySamples:   samples,
	}
}

// RecordHTTP404 marks modelID as removed/unavailable on OpenRouter.
func (r *ModelHealthRegistry) RecordHTTP404(modelID, errMsg string) {
	if modelID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	prev := r.records[modelID]
	failures := 1
	var verified time.Time
	if prev != nil {
		failures = prev.ConsecutiveFailures + 1
		verified = prev.LastVerifiedAt
	}
	if errMsg == "" {
		errMsg = "HTTP 404: Модель видалена або недоступна на OpenRouter"
	}

	r.records[modelID] = &ModelHealthRecord{
		ModelID:             modelID,
		State:               AvailabilityRemoved,
		LastErrorCode:       "MODEL_UNAVAILABLE",
		LastErrorMessage:    errMsg,
		LastVerifiedAt:      verified,
		ConsecutiveFailures: failures,
	}
}

// RecordHTTP429 places modelID in a bounded rate-limit cooldown.
func (r *ModelHealthRegistry) RecordHTTP429(modelID string, retryAfterSec float64, errMsg string, now time.Time) {
	if modelID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	prev := r.records[modelID]
	failures := 1
	var verified time.Time
	if prev != nil {
		failures = prev.ConsecutiveFailures + 1
		verified = prev.LastVerifiedAt
	}

	cooldown := defaultRateCooldown
	if retryAfterSec > 0 {
		cooldown = time.Duration(retryAfterSec * float64(time.Second))
	}
	if cooldown < minRateCooldown {
		cooldown = minRateCooldown
	}
	if cooldown > maxRateCooldown {
		cooldown = maxRateCooldown
	}
	if errMsg == "" {
		errMsg = "HTTP 429: Перевищено ліміт запитів (Rate Limited)"
	}

	r.records[modelID] = &ModelHealthRecord{
		ModelID:             modelID,
		State:               AvailabilityRateLimited,
		CooldownUntil:       now.Add(cooldown),
		LastErrorCode:       "RATE_LIMIT_EXCEEDED",
		LastErrorMessage:    errMsg,
		LastVerifiedAt:      verified,
		ConsecutiveFailures: failures,
	}
}

// RecordTransientFailure places modelID in a short temporary unavailability cooldown (e.g. 5xx).
func (r *ModelHealthRegistry) RecordTransientFailure(modelID, code, errMsg string, cooldown time.Duration, now time.Time) {
	if modelID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	prev := r.records[modelID]
	failures := 1
	var verified time.Time
	if prev != nil {
		failures = prev.ConsecutiveFailures + 1
		verified = prev.LastVerifiedAt
	}

	if cooldown <= 0 {
		cooldown = defaultTransientCool
	}
	if cooldown < minRateCooldown {
		cooldown = minRateCooldown
	}
	if cooldown > maxRateCooldown {
		cooldown = maxRateCooldown
	}
	if code == "" {
		code = "UPSTREAM_MODEL_ERROR"
	}

	r.records[modelID] = &ModelHealthRecord{
		ModelID:             modelID,
		State:               AvailabilityTemporarilyUnavailable,
		CooldownUntil:       now.Add(cooldown),
		LastErrorCode:       code,
		LastErrorMessage:    errMsg,
		LastVerifiedAt:      verified,
		ConsecutiveFailures: failures,
	}
}

// IsBlocked returns true if modelID cannot currently be used (removed, batch-only, incompatible, or on active cooldown).
func (r *ModelHealthRegistry) IsBlocked(modelID string, now time.Time) bool {
	rec := r.GetHealth(modelID, now)
	if rec == nil {
		return false
	}
	switch rec.State {
	case AvailabilityRemoved, AvailabilityBatchOnly, AvailabilityIncompatible:
		return true
	case AvailabilityRateLimited, AvailabilityTemporarilyUnavailable:
		return !rec.CooldownUntil.IsZero() && rec.CooldownUntil.After(now)
	default:
		return false
	}
}

var batchVariantPattern = regexp.MustCompile(`(?i)\(batch(?:\s+only)?\)|\[batch(?:\s+only)?\]|:batch$|-batch-only$|\bbatch-only\b`)

// IsBatchOnlyModelVariant identifies dedicated batch-only variants unsuitable for interactive chat.
func IsBatchOnlyModelVariant(id, name string, supportedParams []string) bool {
	idLower := strings.ToLower(strings.TrimSpace(id))
	nameLower := strings.ToLower(strings.TrimSpace(name))
	hasBatchTag := batchVariantPattern.MatchString(id+" "+name) ||
		strings.HasSuffix(idLower, ":batch") ||
		strings.HasSuffix(idLower, "/batch")

	if !hasBatchTag {
		return false
	}

	if !strings.HasSuffix(idLower, ":batch") && !strings.Contains(nameLower, "(batch)") {
		for _, p := range supportedParams {
			if strings.EqualFold(strings.TrimSpace(p), "stream") {
				return false
			}
		}
	}
	return true
}

// IsModelInteractiveCompatible checks whether a model is ready for interactive streaming chat (and optional vision).
func IsModelInteractiveCompatible(m ModelInfo, requiresVision bool, now time.Time) (bool, AvailabilityState, string) {
	if m.AvailabilityState == AvailabilityRemoved {
		return false, AvailabilityRemoved, "Модель видалена або більше недоступна в каталозі OpenRouter."
	}
	if m.IsBatchOnly || m.AvailabilityState == AvailabilityBatchOnly {
		return false, AvailabilityBatchOnly, "Цей варіант моделі призначений лише для batch-обробки і не підтримує інтерактивний чат."
	}
	if !m.SupportsText {
		return false, AvailabilityIncompatible, "Модель не підтримує генерацію текстових відповідей."
	}
	if requiresVision && !m.SupportsVision {
		return false, AvailabilityIncompatible, "Модель не підтримує аналіз зображень (Vision)."
	}
	if (m.AvailabilityState == AvailabilityRateLimited || m.AvailabilityState == AvailabilityTemporarilyUnavailable) &&
		m.CooldownUntil > now.UnixMilli() {
		if m.AvailabilityState == AvailabilityRateLimited {
			return false, AvailabilityRateLimited, "Модель тимчасово обмежена за частотою запитів (Rate Limited)."
		}
		return false, AvailabilityTemporarilyUnavailable, "Модель тимчасово недоступна на стороні провайдера."
	}
	return true, m.AvailabilityState, ""
}

// CuratedFreeModels returns fallback models when OpenRouter /models cannot be fetched.
func CuratedFreeModels() []ModelInfo {
	return []ModelInfo{
		{
			ID:                           defaultModel,
			Name:                         "OpenAI GPT-OSS 120B (Free)",
			Provider:                     "openai",
			Description:                  "Default open-weights text model on OpenRouter ($0.00)",
			ContextLength:                131072,
			InputModalities:              []string{"text"},
			OutputModalities:             []string{"text"},
			CanonicalURL:                 "https://openrouter.ai/" + defaultModel,
			Pricing:                      ModelPricing{Prompt: 0, Completion: 0},
			SupportsVision:               false,
			SupportsText:                 true,
			SupportsInteractiveStreaming: true,
			AvailabilityState:            AvailabilityUnverified,
			IsFree:                       true,
			PricingTier:                  PricingFree,
			PricingVerified:              false,
		},
		{
			ID:                           "meta-llama/llama-3.3-70b-instruct:free",
			Name:                         "Meta Llama 3.3 70B Instruct (Free)",
			Provider:                     "meta-llama",
			Description:                  "Multilingual 70B instruction model ($0.00)",
			ContextLength:                131072,
			InputModalities:              []string{"text"},
			OutputModalities:             []string{"text"},
			CanonicalURL:                 "https://openrouter.ai/meta-llama/llama-3.3-70b-instruct:free",
			Pricing:                      ModelPricing{Prompt: 0, Completion: 0},
			SupportsVision:               false,
			SupportsText:                 true,
			SupportsInteractiveStreaming: true,
			AvailabilityState:            AvailabilityUnverified,
			IsFree:                       true,
			PricingTier:                  PricingFree,
			PricingVerified:              false,
		},
		{
			ID:                           defaultVisionModel,
			Name:                         "Meta Llama 3.2 11B Vision Instruct (Free)",
			Provider:                     "meta-llama",
			Description:                  "Multimodal text and image understanding model ($0.00)",
			ContextLength:                131072,
			InputModalities:              []string{"text", "image"},
			OutputModalities:             []string{"text"},
			CanonicalURL:                 "https://openrouter.ai/" + defaultVisionModel,
			Pricing:                      ModelPricing{Prompt: 0, Completion: 0},
			SupportsVision:               true,
			SupportsText:                 true,
			SupportsInteractiveStreaming: true,
			AvailabilityState:            AvailabilityUnverified,
			IsFree:                       true,
			PricingTier:                  PricingFree,
			PricingVerified:              false,
		},
	}
}

// ModelRegistry caches OpenRouter's /api/v1/models catalog and merges runtime health checks.
type ModelRegistry struct {
	mu         sync.RWMutex
	apiKey     string
	httpClient *http.Client
	health     *ModelHealthRegistry
	ttl        time.Duration
	endpoint   string
	cached     *ModelCatalog
}

// NewModelRegistry constructs a cached OpenRouter catalog registry backed by healthRegistry.
func NewModelRegistry(apiKey string, httpClient *http.Client, health *ModelHealthRegistry) *ModelRegistry {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	if health == nil {
		health = NewModelHealthRegistry()
	}
	return &ModelRegistry{
		apiKey:     apiKey,
		httpClient: httpClient,
		health:     health,
		ttl:        defaultCatalogTTL,
		endpoint:   openRouterModelsAPI,
	}
}

// Health returns the underlying ModelHealthRegistry.
func (r *ModelRegistry) Health() *ModelHealthRegistry {
	return r.health
}

// ClearCache invalidates the cached catalog so the next GetModels re-fetches OpenRouter.
func (r *ModelRegistry) ClearCache() {
	r.mu.Lock()
	r.cached = nil
	r.mu.Unlock()
}

// GetModels returns the OpenRouter model catalog with live health applied.
// Uses a 1h in-memory cache unless forceRefresh is true, falling back to CuratedFreeModels offline.
func (r *ModelRegistry) GetModels(ctx context.Context, forceRefresh bool) (*ModelCatalog, error) {
	now := time.Now()

	r.mu.RLock()
	if !forceRefresh && r.cached != nil && now.UnixMilli()-r.cached.LastFetchedAt < r.ttl.Milliseconds() {
		snapshot := &ModelCatalog{
			Models:        r.applyLiveHealth(r.cached.Models, now),
			LastFetchedAt: r.cached.LastFetchedAt,
			Source:        r.cached.Source,
		}
		r.mu.RUnlock()
		return snapshot, nil
	}
	r.mu.RUnlock()

	fetched, err := r.fetchRemoteModels(ctx)
	if err != nil {
		r.mu.RLock()
		cached := r.cached
		r.mu.RUnlock()
		if cached != nil {
			return &ModelCatalog{
				Models:        r.applyLiveHealth(cached.Models, now),
				LastFetchedAt: cached.LastFetchedAt,
				Source:        cached.Source,
			}, err
		}
		fallback := &ModelCatalog{
			Models:        r.applyLiveHealth(CuratedFreeModels(), now),
			LastFetchedAt: now.UnixMilli(),
			Source:        "fallback",
		}
		r.mu.Lock()
		r.cached = fallback
		r.mu.Unlock()
		return fallback, err
	}

	r.mu.Lock()
	r.cached = fetched
	r.mu.Unlock()

	return &ModelCatalog{
		Models:        r.applyLiveHealth(fetched.Models, now),
		LastFetchedAt: fetched.LastFetchedAt,
		Source:        fetched.Source,
	}, nil
}

// FindModel looks up modelID in the catalog and merges its live health.
// If the live API catalog no longer includes a previously known modelID, its state is reported as removed.
func (r *ModelRegistry) FindModel(ctx context.Context, modelID string) (*ModelInfo, bool) {
	cat, _ := r.GetModels(ctx, false)
	for _, m := range cat.Models {
		if m.ID == modelID {
			copyM := m
			return &copyM, true
		}
	}
	return nil, false
}

// InspectConfiguredModel resolves full info for a saved/configured model ID, returning a synthetic
// "removed" descriptor if the live OpenRouter API catalog no longer contains it.
func (r *ModelRegistry) InspectConfiguredModel(ctx context.Context, modelID string) *ModelInfo {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return nil
	}
	cat, _ := r.GetModels(ctx, false)
	for _, m := range cat.Models {
		if m.ID == modelID {
			copyM := m
			return &copyM
		}
	}

	now := time.Now()
	healthRec := r.health.GetHealth(modelID, now)
	state := AvailabilityRemoved
	errMsg := "Модель відсутня в актуальному каталозі OpenRouter або була видалена."
	var cooldown int64
	var verifiedAt int64
	if cat.Source == "fallback" && healthRec != nil && healthRec.State != AvailabilityRemoved {
		state = healthRec.State
		errMsg = healthRec.LastErrorMessage
	} else if healthRec != nil && healthRec.LastErrorMessage != "" {
		errMsg = healthRec.LastErrorMessage
		if !healthRec.CooldownUntil.IsZero() {
			cooldown = healthRec.CooldownUntil.UnixMilli()
		}
		if !healthRec.LastVerifiedAt.IsZero() {
			verifiedAt = healthRec.LastVerifiedAt.UnixMilli()
		}
	}

	provider := ""
	if parts := strings.SplitN(modelID, "/", 2); len(parts) == 2 {
		provider = parts[0]
	}

	return &ModelInfo{
		ID:                           modelID,
		Name:                         modelID,
		Provider:                     provider,
		CanonicalURL:                 "https://openrouter.ai/" + modelID,
		SupportsText:                 true,
		SupportsInteractiveStreaming: false,
		AvailabilityState:            state,
		CooldownUntil:                cooldown,
		LastError:                    errMsg,
		LastVerifiedAt:               verifiedAt,
		PricingTier:                  PricingUnknown,
	}
}

// ResolveModel selects the active model according to mode/explicitID and live health.
func (r *ModelRegistry) ResolveModel(ctx context.Context, mode SelectionMode, explicitID string, requiresVision bool) (*ModelInfo, error) {
	cat, _ := r.GetModels(ctx, false)
	now := time.Now()

	if mode == SelectionModeExplicit {
		target := strings.TrimSpace(explicitID)
		if target == "" {
			return nil, fmt.Errorf("%w: модель не вибрана", domain.ErrModelUnavailable)
		}
		var found *ModelInfo
		for i := range cat.Models {
			if cat.Models[i].ID == target {
				m := cat.Models[i]
				found = &m
				break
			}
		}
		if found == nil {
			// If offline fallback doesn't know this explicit paid/custom model, allow calling it unless known removed
			if cat.Source == "fallback" && !r.health.IsBlocked(target, now) {
				return &ModelInfo{
					ID:                           target,
					Name:                         target,
					SupportsText:                 true,
					SupportsInteractiveStreaming: true,
					AvailabilityState:            AvailabilityUnverified,
					PricingTier:                  PricingUnknown,
				}, nil
			}
			return nil, fmt.Errorf("%w: модель %q більше недоступна в каталозі OpenRouter", domain.ErrModelUnavailable, target)
		}

		ok, state, reason := IsModelInteractiveCompatible(*found, requiresVision, now)
		if !ok {
			if state == AvailabilityRateLimited || state == AvailabilityTemporarilyUnavailable {
				return nil, fmt.Errorf("%w: %s", domain.ErrLLMOverloaded, reason)
			}
			if state == AvailabilityRemoved {
				return nil, fmt.Errorf("%w: %s", domain.ErrModelUnavailable, reason)
			}
			return nil, fmt.Errorf("%w: %s", domain.ErrModelIncompatible, reason)
		}
		return found, nil
	}

	// Auto-Free mode: pick the best healthy free interactive model
	var candidates []ModelInfo
	for _, m := range cat.Models {
		if !m.IsFree || m.PricingTier != PricingFree {
			continue
		}
		ok, _, _ := IsModelInteractiveCompatible(m, requiresVision, now)
		if ok {
			candidates = append(candidates, m)
		}
	}

	if len(candidates) == 0 {
		if requiresVision {
			return nil, fmt.Errorf("%w: наразі немає доступної безкоштовної Vision-моделі", domain.ErrModelUnavailable)
		}
		return nil, fmt.Errorf("%w: наразі немає доступної безкоштовної текстової моделі", domain.ErrModelUnavailable)
	}

	latencies := r.health.GetLatencySnapshot()
	hasLatency := false
	for _, c := range candidates {
		if _, ok := latencies[c.ID]; ok {
			hasLatency = true
			break
		}
	}

	if !requiresVision && !hasLatency {
		for i := range candidates {
			if candidates[i].ID == defaultModel {
				m := candidates[i]
				return &m, nil
			}
		}
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.PricingVerified != b.PricingVerified {
			return a.PricingVerified
		}
		if hasLatency {
			la, oka := latencies[a.ID]
			lb, okb := latencies[b.ID]
			if !oka {
				la = 2500
			}
			if !okb {
				lb = 2500
			}
			if la != lb {
				return la < lb
			}
		}
		if !requiresVision {
			aDef := a.ID == defaultModel
			bDef := b.ID == defaultModel
			if aDef != bDef {
				return aDef
			}
		}
		return a.ContextLength > b.ContextLength
	})

	chosen := candidates[0]
	return &chosen, nil
}

// GetLatencySnapshot returns EWMA first-token latencies for currently healthy models.
func (r *ModelHealthRegistry) GetLatencySnapshot() map[string]float64 {
	r.mu.RLock()
	defer r.mu.RUnlock()

	now := time.Now()
	out := make(map[string]float64)
	for id, rec := range r.records {
		if rec.EWMAFirstTokenMs <= 0 {
			continue
		}
		if rec.State == AvailabilityRemoved || rec.State == AvailabilityBatchOnly || rec.State == AvailabilityIncompatible {
			continue
		}
		if (rec.State == AvailabilityRateLimited || rec.State == AvailabilityTemporarilyUnavailable) &&
			!rec.CooldownUntil.IsZero() && rec.CooldownUntil.After(now) {
			continue
		}
		out[id] = rec.EWMAFirstTokenMs
	}
	return out
}

func (r *ModelRegistry) applyLiveHealth(models []ModelInfo, now time.Time) []ModelInfo {
	out := make([]ModelInfo, len(models))
	for i, m := range models {
		copyM := m
		batchOnly := IsBatchOnlyModelVariant(m.ID, m.Name, m.SupportedParameters)
		copyM.IsBatchOnly = batchOnly
		copyM.SupportsInteractiveStreaming = m.SupportsText && !batchOnly

		rec := r.health.GetHealth(m.ID, now)
		switch {
		case batchOnly:
			copyM.AvailabilityState = AvailabilityBatchOnly
		case rec != nil:
			copyM.AvailabilityState = rec.State
			if !rec.CooldownUntil.IsZero() {
				copyM.CooldownUntil = rec.CooldownUntil.UnixMilli()
			}
			if rec.EWMAFirstTokenMs > 0 {
				copyM.LatencyMs = rec.EWMAFirstTokenMs
			}
			if rec.LastErrorMessage != "" {
				copyM.LastError = rec.LastErrorMessage
			}
			if !rec.LastVerifiedAt.IsZero() {
				copyM.LastVerifiedAt = rec.LastVerifiedAt.UnixMilli()
			}
		case copyM.AvailabilityState == "":
			copyM.AvailabilityState = AvailabilityUnverified
		}
		out[i] = copyM
	}
	return out
}

type rawOpenRouterModel struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	Description         string   `json:"description"`
	Created             int64    `json:"created"`
	ContextLength       int      `json:"context_length"`
	SupportedParameters []string `json:"supported_parameters"`
	TopProvider         *struct {
		ContextLength       int  `json:"context_length"`
		MaxCompletionTokens *int `json:"max_completion_tokens"`
	} `json:"top_provider"`
	Pricing *struct {
		Prompt     any `json:"prompt"`
		Completion any `json:"completion"`
		Image      any `json:"image"`
		Request    any `json:"request"`
	} `json:"pricing"`
	Architecture *struct {
		Modality         string   `json:"modality"`
		InputModalities  []string `json:"input_modalities"`
		OutputModalities []string `json:"output_modalities"`
	} `json:"architecture"`
}

func parseFinitePrice(v any) (float64, bool) {
	if v == nil {
		return 0, false
	}
	switch val := v.(type) {
	case float64:
		if val < 0 {
			return 0, false
		}
		return val, true
	case string:
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			return 0, false
		}
		num, err := strconv.ParseFloat(trimmed, 64)
		if err != nil || num < 0 {
			return 0, false
		}
		return num, true
	default:
		trimmed := strings.TrimSpace(fmt.Sprintf("%v", v))
		if trimmed == "" {
			return 0, false
		}
		num, err := strconv.ParseFloat(trimmed, 64)
		if err != nil || num < 0 {
			return 0, false
		}
		return num, true
	}
}

func (r *ModelRegistry) fetchRemoteModels(ctx context.Context) (*ModelCatalog, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, r.endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Title", "AI Chatbot")
	if r.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+r.apiKey)
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("openrouter models API returned HTTP %d", resp.StatusCode)
	}

	var payload struct {
		Data []rawOpenRouterModel `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}

	parsed := make([]ModelInfo, 0, len(payload.Data))
	for _, raw := range payload.Data {
		id := strings.TrimSpace(raw.ID)
		if id == "" {
			continue
		}

		var promptPrice, completionPrice, imagePrice, requestPrice float64
		var promptOK, compOK, imgOK, reqOK bool
		if raw.Pricing != nil {
			promptPrice, promptOK = parseFinitePrice(raw.Pricing.Prompt)
			completionPrice, compOK = parseFinitePrice(raw.Pricing.Completion)
			if raw.Pricing.Image != nil {
				imagePrice, imgOK = parseFinitePrice(raw.Pricing.Image)
			} else {
				imgOK = true
			}
			if raw.Pricing.Request != nil {
				requestPrice, reqOK = parseFinitePrice(raw.Pricing.Request)
			} else {
				reqOK = true
			}
		}

		pricingValid := raw.Pricing != nil && promptOK && compOK && imgOK && reqOK
		tier := PricingUnknown
		isFree := false
		if pricingValid {
			if promptPrice == 0 && completionPrice == 0 && imagePrice == 0 && requestPrice == 0 {
				tier = PricingFree
				isFree = true
			} else {
				tier = PricingPaid
			}
		}

		modality := ""
		var inputModalities, outputModalities []string
		if raw.Architecture != nil {
			modality = strings.ToLower(strings.TrimSpace(raw.Architecture.Modality))
			for _, m := range raw.Architecture.InputModalities {
				if lm := strings.ToLower(strings.TrimSpace(m)); lm != "" {
					inputModalities = append(inputModalities, lm)
				}
			}
			for _, m := range raw.Architecture.OutputModalities {
				if lm := strings.ToLower(strings.TrimSpace(m)); lm != "" {
					outputModalities = append(outputModalities, lm)
				}
			}
		}

		if len(inputModalities) == 0 {
			if strings.Contains(modality, "->") {
				left := strings.SplitN(modality, "->", 2)[0]
				for _, part := range strings.Split(left, "+") {
					if p := strings.TrimSpace(part); p != "" {
						inputModalities = append(inputModalities, p)
					}
				}
			} else if strings.Contains(modality, "image") {
				inputModalities = []string{"text", "image"}
			} else {
				inputModalities = []string{"text"}
			}
		}

		if len(outputModalities) == 0 {
			if strings.Contains(modality, "->") {
				parts := strings.SplitN(modality, "->", 2)
				if len(parts) == 2 {
					for _, part := range strings.Split(parts[1], "+") {
						if p := strings.TrimSpace(part); p != "" {
							outputModalities = append(outputModalities, p)
						}
					}
				}
			}
			if len(outputModalities) == 0 {
				outputModalities = []string{"text"}
			}
		}

		supportsText := sliceContains(outputModalities, "text") &&
			(len(inputModalities) == 0 || sliceContains(inputModalities, "text"))
		if !supportsText {
			continue
		}

		supportsVision := sliceContains(inputModalities, "image") ||
			strings.Contains(modality, "image") ||
			strings.Contains(modality, "multimodal") ||
			strings.Contains(strings.ToLower(id), "vision")

		provider := ""
		if parts := strings.SplitN(id, "/", 2); len(parts) == 2 {
			provider = parts[0]
		}

		ctxLen := raw.ContextLength
		if ctxLen <= 0 {
			ctxLen = 4096
		}
		maxComp := 0
		if raw.TopProvider != nil && raw.TopProvider.MaxCompletionTokens != nil && *raw.TopProvider.MaxCompletionTokens > 0 {
			maxComp = *raw.TopProvider.MaxCompletionTokens
		}

		name := strings.TrimSpace(raw.Name)
		if name == "" {
			name = id
		}

		isBatchOnly := IsBatchOnlyModelVariant(id, name, raw.SupportedParameters)
		state := AvailabilityUnverified
		if isBatchOnly {
			state = AvailabilityBatchOnly
		}

		parsed = append(parsed, ModelInfo{
			ID:                           id,
			Name:                         name,
			Provider:                     provider,
			Description:                  strings.TrimSpace(raw.Description),
			ContextLength:                ctxLen,
			MaxCompletionTokens:          maxComp,
			InputModalities:              inputModalities,
			OutputModalities:             outputModalities,
			SupportedParameters:          raw.SupportedParameters,
			Created:                      raw.Created,
			CanonicalURL:                 "https://openrouter.ai/" + id,
			Pricing:                      ModelPricing{Prompt: promptPrice, Completion: completionPrice, Image: imagePrice, Request: requestPrice},
			SupportsVision:               supportsVision,
			SupportsText:                 true,
			SupportsInteractiveStreaming: !isBatchOnly,
			IsBatchOnly:                  isBatchOnly,
			AvailabilityState:            state,
			IsFree:                       isFree,
			PricingTier:                  tier,
			PricingVerified:              pricingValid,
		})
	}

	return &ModelCatalog{
		Models:        parsed,
		LastFetchedAt: time.Now().UnixMilli(),
		Source:        "api",
	}, nil
}

func sliceContains(items []string, target string) bool {
	for _, it := range items {
		if it == target {
			return true
		}
	}
	return false
}

