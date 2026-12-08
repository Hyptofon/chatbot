import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Activity,
  CheckCircle2,
  Cpu,
  ExternalLink,
  Eye,
  EyeOff,
  RefreshCw,
  Search,
  Sparkles,
  Star,
  AlertTriangle,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { cn } from "@/lib/utils";
import {
  type OpenRouterModelInfo,
  type OpenRouterModelsResponse,
  formatContextLength,
  formatPricePerMillion,
  getAvailabilityMeta,
  isModelSelectable,
  loadModelUserPreferences,
  saveModelUserPreferences,
} from "@/types/openrouter";
import { fetchAdminModels, probeAdminModel, saveAdminModelSelection } from "../api";
import { AnimatedSection, Badge, GlassCard, TabLoader } from "../ui";

const PAGE_SIZE = 25;

type SortKey = "name" | "input_price" | "output_price" | "context" | "created";
type TierFilter = "all" | "free" | "paid" | "favorites";
type StatusFilter = "all" | "active_only" | "unavailable_only";

export function ModelsTab() {
  const [data, setData] = useState<OpenRouterModelsResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [savingId, setSavingId] = useState<string | null>(null);
  const [probingId, setProbingId] = useState<string | null>(null);

  const [searchQuery, setSearchQuery] = useState("");
  const [tierFilter, setTierFilter] = useState<TierFilter>("all");
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
  const [visionOnly, setVisionOnly] = useState(false);
  const [providerFilter, setProviderFilter] = useState("all");
  const [minContext, setMinContext] = useState(0);
  const [maxInputPrice, setMaxInputPrice] = useState("");
  const [sortBy, setSortBy] = useState<SortKey>("name");
  const [page, setPage] = useState(0);

  const [favorites, setFavorites] = useState<string[]>(() => loadModelUserPreferences().favorites);
  const [detailModel, setDetailModel] = useState<OpenRouterModelInfo | null>(null);
  const [paidConfirmModel, setPaidConfirmModel] = useState<OpenRouterModelInfo | null>(null);

  const loadCatalog = useCallback(async (forceRefresh = false) => {
    try {
      if (forceRefresh) setRefreshing(true);
      const res = await fetchAdminModels(forceRefresh);
      setData(res);
      if (forceRefresh) {
        toast.success(`Каталог оновлено (${res.models.length} моделей)`);
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Не вдалося завантажити каталог моделей");
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    void loadCatalog(false);
  }, [loadCatalog]);

  const toggleFavorite = (modelId: string) => {
    setFavorites((prev) => {
      const next = prev.includes(modelId) ? prev.filter((id) => id !== modelId) : [...prev, modelId];
      const prefs = loadModelUserPreferences();
      saveModelUserPreferences({ ...prefs, favorites: next });
      return next;
    });
  };

  const applyModelUpdate = (updated: OpenRouterModelInfo) => {
    setData((prev) => {
      if (!prev) return prev;
      const models = prev.models.map((m) => (m.id === updated.id ? updated : m));
      return {
        ...prev,
        models,
        active_model: prev.active_model?.id === updated.id ? updated : prev.active_model,
        vision_model: prev.vision_model?.id === updated.id ? updated : prev.vision_model,
      };
    });
    if (detailModel?.id === updated.id) {
      setDetailModel(updated);
    }
  };

  const handleProbe = async (modelId: string) => {
    if (!modelId || probingId) return;
    setProbingId(modelId);
    try {
      const res = await probeAdminModel(modelId);
      if (res.model) {
        applyModelUpdate(res.model);
        const meta = getAvailabilityMeta(res.model.availability_state, "uk");
        if (meta.isOperational) {
          toast.success(
            `${res.model.name}: ${meta.label}${res.model.latency_ms ? ` (${Math.round(res.model.latency_ms)} ms)` : ""}`
          );
        } else {
          toast.error(`${res.model.name}: ${meta.label}${res.model.last_error ? ` — ${res.model.last_error}` : ""}`);
        }
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Помилка перевірки моделі");
    } finally {
      setProbingId(null);
    }
  };

  const handleUseChatModel = async (model: OpenRouterModelInfo) => {
    if (savingId) return;
    setSavingId(model.id);
    try {
      const updated = await saveAdminModelSelection({
        selection_mode: "explicit",
        active_model_id: model.id,
      });
      setData(updated);
      toast.success(`Активну модель змінено на ${model.name}`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Не вдалося змінити модель");
    } finally {
      setSavingId(null);
    }
  };

  const handleSetAutoFree = async () => {
    if (savingId) return;
    setSavingId("__auto_free__");
    try {
      const updated = await saveAdminModelSelection({
        selection_mode: "auto_free",
      });
      setData(updated);
      toast.success("Увімкнено автоматичний вибір безкоштовної моделі");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Помилка збереження режиму");
    } finally {
      setSavingId(null);
    }
  };

  const handleSetVisionModel = async (model: OpenRouterModelInfo) => {
    if (!model.supports_vision || savingId) return;
    setSavingId(model.id);
    try {
      const updated = await saveAdminModelSelection({
        selection_mode: data?.selection_mode ?? "auto_free",
        vision_model_id: model.id,
      });
      setData(updated);
      toast.success(`Vision-модель для розпізнавання документів: ${model.name}`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Не вдалося призначити Vision-модель");
    } finally {
      setSavingId(null);
    }
  };

  const models = data?.models ?? [];
  const resolvedActiveId = data?.resolved_active_model_id || data?.active_model_id || "";

  const providers = useMemo(() => {
    const set = new Set<string>();
    for (const m of models) {
      const p = m.provider ?? (m.id.includes("/") ? m.id.split("/")[0] : "");
      if (p) set.add(p);
    }
    return Array.from(set).sort();
  }, [models]);

  const visionCount = useMemo(() => models.filter((m) => m.supports_vision).length, [models]);
  const freeCount = useMemo(() => models.filter((m) => m.is_free).length, [models]);

  const filteredModels = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    const maxInputNum = maxInputPrice.trim() ? Number(maxInputPrice) : null;
    const favSet = new Set(favorites);

    const list = models.filter((m) => {
      if (q && !m.name.toLowerCase().includes(q) && !m.id.toLowerCase().includes(q)) return false;
      if (tierFilter === "free" && !(m.is_free && m.pricing_tier === "FREE")) return false;
      if (tierFilter === "paid" && m.pricing_tier !== "PAID") return false;
      if (tierFilter === "favorites" && !favSet.has(m.id)) return false;
      if (visionOnly && !m.supports_vision) return false;

      const meta = getAvailabilityMeta(m.availability_state, "uk");
      if (statusFilter === "active_only" && !meta.isOperational) return false;
      if (statusFilter === "unavailable_only" && meta.isOperational) return false;

      const prov = m.provider ?? (m.id.includes("/") ? m.id.split("/")[0] : "");
      if (providerFilter !== "all" && prov !== providerFilter) return false;
      if (minContext > 0 && m.context_length < minContext) return false;

      if (maxInputNum !== null && Number.isFinite(maxInputNum)) {
        if (m.pricing_tier === "UNKNOWN") return false;
        const perMillion = m.pricing.prompt * 1_000_000;
        if (perMillion > maxInputNum) return false;
      }
      return true;
    });

    return [...list].sort((a, b) => {
      switch (sortBy) {
        case "input_price":
          return a.pricing.prompt - b.pricing.prompt;
        case "output_price":
          return a.pricing.completion - b.pricing.completion;
        case "context":
          return b.context_length - a.context_length;
        case "created":
          return (b.created ?? 0) - (a.created ?? 0);
        case "name":
        default:
          return a.name.localeCompare(b.name);
      }
    });
  }, [models, searchQuery, tierFilter, statusFilter, visionOnly, providerFilter, minContext, maxInputPrice, sortBy, favorites]);

  const totalPages = Math.max(1, Math.ceil(filteredModels.length / PAGE_SIZE));
  const safePage = Math.min(page, totalPages - 1);
  const pageModels = filteredModels.slice(safePage * PAGE_SIZE, (safePage + 1) * PAGE_SIZE);

  if (loading) return <TabLoader />;

  const activeMeta = getAvailabilityMeta(data?.active_model?.availability_state, "uk");
  const visionMeta = getAvailabilityMeta(data?.vision_model?.availability_state, "uk");

  return (
    <div className="space-y-6">
      {/* Header */}
      <AnimatedSection i={0} className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h2 className="text-2xl font-bold tracking-tight text-foreground">Моделі OpenRouter</h2>
          <p className="mt-0.5 text-xs text-muted-foreground">
            Вибір будь-якої моделі з OpenRouter, перевірка активності та підтримки Vision ·{" "}
            {data?.source === "api" ? "Live каталог" : "Резервний список"} ({models.length} всього · {freeCount} безкоштовних ·{" "}
            {visionCount} з Vision)
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            onClick={handleSetAutoFree}
            disabled={savingId !== null}
            className={cn(
              "inline-flex items-center gap-1.5 rounded-xl border px-3 py-2 text-xs font-medium transition cursor-pointer",
              data?.selection_mode === "auto_free"
                ? "border-primary bg-primary text-primary-foreground"
                : "border-border bg-card text-foreground hover:bg-muted"
            )}
          >
            <Sparkles size={14} />
            Авто — Безкоштовна
          </button>

          <button
            type="button"
            onClick={() => void loadCatalog(true)}
            disabled={refreshing}
            className="inline-flex items-center gap-1.5 rounded-xl border border-border bg-card px-3 py-2 text-xs font-medium text-foreground hover:bg-muted transition cursor-pointer disabled:opacity-50"
          >
            <RefreshCw size={14} className={refreshing ? "animate-spin" : ""} />
            {refreshing ? "Оновлення..." : "Оновити каталог"}
          </button>
        </div>
      </AnimatedSection>

      {/* Active Chat + Vision Status Summary Cards */}
      <AnimatedSection i={0.5} className="grid gap-4 md:grid-cols-2">
        <GlassCard title="Активна чат-модель" icon={Cpu}>
          <div className="space-y-3">
            <div className="flex flex-wrap items-start justify-between gap-2">
              <div className="min-w-0">
                <div className="truncate text-sm font-semibold text-foreground">
                  {data?.active_model?.name ?? resolvedActiveId ?? "Не вибрано"}
                </div>
                <div className="truncate font-mono text-xs text-muted-foreground">{resolvedActiveId}</div>
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                <Badge color={activeMeta.tone}>{activeMeta.label}</Badge>
                {data?.active_model?.supports_vision ? (
                  <Badge color="purple">
                    <Eye size={11} className="mr-1" /> Vision
                  </Badge>
                ) : (
                  <Badge color="gray">
                    <EyeOff size={11} className="mr-1" /> Лише текст
                  </Badge>
                )}
              </div>
            </div>

            {data?.active_model?.last_error && !activeMeta.isOperational && (
              <div className="rounded-lg border border-red-500/30 bg-red-500/10 px-3 py-2 text-xs text-red-400">
                {data.active_model.last_error}
              </div>
            )}

            <div className="flex flex-wrap items-center justify-between gap-2 pt-1 text-xs text-muted-foreground">
              <span>
                Режим: <strong className="text-foreground">{data?.selection_mode === "auto_free" ? "Авто (Free)" : "Явно обрана"}</strong>
                {data?.active_model?.latency_ms ? ` · ${Math.round(data.active_model.latency_ms)} ms` : ""}
              </span>
              {resolvedActiveId && (
                <button
                  type="button"
                  onClick={() => void handleProbe(resolvedActiveId)}
                  disabled={probingId === resolvedActiveId}
                  className="inline-flex items-center gap-1.5 rounded-lg border border-border bg-muted/50 px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted transition cursor-pointer"
                >
                  <Activity size={13} className={probingId === resolvedActiveId ? "animate-pulse" : ""} />
                  {probingId === resolvedActiveId ? "Перевірка..." : "Перевірити активність"}
                </button>
              )}
            </div>
          </div>
        </GlassCard>

        <GlassCard title="Vision-модель (PDF / зображення)" icon={Eye}>
          <div className="space-y-3">
            <div className="flex flex-wrap items-start justify-between gap-2">
              <div className="min-w-0">
                <div className="truncate text-sm font-semibold text-foreground">
                  {data?.vision_model?.name ?? data?.vision_model_id ?? "Автовибір Vision-моделі"}
                </div>
                <div className="truncate font-mono text-xs text-muted-foreground">
                  {data?.vision_model_id || "Авто (безкоштовна Vision)"}
                </div>
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                {data?.vision_model && <Badge color={visionMeta.tone}>{visionMeta.label}</Badge>}
                <Badge color="purple">
                  <Eye size={11} className="mr-1" /> OCR / Multimodal
                </Badge>
              </div>
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2 pt-1 text-xs text-muted-foreground">
              <span>Використовується для розпізнавання сканованих PDF без Tesseract</span>
              {data?.vision_model_id && (
                <button
                  type="button"
                  onClick={() => void handleProbe(data.vision_model_id)}
                  disabled={probingId === data.vision_model_id}
                  className="inline-flex items-center gap-1.5 rounded-lg border border-border bg-muted/50 px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted transition cursor-pointer"
                >
                  <Activity size={13} className={probingId === data.vision_model_id ? "animate-pulse" : ""} />
                  {probingId === data.vision_model_id ? "Перевірка..." : "Перевірити Vision"}
                </button>
              )}
            </div>
          </div>
        </GlassCard>
      </AnimatedSection>

      {/* Filters Toolbar */}
      <AnimatedSection i={1}>
        <div className="grid grid-cols-1 gap-2 rounded-2xl border border-border bg-card p-3 sm:grid-cols-2 lg:grid-cols-4 xl:grid-cols-7">
          <div className="relative xl:col-span-2">
            <Search size={14} className="absolute left-3 top-1/2 -translate-y-1/2 text-muted-foreground" />
            <input
              type="text"
              value={searchQuery}
              onChange={(e) => {
                setSearchQuery(e.target.value);
                setPage(0);
              }}
              placeholder="Пошук за назвою або ID..."
              className="w-full rounded-xl border border-border bg-background py-2 pl-8 pr-3 text-xs text-foreground placeholder:text-muted-foreground focus:border-primary focus:outline-none"
            />
          </div>

          <select
            value={tierFilter}
            onChange={(e) => {
              setTierFilter(e.target.value as TierFilter);
              setPage(0);
            }}
            className="rounded-xl border border-border bg-background px-3 py-2 text-xs text-foreground focus:border-primary focus:outline-none"
          >
            <option value="all">Усі тарифи</option>
            <option value="free">Лише безкоштовні ($0)</option>
            <option value="paid">Лише платні</option>
            <option value="favorites">Обрані ★</option>
          </select>

          <select
            value={statusFilter}
            onChange={(e) => {
              setStatusFilter(e.target.value as StatusFilter);
              setPage(0);
            }}
            className="rounded-xl border border-border bg-background px-3 py-2 text-xs text-foreground focus:border-primary focus:outline-none"
          >
            <option value="all">Усі статуси</option>
            <option value="active_only">Тільки активні / доступні</option>
            <option value="unavailable_only">Недоступні / 404 / Ліміт</option>
          </select>

          <select
            value={providerFilter}
            onChange={(e) => {
              setProviderFilter(e.target.value);
              setPage(0);
            }}
            className="rounded-xl border border-border bg-background px-3 py-2 text-xs text-foreground focus:border-primary focus:outline-none"
          >
            <option value="all">Усі провайдери</option>
            {providers.map((p) => (
              <option key={p} value={p}>
                {p}
              </option>
            ))}
          </select>

          <select
            value={sortBy}
            onChange={(e) => setSortBy(e.target.value as SortKey)}
            className="rounded-xl border border-border bg-background px-3 py-2 text-xs text-foreground focus:border-primary focus:outline-none"
          >
            <option value="name">Сортування: Назва</option>
            <option value="input_price">Ціна входу (зростання)</option>
            <option value="output_price">Ціна виходу (зростання)</option>
            <option value="context">Контекст (спадання)</option>
            <option value="created">Новіші</option>
          </select>

          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => {
                setVisionOnly((v) => !v);
                setPage(0);
              }}
              className={cn(
                "flex flex-1 items-center justify-center gap-1.5 rounded-xl border px-3 py-2 text-xs font-medium transition cursor-pointer",
                visionOnly
                  ? "border-purple-500/60 bg-purple-500/15 text-purple-400"
                  : "border-border bg-background text-muted-foreground hover:text-foreground"
              )}
            >
              <Eye size={14} />
              Vision
            </button>

            <input
              type="number"
              min="0"
              step="0.5"
              value={maxInputPrice}
              onChange={(e) => {
                setMaxInputPrice(e.target.value);
                setPage(0);
              }}
              placeholder="Макс $/1M"
              title="Максимальна ціна входу за 1M токенів"
              className="w-24 rounded-xl border border-border bg-background px-2.5 py-2 text-xs text-foreground placeholder:text-muted-foreground focus:border-primary focus:outline-none"
            />
          </div>
        </div>
      </AnimatedSection>

      {/* Secondary Context Filter */}
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
        <div className="flex items-center gap-2">
          <span>Мін. контекст:</span>
          {[0, 32000, 128000].map((val) => (
            <button
              key={val}
              type="button"
              onClick={() => {
                setMinContext(val);
                setPage(0);
              }}
              className={cn(
                "rounded-lg border px-2.5 py-1 transition cursor-pointer",
                minContext === val
                  ? "border-primary/50 bg-primary/10 text-primary font-medium"
                  : "border-border bg-card hover:text-foreground"
              )}
            >
              {val === 0 ? "Будь-який" : `≥ ${val / 1000}K`}
            </button>
          ))}
        </div>
        <span>
          Показано {pageModels.length} із {filteredModels.length} моделей
        </span>
      </div>

      {/* Paid Model Explicit Confirmation Banner */}
      {paidConfirmModel && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-amber-500/40 bg-amber-500/10 p-4 text-xs">
          <div className="flex items-start gap-2.5">
            <AlertTriangle size={16} className="mt-0.5 shrink-0 text-amber-400" />
            <div>
              <div className="font-semibold text-foreground">Платна модель: {paidConfirmModel.name}</div>
              <div className="mt-0.5 text-muted-foreground">
                Вхід: {formatPricePerMillion(paidConfirmModel.pricing.prompt, paidConfirmModel.pricing_tier)} · Вихід:{" "}
                {formatPricePerMillion(paidConfirmModel.pricing.completion, paidConfirmModel.pricing_tier)} — списуватиме баланс OpenRouter.
              </div>
            </div>
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => {
                void handleUseChatModel(paidConfirmModel);
                setPaidConfirmModel(null);
              }}
              className="rounded-xl bg-primary px-3 py-1.5 font-medium text-primary-foreground hover:opacity-90 cursor-pointer"
            >
              Підтвердити використання
            </button>
            <button
              type="button"
              onClick={() => setPaidConfirmModel(null)}
              className="rounded-xl border border-border bg-card px-3 py-1.5 font-medium text-foreground hover:bg-muted cursor-pointer"
            >
              Скасувати
            </button>
          </div>
        </div>
      )}

      {/* Main Catalog Table */}
      <div className="overflow-x-auto rounded-2xl border border-border bg-card">
        <table className="w-full border-collapse text-left text-xs">
          <thead>
            <tr className="border-b border-border bg-muted/40 text-muted-foreground">
              <th className="px-4 py-3 font-medium">Модель</th>
              <th className="px-4 py-3 font-medium">Вхід / Вихід</th>
              <th className="px-4 py-3 font-medium">Контекст</th>
              <th className="px-4 py-3 font-medium">Статус та Vision</th>
              <th className="px-4 py-3 text-right font-medium">Дії</th>
            </tr>
          </thead>
          <tbody>
            {pageModels.length === 0 ? (
              <tr>
                <td colSpan={5} className="px-4 py-10 text-center text-muted-foreground">
                  Моделей за вибраними фільтрами не знайдено.
                </td>
              </tr>
            ) : (
              pageModels.map((model) => {
                const isActive = model.id === resolvedActiveId;
                const isVisionSelected = model.id === data?.vision_model_id;
                const isFav = favorites.includes(model.id);
                const avail = getAvailabilityMeta(model.availability_state, "uk");
                const selectable = isModelSelectable(model);

                return (
                  <tr
                    key={model.id}
                    onClick={() => setDetailModel(model)}
                    className={cn(
                      "border-b border-border/70 transition hover:bg-muted/30 cursor-pointer",
                      isActive && "bg-primary/8"
                    )}
                  >
                    <td className="px-4 py-3">
                      <div className="flex items-center gap-2">
                        <span className="font-semibold text-foreground">{model.name}</span>
                        {isActive && <Badge color="blue">Активна</Badge>}
                        {isVisionSelected && <Badge color="purple">OCR Vision</Badge>}
                      </div>
                      <div className="mt-0.5 font-mono text-[11px] text-muted-foreground">{model.id}</div>
                    </td>

                    <td className="whitespace-nowrap px-4 py-3">
                      <div>{formatPricePerMillion(model.pricing.prompt, model.pricing_tier)}</div>
                      <div className="text-[11px] text-muted-foreground">
                        {formatPricePerMillion(model.pricing.completion, model.pricing_tier)}
                      </div>
                    </td>

                    <td className="whitespace-nowrap px-4 py-3 font-medium">
                      {formatContextLength(model.context_length)}
                    </td>

                    <td className="px-4 py-3">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Badge color={avail.tone}>
                          {avail.label}
                          {model.latency_ms ? ` · ${Math.round(model.latency_ms)}ms` : ""}
                        </Badge>
                        <Badge color={model.is_free ? "green" : "gray"}>
                          {model.pricing_tier === "FREE" ? "Free" : model.pricing_tier === "PAID" ? "Paid" : "Unknown"}
                        </Badge>
                        {model.supports_vision ? (
                          <Badge color="purple">
                            <Eye size={11} className="mr-1" /> Vision
                          </Badge>
                        ) : (
                          <Badge color="gray">Text</Badge>
                        )}
                      </div>
                    </td>

                    <td
                      className="whitespace-nowrap px-4 py-3 text-right"
                      onClick={(e) => e.stopPropagation()}
                    >
                      <div className="inline-flex items-center gap-1.5">
                        <button
                          type="button"
                          onClick={() => toggleFavorite(model.id)}
                          title={isFav ? "Прибрати з обраних" : "Додати до обраних"}
                          className={cn(
                            "rounded-lg p-1.5 transition cursor-pointer",
                            isFav ? "text-amber-400" : "text-muted-foreground hover:text-foreground"
                          )}
                        >
                          <Star size={14} fill={isFav ? "currentColor" : "none"} />
                        </button>

                        <button
                          type="button"
                          onClick={() => void handleProbe(model.id)}
                          disabled={probingId === model.id}
                          title="Перевірити чи модель відповідає зараз"
                          className="rounded-lg border border-border bg-background px-2.5 py-1 text-[11px] font-medium text-foreground hover:bg-muted transition cursor-pointer disabled:opacity-50"
                        >
                          {probingId === model.id ? "..." : "Перевірити"}
                        </button>

                        {model.supports_vision && (
                          <button
                            type="button"
                            onClick={() => void handleSetVisionModel(model)}
                            disabled={savingId !== null || !selectable}
                            title="Призначити для розпізнавання зображень та PDF"
                            className={cn(
                              "rounded-lg border px-2.5 py-1 text-[11px] font-medium transition cursor-pointer disabled:opacity-40",
                              isVisionSelected
                                ? "border-purple-500/50 bg-purple-500/15 text-purple-400"
                                : "border-border bg-background text-foreground hover:bg-muted"
                            )}
                          >
                            Vision
                          </button>
                        )}

                        <button
                          type="button"
                          disabled={!selectable || savingId !== null}
                          onClick={() => {
                            if (model.pricing_tier === "PAID") {
                              setPaidConfirmModel(model);
                            } else {
                              void handleUseChatModel(model);
                            }
                          }}
                          className={cn(
                            "inline-flex items-center gap-1 rounded-lg px-2.5 py-1 text-[11px] font-medium transition cursor-pointer disabled:opacity-40 disabled:cursor-not-allowed",
                            isActive
                              ? "bg-primary text-primary-foreground"
                              : "border border-border bg-background text-foreground hover:bg-muted"
                          )}
                        >
                          {isActive && <CheckCircle2 size={12} />}
                          {!selectable
                            ? model.availability_state === "batch_only"
                              ? "Batch-only"
                              : "Недоступна"
                            : isActive
                              ? "Активна"
                              : "Використовувати"}
                        </button>
                      </div>
                    </td>
                  </tr>
                );
              })
            )}
          </tbody>
        </table>
      </div>

      {/* Pagination */}
      <div className="flex items-center justify-between text-xs text-muted-foreground">
        <span>
          Сторінка {safePage + 1} з {totalPages}
        </span>
        <div className="flex items-center gap-2">
          <button
            type="button"
            disabled={safePage === 0}
            onClick={() => setPage((p) => Math.max(0, p - 1))}
            className="rounded-xl border border-border bg-card px-3 py-1.5 font-medium text-foreground hover:bg-muted disabled:opacity-40 cursor-pointer"
          >
            Назад
          </button>
          <button
            type="button"
            disabled={safePage >= totalPages - 1}
            onClick={() => setPage((p) => Math.min(totalPages - 1, p + 1))}
            className="rounded-xl border border-border bg-card px-3 py-1.5 font-medium text-foreground hover:bg-muted disabled:opacity-40 cursor-pointer"
          >
            Далі
          </button>
        </div>
      </div>

      {/* Selected Model Details Card */}
      {detailModel && (
        <GlassCard className="border-primary/40">
          <div className="space-y-3 text-xs">
            <div className="flex items-start justify-between gap-4">
              <div>
                <h3 className="text-base font-semibold text-foreground">{detailModel.name}</h3>
                <div className="mt-0.5 font-mono text-muted-foreground">{detailModel.id}</div>
              </div>
              <button
                type="button"
                onClick={() => setDetailModel(null)}
                className="rounded-lg p-1 text-muted-foreground hover:bg-muted hover:text-foreground cursor-pointer"
              >
                <X size={16} />
              </button>
            </div>

            {detailModel.description && (
              <p className="leading-relaxed text-muted-foreground">{detailModel.description}</p>
            )}

            <div className="flex flex-wrap gap-3 text-muted-foreground">
              <span>Контекст: {detailModel.context_length.toLocaleString()} токенів</span>
              {detailModel.max_completion_tokens ? (
                <span>Макс. вихід: {detailModel.max_completion_tokens.toLocaleString()}</span>
              ) : null}
              <span>
                Модальності: {(detailModel.input_modalities ?? ["text"]).join("+")} →{" "}
                {(detailModel.output_modalities ?? ["text"]).join("+")}
              </span>
              {detailModel.created ? (
                <span>Випуск: {new Date(detailModel.created * 1000).toLocaleDateString()}</span>
              ) : null}
            </div>

            {detailModel.canonical_url && (
              <div className="pt-1">
                <a
                  href={detailModel.canonical_url}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex items-center gap-1.5 text-primary hover:underline"
                >
                  Відкрити на OpenRouter <ExternalLink size={12} />
                </a>
              </div>
            )}
          </div>
        </GlassCard>
      )}
    </div>
  );
}

