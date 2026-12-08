import { useMemo, useState } from "react";
import {
  Check,
  Cpu,
  Eye,
  EyeOff,
  RefreshCw,
  Search,
  Sparkles,
  Star,
  X,
} from "lucide-react";
import {
  type OpenRouterModelInfo,
  type OpenRouterModelsResponse,
  formatContextLength,
  formatPricePerMillion,
  getAvailabilityMeta,
  isModelSelectable,
} from "@/types/openrouter";
import type { Language } from "./api";

interface ModelPickerModalProps {
  open: boolean;
  onClose: () => void;
  language: Language;
  catalog: OpenRouterModelsResponse | null;
  selectedOverrideId: string;
  favorites: string[];
  onSelectModel: (modelId: string) => void;
  onToggleFavorite: (modelId: string) => void;
  onRefresh: () => void;
  refreshing: boolean;
}

type PickerFilter = "all" | "free" | "paid" | "favorites";

export function ModelPickerModal({
  open,
  onClose,
  language,
  catalog,
  selectedOverrideId,
  favorites,
  onSelectModel,
  onToggleFavorite,
  onRefresh,
  refreshing,
}: ModelPickerModalProps) {
  const [search, setSearch] = useState("");
  const [tierFilter, setTierFilter] = useState<PickerFilter>("all");
  const [visionOnly, setVisionOnly] = useState(false);
  const [operationalOnly, setOperationalOnly] = useState(false);

  const models = catalog?.models ?? [];
  const defaultResolvedId = catalog?.resolved_active_model_id || catalog?.active_model_id || "";

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    const favSet = new Set(favorites);

    return models
      .filter((m) => {
        if (q && !m.name.toLowerCase().includes(q) && !m.id.toLowerCase().includes(q)) return false;
        if (tierFilter === "free" && !m.is_free) return false;
        if (tierFilter === "paid" && m.pricing_tier !== "PAID") return false;
        if (tierFilter === "favorites" && !favSet.has(m.id)) return false;
        if (visionOnly && !m.supports_vision) return false;
        const meta = getAvailabilityMeta(m.availability_state, language);
        if (operationalOnly && !meta.isOperational) return false;
        return true;
      })
      .sort((a, b) => {
        const aFav = favSet.has(a.id) ? 0 : 1;
        const bFav = favSet.has(b.id) ? 0 : 1;
        if (aFav !== bFav) return aFav - bFav;
        if (a.is_free !== b.is_free) return a.is_free ? -1 : 1;
        return a.name.localeCompare(b.name);
      });
  }, [models, search, tierFilter, visionOnly, operationalOnly, favorites, language]);

  if (!open) return null;

  const serverDefaultMeta = getAvailabilityMeta(catalog?.active_model?.availability_state, language);

  const toneClass = (tone: string) => {
    switch (tone) {
      case "green":
        return "border-emerald-500/30 bg-emerald-500/12 text-emerald-500";
      case "blue":
        return "border-sky-500/30 bg-sky-500/12 text-sky-500";
      case "yellow":
        return "border-amber-500/30 bg-amber-500/12 text-amber-500";
      case "red":
        return "border-red-500/30 bg-red-500/12 text-red-500";
      default:
        return "border-border bg-muted text-muted-foreground";
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-sm"
      onClick={onClose}
      role="dialog"
      aria-modal="true"
      aria-label={language === "uk" ? "Вибір моделі OpenRouter" : "Select OpenRouter model"}
    >
      <div
        className="flex max-h-[85vh] w-full max-w-3xl flex-col overflow-hidden rounded-2xl border border-border bg-card text-card-foreground shadow-2xl"
        onClick={(e) => e.stopPropagation()}
      >
        {/* Header */}
        <div className="flex items-center justify-between border-b border-border px-5 py-4">
          <div className="flex items-center gap-2.5">
            <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-primary/15 text-primary">
              <Cpu size={18} />
            </div>
            <div>
              <h2 className="text-sm font-semibold text-foreground">
                {language === "uk" ? "Вибір моделі OpenRouter" : "OpenRouter Model Selector"}
              </h2>
              <p className="text-xs text-muted-foreground">
                {language === "uk"
                  ? `${models.length} моделей · статус активності та підтримка Vision`
                  : `${models.length} models · live status & Vision support`}
              </p>
            </div>
          </div>

          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onRefresh}
              disabled={refreshing}
              className="inline-flex items-center gap-1.5 rounded-xl border border-border bg-background px-2.5 py-1.5 text-xs font-medium text-foreground hover:bg-muted cursor-pointer disabled:opacity-50"
            >
              <RefreshCw size={13} className={refreshing ? "animate-spin" : ""} />
              {language === "uk" ? "Оновити" : "Refresh"}
            </button>
            <button
              type="button"
              onClick={onClose}
              className="rounded-xl p-1.5 text-muted-foreground hover:bg-muted hover:text-foreground cursor-pointer"
              aria-label="Close"
            >
              <X size={18} />
            </button>
          </div>
        </div>

        {/* Filters */}
        <div className="space-y-2.5 border-b border-border bg-muted/25 px-5 py-3">
          <div className="relative">
            <Search size={14} className="absolute left-3 top-1/2 -translate-y-1/2 text-muted-foreground" />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={
                language === "uk" ? "Пошук будь-якої моделі за назвою або ID..." : "Search any model by name or ID..."
              }
              className="w-full rounded-xl border border-border bg-background py-2 pl-9 pr-3 text-xs text-foreground placeholder:text-muted-foreground focus:border-primary focus:outline-none"
            />
          </div>

          <div className="flex flex-wrap items-center gap-1.5 text-xs">
            {(
              [
                ["all", language === "uk" ? "Усі" : "All"],
                ["free", language === "uk" ? "Безкоштовні" : "Free"],
                ["paid", language === "uk" ? "Платні" : "Paid"],
                ["favorites", "★"],
              ] as const
            ).map(([val, label]) => (
              <button
                key={val}
                type="button"
                onClick={() => setTierFilter(val)}
                className={`rounded-lg border px-2.5 py-1 font-medium transition cursor-pointer ${
                  tierFilter === val
                    ? "border-primary bg-primary/15 text-primary"
                    : "border-border bg-background text-muted-foreground hover:text-foreground"
                }`}
              >
                {label}
              </button>
            ))}

            <button
              type="button"
              onClick={() => setVisionOnly((v) => !v)}
              className={`inline-flex items-center gap-1 rounded-lg border px-2.5 py-1 font-medium transition cursor-pointer ${
                visionOnly
                  ? "border-purple-500/50 bg-purple-500/15 text-purple-400"
                  : "border-border bg-background text-muted-foreground hover:text-foreground"
              }`}
            >
              <Eye size={12} />
              {language === "uk" ? "Може бачити (Vision)" : "Vision"}
            </button>

            <button
              type="button"
              onClick={() => setOperationalOnly((v) => !v)}
              className={`rounded-lg border px-2.5 py-1 font-medium transition cursor-pointer ${
                operationalOnly
                  ? "border-emerald-500/50 bg-emerald-500/15 text-emerald-400"
                  : "border-border bg-background text-muted-foreground hover:text-foreground"
              }`}
            >
              {language === "uk" ? "Тільки активні" : "Active only"}
            </button>
          </div>
        </div>

        {/* Model List */}
        <div className="flex-1 overflow-y-auto p-3 space-y-2">
          {/* Server default / auto option */}
          <button
            type="button"
            onClick={() => {
              onSelectModel("");
              onClose();
            }}
            className={`flex w-full items-center justify-between gap-3 rounded-xl border p-3 text-left transition cursor-pointer ${
              selectedOverrideId === ""
                ? "border-primary bg-primary/10"
                : "border-border bg-background hover:bg-muted/40"
            }`}
          >
            <div className="min-w-0">
              <div className="flex items-center gap-2 text-xs font-semibold text-foreground">
                <Sparkles size={14} className="text-primary" />
                {language === "uk" ? "За замовчуванням (налаштування сервера)" : "Default (Server Active Model)"}
              </div>
              <div className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground">
                {defaultResolvedId || "openai/gpt-oss-120b:free"}
              </div>
            </div>

            <div className="flex shrink-0 items-center gap-1.5">
              {catalog?.active_model?.supports_vision && (
                <span className="inline-flex items-center gap-1 rounded-full border border-purple-500/30 bg-purple-500/12 px-2 py-0.5 text-[10px] font-medium text-purple-400">
                  <Eye size={10} /> Vision
                </span>
              )}
              <span
                className={`inline-flex items-center rounded-full border px-2 py-0.5 text-[10px] font-medium ${toneClass(
                  serverDefaultMeta.tone
                )}`}
              >
                {serverDefaultMeta.label}
              </span>
              {selectedOverrideId === "" && <Check size={15} className="text-primary" />}
            </div>
          </button>

          {filtered.length === 0 ? (
            <div className="py-10 text-center text-xs text-muted-foreground">
              {language === "uk" ? "Жодної моделі за запитом не знайдено." : "No matching models found."}
            </div>
          ) : (
            filtered.slice(0, 120).map((m: OpenRouterModelInfo) => {
              const isSelected = selectedOverrideId === m.id;
              const isFav = favorites.includes(m.id);
              const avail = getAvailabilityMeta(m.availability_state, language);
              const selectable = isModelSelectable(m);

              return (
                <div
                  key={m.id}
                  onClick={() => {
                    if (!selectable) return;
                    onSelectModel(m.id);
                    onClose();
                  }}
                  className={`flex items-center justify-between gap-3 rounded-xl border p-3 text-left transition ${
                    !selectable
                      ? "border-border/50 bg-muted/20 opacity-60 cursor-not-allowed"
                      : isSelected
                        ? "border-primary bg-primary/10 cursor-pointer"
                        : "border-border bg-background hover:bg-muted/40 cursor-pointer"
                  }`}
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="truncate text-xs font-semibold text-foreground">{m.name}</span>
                      {m.id === defaultResolvedId && (
                        <span className="rounded-full bg-primary/15 px-2 py-0.5 text-[10px] font-medium text-primary">
                          {language === "uk" ? "Активна на сервері" : "Server default"}
                        </span>
                      )}
                    </div>
                    <div className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground">{m.id}</div>
                    <div className="mt-1 flex flex-wrap items-center gap-2 text-[11px] text-muted-foreground">
                      <span>{formatContextLength(m.context_length)}</span>
                      <span>·</span>
                      <span>{formatPricePerMillion(m.pricing.prompt, m.pricing_tier)} in</span>
                      <span>/</span>
                      <span>{formatPricePerMillion(m.pricing.completion, m.pricing_tier)} out</span>
                      {m.latency_ms ? (
                        <>
                          <span>·</span>
                          <span>{Math.round(m.latency_ms)} ms</span>
                        </>
                      ) : null}
                    </div>
                  </div>

                  <div className="flex shrink-0 flex-wrap items-center justify-end gap-1.5" onClick={(e) => e.stopPropagation()}>
                    {m.supports_vision ? (
                      <span className="inline-flex items-center gap-1 rounded-full border border-purple-500/30 bg-purple-500/12 px-2 py-0.5 text-[10px] font-medium text-purple-400">
                        <Eye size={10} /> {language === "uk" ? "Vision" : "Vision"}
                      </span>
                    ) : (
                      <span className="inline-flex items-center gap-1 rounded-full border border-border bg-muted px-2 py-0.5 text-[10px] text-muted-foreground">
                        <EyeOff size={10} /> Text
                      </span>
                    )}

                    <span
                      className={`inline-flex items-center rounded-full border px-2 py-0.5 text-[10px] font-medium ${toneClass(
                        avail.tone
                      )}`}
                    >
                      {avail.label}
                    </span>

                    <button
                      type="button"
                      onClick={() => onToggleFavorite(m.id)}
                      className={`rounded-lg p-1 cursor-pointer ${
                        isFav ? "text-amber-400" : "text-muted-foreground hover:text-foreground"
                      }`}
                      title={language === "uk" ? "Обране" : "Favorite"}
                    >
                      <Star size={13} fill={isFav ? "currentColor" : "none"} />
                    </button>

                    {isSelected && <Check size={15} className="text-primary" />}
                  </div>
                </div>
              );
            })
          )}
        </div>
      </div>
    </div>
  );
}

