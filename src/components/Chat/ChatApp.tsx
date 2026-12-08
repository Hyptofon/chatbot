"use client";
import { useState, useCallback, useRef, useEffect, useMemo } from "react";
import { Bot, ChevronDown, Cpu, Eye, LogIn, Moon, RotateCcw, Sun } from "lucide-react";
import type { Language, Source, SuggestedQuestion } from "./api";
import { streamChat, fetchSuggestions, fetchPublicModels } from "./api";
import type { ChatMessage } from "./types";
import { generateId } from "./types";
import { MessageList } from "./MessageList";
import { MessageInput } from "./MessageInput";
import { ModelPickerModal } from "./ModelPickerModal";
import {
  type OpenRouterModelInfo,
  type OpenRouterModelsResponse,
  getAvailabilityMeta,
  loadModelUserPreferences,
  saveModelUserPreferences,
} from "@/types/openrouter";
import "./chatbot.css";

const STORAGE_KEY_LANG = "cb_language";
const STORAGE_KEY_THEME = "admin_theme";

interface RateLimitState {
  blocked: boolean;
  retryAfterSec: number;
}

const WELCOME_UA =
  "Вітаю! Я AI-асистент. Поставте запитання — я знайду відповідь у базі знань.";
const WELCOME_EN =
  "Welcome! I'm the AI assistant. Ask a question and I'll find the answer in the knowledge base.";

export default function ChatApp() {
  const [language, setLanguage] = useState<Language>(() => {
    if (typeof window !== "undefined") {
      const stored = localStorage.getItem(STORAGE_KEY_LANG);
      if (stored === "uk" || stored === "en") return stored;
      const browserLang = navigator.language.toLowerCase();
      if (browserLang.startsWith("uk") || browserLang.startsWith("ru")) return "uk";
      return "en";
    }
    return "uk";
  });

  const [isDark, setIsDark] = useState<boolean>(() => {
    if (typeof document !== "undefined") {
      return document.documentElement.classList.contains("dark");
    }
    return true;
  });

  const [messages, setMessages] = useState<ChatMessage[]>(() => {
    if (typeof window !== "undefined") {
      const stored = sessionStorage.getItem("cb_messages");
      if (stored) {
        try {
          const parsed = JSON.parse(stored);
          if (Array.isArray(parsed) && parsed.length > 0) {
            return parsed.map((m: any) => ({
              ...m,
              timestamp: new Date(m.timestamp),
            }));
          }
        } catch {
          // ignore corrupted storage
        }
      }
    }
    return [
      {
        id: generateId(),
        role: "assistant",
        content: WELCOME_UA,
        timestamp: new Date(),
      },
    ];
  });

  const [inputValue, setInputValue] = useState("");
  const [isLoading, setIsLoading] = useState(false);
  const [rateLimit, setRateLimit] = useState<RateLimitState>({ blocked: false, retryAfterSec: 0 });
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [suggestions, setSuggestions] = useState<SuggestedQuestion[]>([]);
  const [modelCatalog, setModelCatalog] = useState<OpenRouterModelsResponse | null>(null);
  const [modelsLoading, setModelsLoading] = useState(false);
  const [modelPickerOpen, setModelPickerOpen] = useState(false);
  const [selectedModelOverride, setSelectedModelOverride] = useState<string>(() =>
    loadModelUserPreferences().chatOverrideModelId
  );
  const [favoriteModels, setFavoriteModels] = useState<string[]>(() =>
    loadModelUserPreferences().favorites
  );

  const sessionIdRef = useRef<string | null>(null);
  const getSessionId = () => {
    if (!sessionIdRef.current) {
      if (typeof window !== "undefined") {
        const stored = sessionStorage.getItem("cb_session_id");
        if (stored) sessionIdRef.current = stored;
        else {
          sessionIdRef.current = generateId();
          sessionStorage.setItem("cb_session_id", sessionIdRef.current);
        }
      } else {
        sessionIdRef.current = generateId();
      }
    }
    return sessionIdRef.current;
  };

  const abortRef = useRef<AbortController | null>(null);
  const rateLimitTimer = useRef<ReturnType<typeof setInterval> | null>(null);

  // Sync welcome message when language changes before conversation starts
  useEffect(() => {
    setMessages((prev) => {
      if (prev.length === 1 && prev[0].role === "assistant") {
        const currentContent = prev[0].content;
        const targetContent = language === "uk" ? WELCOME_UA : WELCOME_EN;
        if ((currentContent === WELCOME_UA || currentContent === WELCOME_EN) && currentContent !== targetContent) {
          return [{ ...prev[0], content: targetContent }];
        }
      }
      return prev;
    });
  }, [language]);

  useEffect(() => {
    if (messages.length > 0) {
      sessionStorage.setItem("cb_messages", JSON.stringify(messages));
    }
  }, [messages]);

  const switchLanguage = (lang: Language) => {
    setLanguage(lang);
    localStorage.setItem(STORAGE_KEY_LANG, lang);
  };

  const toggleTheme = () => {
    const nextDark = !isDark;
    setIsDark(nextDark);
    const mode = nextDark ? "dark" : "light";
    localStorage.setItem(STORAGE_KEY_THEME, mode);
    document.documentElement.classList.remove("light", "dark");
    document.documentElement.classList.add(mode);
  };

  useEffect(() => {
    let active = true;
    fetchSuggestions(language)
      .then((res) => {
        if (active) setSuggestions(res);
      })
      .catch(console.error);
    return () => {
      active = false;
    };
  }, [language]);

  const refreshModelsCatalog = useCallback(async () => {
    setModelsLoading(true);
    try {
      const res = await fetchPublicModels();
      if (res) setModelCatalog(res);
    } finally {
      setModelsLoading(false);
    }
  }, []);

  useEffect(() => {
    void refreshModelsCatalog();
  }, [refreshModelsCatalog]);

  const handleSelectChatModel = useCallback((modelId: string) => {
    setSelectedModelOverride(modelId);
    const prefs = loadModelUserPreferences();
    saveModelUserPreferences({
      ...prefs,
      chatOverrideModelId: modelId,
      recentlyUsed: modelId
        ? [modelId, ...prefs.recentlyUsed.filter((x) => x !== modelId)].slice(0, 8)
        : prefs.recentlyUsed,
    });
  }, []);

  const handleToggleFavoriteModel = useCallback((modelId: string) => {
    setFavoriteModels((prev) => {
      const next = prev.includes(modelId) ? prev.filter((x) => x !== modelId) : [...prev, modelId];
      const prefs = loadModelUserPreferences();
      saveModelUserPreferences({ ...prefs, favorites: next });
      return next;
    });
  }, []);

  const activeModelDisplay: OpenRouterModelInfo | null = useMemo(() => {
    if (!modelCatalog) return null;
    if (selectedModelOverride) {
      const found = modelCatalog.models.find((m) => m.id === selectedModelOverride);
      if (found) return found;
      return {
        id: selectedModelOverride,
        name: selectedModelOverride,
        context_length: 0,
        pricing: { prompt: 0, completion: 0 },
        supports_vision: false,
        supports_text: true,
        supports_interactive_streaming: false,
        is_batch_only: false,
        availability_state: modelCatalog.source === "api" ? "removed" : "unverified",
        is_free: false,
        pricing_tier: "UNKNOWN",
        pricing_verified: false,
      };
    }
    return modelCatalog.active_model ?? null;
  }, [modelCatalog, selectedModelOverride]);

  useEffect(() => {
    if (!rateLimit.blocked) return;
    rateLimitTimer.current = setInterval(() => {
      setRateLimit((prev) => {
        const next = prev.retryAfterSec - 1;
        if (next <= 0) {
          clearInterval(rateLimitTimer.current!);
          return { blocked: false, retryAfterSec: 0 };
        }
        return { ...prev, retryAfterSec: next };
      });
    }, 1000);
    return () => clearInterval(rateLimitTimer.current!);
  }, [rateLimit.blocked]);

  const handleSubmit = useCallback(
    (overrideText?: string) => {
      const text = (overrideText ?? inputValue).trim();
      if (!text || isLoading || rateLimit.blocked) return;

      setErrorMsg(null);

      const userMsg: ChatMessage = {
        id: generateId(),
        role: "user",
        content: text,
        timestamp: new Date(),
      };

      const assistantId = generateId();
      const assistantMsg: ChatMessage = {
        id: assistantId,
        role: "assistant",
        content: "",
        isStreaming: true,
        timestamp: new Date(),
      };

      setMessages((prev) => [...prev, userMsg, assistantMsg]);
      setInputValue("");
      setIsLoading(true);

      const ctrl = streamChat(
        text,
        language,
        getSessionId(),
        {
          onToken: (token) => {
            setMessages((prev) =>
              prev.map((m) => (m.id === assistantId ? { ...m, content: m.content + token } : m))
            );
          },
          onSources: (sources: Source[]) => {
            setMessages((prev) =>
              prev.map((m) => (m.id === assistantId ? { ...m, sources } : m))
            );
          },
          onMeta: (queryHash: string) => {
            setMessages((prev) =>
              prev.map((m) => (m.id === assistantId ? { ...m, queryHash } : m))
            );
          },
          onError: (code, message) => {
            if (code === "rate_limit_exceeded") {
              let secs = 60;
              const prefixMatch = message.match(/^__retry:(\d+)__(.*)$/s);
              if (prefixMatch) {
                secs = parseInt(prefixMatch[1], 10);
              } else {
                const legacyMatch = message.match(/(\d+)/);
                if (legacyMatch) secs = parseInt(legacyMatch[1]);
              }
              setRateLimit({ blocked: true, retryAfterSec: secs });
              setMessages((prev) => prev.filter((m) => m.id !== assistantId));
              setErrorMsg(
                language === "uk"
                  ? `Забагато запитів. Зачекайте ${secs} сек.`
                  : `Too many requests. Please wait ${secs} sec.`
              );
            } else if (code === "network_error" || code === "timeout") {
              setMessages((prev) => prev.filter((m) => m.id !== assistantId));
              setErrorMsg(
                language === "uk"
                  ? "Помилка мережі або сервера. Перевірте з'єднання."
                  : "Network or server error. Please check your connection."
              );
            } else if (code === "validation_error") {
              setMessages((prev) => prev.filter((m) => m.id !== assistantId));
              setErrorMsg(
                language === "uk"
                  ? "Недійсний запит. Перевірте текст і спробуйте ще раз."
                  : "Invalid request. Check your text and try again."
              );
            } else {
              setMessages((prev) => prev.filter((m) => m.id !== assistantId));
              setErrorMsg(language === "uk" ? `Помилка: ${message}` : `Error: ${message}`);
            }
            setIsLoading(false);
            void refreshModelsCatalog();
          },
          onDone: () => {
            setMessages((prev) =>
              prev.map((m) => (m.id === assistantId ? { ...m, isStreaming: false } : m))
            );
            setIsLoading(false);
            void refreshModelsCatalog();
          },
        },
        selectedModelOverride || undefined
      );

      abortRef.current = ctrl;
    },
    [inputValue, isLoading, language, rateLimit.blocked, selectedModelOverride, refreshModelsCatalog]
  );

  const handleRetry = useCallback(() => {
    const lastUserMsg = [...messages].reverse().find((m) => m.role === "user");
    if (lastUserMsg) {
      const idx = messages.indexOf(lastUserMsg);
      setMessages(messages.slice(0, idx));
      handleSubmit(lastUserMsg.content);
    }
  }, [messages, handleSubmit]);

  const handleFeedback = useCallback((messageId: string, feedback: 1 | -1) => {
    setMessages((prev) =>
      prev.map((m) => (m.id === messageId ? { ...m, feedback } : m))
    );
  }, []);

  const handleNewConversation = () => {
    if (abortRef.current) abortRef.current.abort();
    const newId = generateId();
    sessionIdRef.current = newId;
    sessionStorage.setItem("cb_session_id", newId);
    sessionStorage.removeItem("cb_messages");
    setMessages([
      {
        id: generateId(),
        role: "assistant",
        content: language === "uk" ? WELCOME_UA : WELCOME_EN,
        timestamp: new Date(),
      },
    ]);
    setIsLoading(false);
    setErrorMsg(null);
    setRateLimit({ blocked: false, retryAfterSec: 0 });
  };

  return (
    <div className="cb-app">
      {/* Top Bar */}
      <header className="cb-topbar">
        <div className="cb-topbar__inner">
          <div className="cb-brand">
            <div className="cb-brand__icon" aria-hidden="true">
              <Bot size={20} strokeWidth={2} />
            </div>
            <div>
              <div className="cb-brand__title">
                {language === "uk" ? "AI Чат-бот" : "AI Chatbot"}
              </div>
              <div className="cb-brand__status">
                <span className="cb-status-dot" aria-hidden="true" />
                {language === "uk" ? "Онлайн" : "Online"}
              </div>
            </div>
          </div>

          <div className="cb-topbar__actions">
            <div className="cb-lang-switcher" role="group" aria-label="Language">
              <button
                type="button"
                className={`cb-lang-btn ${language === "uk" ? "cb-lang-btn--active" : ""}`}
                onClick={() => switchLanguage("uk")}
                aria-pressed={language === "uk"}
              >
                UA
              </button>
              <button
                type="button"
                className={`cb-lang-btn ${language === "en" ? "cb-lang-btn--active" : ""}`}
                onClick={() => switchLanguage("en")}
                aria-pressed={language === "en"}
              >
                EN
              </button>
            </div>

            <button
              type="button"
              className="cb-action-btn"
              onClick={toggleTheme}
              title={isDark ? "Світла тема" : "Темна тема"}
              aria-label="Toggle theme"
            >
              {isDark ? <Sun size={15} /> : <Moon size={15} />}
            </button>

            <button
              type="button"
              className="cb-action-btn"
              onClick={handleNewConversation}
              title={language === "uk" ? "Нова розмова" : "New chat"}
            >
              <RotateCcw size={14} />
              <span className="cb-hide-mobile">
                {language === "uk" ? "Новий чат" : "New chat"}
              </span>
            </button>

            <a
              href="/admin"
              className="cb-action-btn cb-action-btn--primary"
              title={language === "uk" ? "Вхід в адмін-панель" : "Admin Sign in"}
            >
              <LogIn size={14} />
              <span>{language === "uk" ? "Вхід" : "Sign in"}</span>
            </a>
          </div>
        </div>
      </header>

      {/* Main Conversation Area */}
      <main className="cb-main">
        <div className="cb-main__inner">
          {rateLimit.blocked && (
            <div className="cb-rate-limit-banner" role="alert">
              {language === "uk"
                ? `Ліміт запитів. Зачекайте ${rateLimit.retryAfterSec} сек.`
                : `Rate limit reached. Wait ${rateLimit.retryAfterSec} sec.`}
            </div>
          )}

          {errorMsg && !rateLimit.blocked && (
            <div className="cb-error-banner" role="alert">
              <div className="cb-error-banner__content">{errorMsg}</div>
              <div className="cb-error-banner__actions">
                <button type="button" className="cb-error-retry" onClick={handleRetry}>
                  {language === "uk" ? "Повторити" : "Retry"}
                </button>
                <button
                  type="button"
                  className="cb-error-dismiss"
                  onClick={() => setErrorMsg(null)}
                  aria-label="Close"
                >
                  ✕
                </button>
              </div>
            </div>
          )}

          <MessageList
            messages={messages}
            isLoading={isLoading}
            lang={language}
            onFeedback={handleFeedback}
          />

          {!isLoading && messages.length <= 1 && suggestions.length > 0 && (
            <div className="cb-suggestions">
              {suggestions.map((s) => (
                <button
                  type="button"
                  key={s.id}
                  className="cb-suggestion-chip"
                  onClick={() => handleSubmit(s.question)}
                >
                  {s.question}
                </button>
              ))}
            </div>
          )}
        </div>
      </main>

      {/* Bottom Input Dock */}
      <footer className="cb-dock">
        <div className="cb-dock__inner">
          <div className="cb-model-bar">
            {(() => {
              const avail = getAvailabilityMeta(activeModelDisplay?.availability_state, language);
              const dotClass =
                avail.tone === "green"
                  ? "cb-model-dot--green"
                  : avail.tone === "yellow"
                    ? "cb-model-dot--yellow"
                    : avail.tone === "red"
                      ? "cb-model-dot--red"
                      : "cb-model-dot--blue";
              const modelTitle =
                activeModelDisplay?.name ||
                modelCatalog?.resolved_active_model_id ||
                (language === "uk" ? "Завантаження моделі..." : "Loading model...");

              return (
                <button
                  type="button"
                  className="cb-model-pill"
                  onClick={() => setModelPickerOpen(true)}
                  title={
                    language === "uk"
                      ? "Натисніть, щоб вибрати модель OpenRouter"
                      : "Click to choose OpenRouter model"
                  }
                >
                  <span className={`cb-model-dot ${dotClass}`} aria-hidden="true" />
                  <Cpu size={13} className="shrink-0 opacity-75" />
                  <span className="cb-model-pill__name">{modelTitle}</span>
                  <span className="cb-model-pill__status">{avail.label}</span>
                  {activeModelDisplay?.supports_vision && (
                    <span className="cb-model-pill__vision" title="Supports Vision (images)">
                      <Eye size={11} /> Vision
                    </span>
                  )}
                  <ChevronDown size={13} className="shrink-0 opacity-70" />
                </button>
              );
            })()}
          </div>

          <MessageInput
            value={inputValue}
            onChange={setInputValue}
            onSubmit={() => handleSubmit()}
            isLoading={isLoading}
            language={language}
          />
        </div>
      </footer>

      <ModelPickerModal
        open={modelPickerOpen}
        onClose={() => setModelPickerOpen(false)}
        language={language}
        catalog={modelCatalog}
        selectedOverrideId={selectedModelOverride}
        favorites={favoriteModels}
        onSelectModel={handleSelectChatModel}
        onToggleFavorite={handleToggleFavoriteModel}
        onRefresh={() => void refreshModelsCatalog()}
        refreshing={modelsLoading}
      />
    </div>
  );
}

