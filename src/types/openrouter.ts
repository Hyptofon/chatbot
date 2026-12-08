export type OpenRouterPricingTier = "FREE" | "PAID" | "UNKNOWN";

export type OpenRouterAvailabilityState =
  | "available"
  | "unverified"
  | "rate_limited"
  | "temporarily_unavailable"
  | "batch_only"
  | "incompatible"
  | "removed";

export type OpenRouterSelectionMode = "auto_free" | "explicit";

export interface OpenRouterModelPricing {
  prompt: number;
  completion: number;
  image?: number;
  request?: number;
}

export interface OpenRouterModelInfo {
  id: string;
  name: string;
  provider?: string;
  description?: string;
  context_length: number;
  max_completion_tokens?: number;
  input_modalities?: string[];
  output_modalities?: string[];
  supported_parameters?: string[];
  created?: number;
  canonical_url?: string;
  pricing: OpenRouterModelPricing;
  supports_vision: boolean;
  supports_text: boolean;
  supports_interactive_streaming: boolean;
  is_batch_only: boolean;
  availability_state: OpenRouterAvailabilityState;
  cooldown_until?: number;
  latency_ms?: number;
  last_error?: string;
  last_verified_at?: number;
  is_free: boolean;
  pricing_tier: OpenRouterPricingTier;
  pricing_verified: boolean;
}

export interface OpenRouterModelsResponse {
  selection_mode: OpenRouterSelectionMode;
  active_model_id: string;
  resolved_active_model_id: string;
  active_model?: OpenRouterModelInfo;
  vision_model_id: string;
  vision_model?: OpenRouterModelInfo;
  last_fetched_at: number;
  source: "api" | "fallback";
  models: OpenRouterModelInfo[];
}

export function calculatePricePerMillion(perTokenPrice: number): number {
  if (!Number.isFinite(perTokenPrice) || perTokenPrice < 0) return 0;
  return Number((perTokenPrice * 1_000_000).toFixed(4));
}

export function formatPricePerMillion(
  perTokenPrice: number | undefined,
  pricingTier?: OpenRouterPricingTier
): string {
  if (pricingTier === "UNKNOWN" || perTokenPrice === undefined || !Number.isFinite(perTokenPrice)) {
    return "Невідомо";
  }
  if (perTokenPrice === 0) return "$0.00";
  const perMillion = calculatePricePerMillion(perTokenPrice);
  if (perMillion < 0.01) return `$${perMillion.toFixed(4)} / 1M`;
  return `$${perMillion.toFixed(2)} / 1M`;
}

export function formatContextLength(ctx: number): string {
  if (!ctx || ctx <= 0) return "—";
  if (ctx >= 1_000_000) return `${(ctx / 1_000_000).toFixed(1)}M`;
  if (ctx >= 1000) return `${Math.round(ctx / 1000)}K`;
  return String(ctx);
}

export interface AvailabilityMeta {
  label: string;
  tone: "green" | "blue" | "yellow" | "red" | "gray";
  isOperational: boolean;
}

export function getAvailabilityMeta(
  state: OpenRouterAvailabilityState | undefined,
  lang: "uk" | "en" = "uk"
): AvailabilityMeta {
  switch (state) {
    case "available":
      return {
        label: lang === "uk" ? "Активна / Перевірена" : "Active / Verified",
        tone: "green",
        isOperational: true,
      };
    case "unverified":
      return {
        label: lang === "uk" ? "Доступна в каталозі" : "Available in catalog",
        tone: "blue",
        isOperational: true,
      };
    case "rate_limited":
      return {
        label: lang === "uk" ? "Ліміт запитів (429)" : "Rate limited (429)",
        tone: "yellow",
        isOperational: false,
      };
    case "temporarily_unavailable":
      return {
        label: lang === "uk" ? "Тимчасово недоступна" : "Temporarily unavailable",
        tone: "yellow",
        isOperational: false,
      };
    case "batch_only":
      return {
        label: lang === "uk" ? "Лише Batch" : "Batch-only",
        tone: "red",
        isOperational: false,
      };
    case "incompatible":
      return {
        label: lang === "uk" ? "Несумісна" : "Incompatible",
        tone: "red",
        isOperational: false,
      };
    case "removed":
      return {
        label: lang === "uk" ? "Вже не активна (404)" : "Inactive / Removed",
        tone: "red",
        isOperational: false,
      };
    default:
      return {
        label: lang === "uk" ? "Невідомо" : "Unknown",
        tone: "gray",
        isOperational: true,
      };
  }
}

export function isModelSelectable(m: OpenRouterModelInfo): boolean {
  return (
    !m.is_batch_only &&
    m.supports_interactive_streaming !== false &&
    m.availability_state !== "batch_only" &&
    m.availability_state !== "removed" &&
    m.availability_state !== "incompatible"
  );
}

const PREFS_KEY = "cb_openrouter_model_prefs_v1";

export interface ModelUserPreferences {
  favorites: string[];
  recentlyUsed: string[];
  chatOverrideModelId: string; // "" means use server/admin active default
}

export function loadModelUserPreferences(): ModelUserPreferences {
  try {
    if (typeof window === "undefined" || !window.localStorage) {
      return { favorites: [], recentlyUsed: [], chatOverrideModelId: "" };
    }
    const raw = window.localStorage.getItem(PREFS_KEY);
    if (!raw) return { favorites: [], recentlyUsed: [], chatOverrideModelId: "" };
    const parsed = JSON.parse(raw) as Partial<ModelUserPreferences>;
    return {
      favorites: Array.isArray(parsed.favorites) ? parsed.favorites.filter((x) => typeof x === "string") : [],
      recentlyUsed: Array.isArray(parsed.recentlyUsed)
        ? parsed.recentlyUsed.filter((x) => typeof x === "string").slice(0, 8)
        : [],
      chatOverrideModelId: typeof parsed.chatOverrideModelId === "string" ? parsed.chatOverrideModelId : "",
    };
  } catch {
    return { favorites: [], recentlyUsed: [], chatOverrideModelId: "" };
  }
}

export function saveModelUserPreferences(prefs: ModelUserPreferences): void {
  try {
    if (typeof window !== "undefined" && window.localStorage) {
      window.localStorage.setItem(PREFS_KEY, JSON.stringify(prefs));
    }
  } catch {
    // ignore storage failures
  }
}

