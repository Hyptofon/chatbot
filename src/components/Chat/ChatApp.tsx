import { ChatSky } from "./ChatSky";
import { useCallback, useEffect, useRef, useState } from "react";
import {
  ArrowLeft,
  ArrowUpRight,
  Moon,
  Plus,
  Sun,
  X,
  RotateCcw,
  ArrowRight,
} from "lucide-react";
import {
  fetchSuggestions,
  streamChat,
  type Language,
  type SuggestedQuestion,
} from "./api";
import { generateId, type ChatMessage } from "./types";
import { MessageList } from "./MessageList";
import { MessageInput } from "./MessageInput";
import KnowledgeField from "../KnowledgeField";
import "./chatbot.css";

const starters = {
  uk: [
    "Які документи потрібні для вступу?",
    "Які освітні програми є в академії?",
    "Розкажи про студентське життя.",
  ],
  en: [
    "What documents do I need to apply?",
    "What study programmes are available?",
    "Tell me about student life.",
  ],
};

export default function ChatApp({
  embedded = false,
  initialQuestion = "",
  requestId = 0,
  onClose,
}: {
  embedded?: boolean;
  initialQuestion?: string;
  requestId?: number;
  onClose?: () => void;
}) {
  const [language, setLanguage] = useState<Language>(() => {
    try {
      return localStorage.getItem("cb_language") === "en" ? "en" : "uk";
    } catch {
      return "uk";
    }
  });
  const [isDark, setIsDark] = useState(() => {
    try {
      const saved = localStorage.getItem("cb_theme");
      return saved !== "light";
    } catch {
      return true;
    }
  });
  const [messages, setMessages] = useState<ChatMessage[]>(() => {
    try {
      const saved = JSON.parse(sessionStorage.getItem("cb_messages") || "[]");
      if (Array.isArray(saved)) {
        // Older versions saved an introductory assistant message. The new welcome is a view.
        const start = saved[0]?.role === "assistant" ? 1 : 0;
        return saved
          .slice(start)
          .filter(
            (m: ChatMessage) =>
              m &&
              typeof m.content === "string" &&
              ["user", "assistant"].includes(m.role),
          )
          .map((m: ChatMessage) => ({
            ...m,
            sources: undefined,
            isStreaming: false,
            timestamp: new Date(m.timestamp),
          }));
      }
    } catch {
      /* A new conversation is safe when browser storage is unavailable. */
    }
    return [];
  });
  const [inputValue, setInputValue] = useState(() => {
    try {
      return initialQuestion || sessionStorage.getItem("cb_draft") || "";
    } catch {
      return initialQuestion;
    }
  });
  useEffect(() => {
    try {
      if (inputValue) sessionStorage.setItem("cb_draft", inputValue);
      else sessionStorage.removeItem("cb_draft");
    } catch {
      /* Storage is optional. */
    }
  }, [inputValue]);
  const [isLoading, setIsLoading] = useState(false);
  const [retryAfter, setRetryAfter] = useState(0);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [suggestions, setSuggestions] = useState<SuggestedQuestion[]>([]);
  const abortRef = useRef<AbortController | null>(null);
  const sessionRef = useRef<string>("");
  const activeRequest = useRef("");
  const uk = language === "uk";

  useEffect(() => {
    if (initialQuestion) setInputValue(initialQuestion);
    // Avoid bringing up the mobile keyboard before the visitor has chosen to type.
    if (window.matchMedia("(pointer:fine)").matches)
      document.getElementById("cb-message-input")?.focus();
  }, [initialQuestion, requestId]);
  useEffect(() => {
    try {
      sessionStorage.setItem(
        "cb_messages",
        JSON.stringify(messages, (key, value) =>
          key === "sources" ? undefined : value,
        ),
      );
    } catch {
      /* Storage is optional. */
    }
  }, [messages]);
  useEffect(() => {
    let active = true;
    fetchSuggestions(language).then((result) => {
      if (active) setSuggestions(result);
    });
    return () => {
      active = false;
    };
  }, [language]);
  useEffect(() => {
    if (!retryAfter) return;
    const timer = setTimeout(
      () => setRetryAfter((value) => Math.max(0, value - 1)),
      1000,
    );
    return () => clearTimeout(timer);
  }, [retryAfter]);
  useEffect(() => () => abortRef.current?.abort(), []);

  const getSessionId = () => {
    if (!sessionRef.current) {
      try {
        sessionRef.current =
          sessionStorage.getItem("cb_session_id") || generateId();
        sessionStorage.setItem("cb_session_id", sessionRef.current);
      } catch {
        sessionRef.current = generateId();
      }
    }
    return sessionRef.current;
  };
  const switchLanguage = (lang: Language) => {
    setLanguage(lang);
    setErrorMsg(null);
    try {
      localStorage.setItem("cb_language", lang);
    } catch {
      /* Optional preference. */
    }
  };
  const toggleTheme = () => {
    setIsDark((value) => !value);
    try {
      localStorage.setItem("cb_theme", isDark ? "light" : "dark");
    } catch {
      /* Optional preference. */
    }
  };

  const handleSubmit = useCallback(
    (override?: string, retry = false) => {
      const text = (override ?? inputValue).trim();
      if (!text || text.length > 500 || isLoading || retryAfter > 0) return;
      setErrorMsg(null);
      const assistantId = generateId();
      activeRequest.current = assistantId;
      setMessages((prev) => {
        const lastUser = retry
          ? prev.findLastIndex((m) => m.role === "user")
          : -1;
        const history = lastUser >= 0 ? prev.slice(0, lastUser) : prev;
        return [
          ...history,
          {
            id: generateId(),
            role: "user",
            content: text,
            timestamp: new Date(),
          },
          {
            id: assistantId,
            role: "assistant",
            content: "",
            isStreaming: true,
            timestamp: new Date(),
          },
        ];
      });
      setInputValue("");
      setIsLoading(true);
      abortRef.current = streamChat(text, language, getSessionId(), {
        onToken: (token) => {
          if (activeRequest.current !== assistantId) return;
          setMessages((prev) =>
            prev.map((m) =>
              m.id === assistantId ? { ...m, content: m.content + token } : m,
            ),
          );
        },
        onSources: () => {},
        onMeta: (queryHash) =>
          setMessages((prev) =>
            prev.map((m) => (m.id === assistantId ? { ...m, queryHash } : m)),
          ),
        onError: (code, message) => {
          if (activeRequest.current !== assistantId) return;
          setMessages((prev) => prev.filter((m) => m.id !== assistantId));
          // Error bodies are untrusted diagnostics. Only product copy reaches the UI.
          if (code === "rate_limit_exceeded") {
            const seconds = Number(
              message.match(/^__retry:(\d+)__/)?.[1] || 60,
            );
            setRetryAfter(Math.min(300, Math.max(1, seconds)));
          } else {
            setErrorMsg(
              code === "validation_error"
                ? uk
                  ? "Спробуй переформулювати запитання — достатньо кількох речень."
                  : "Try rephrasing your question in a few sentences."
                : code === "timeout"
                  ? uk
                    ? "Відповідь зайняла більше часу, ніж очікувалося. Спробуймо ще раз."
                    : "The answer took longer than expected. Let’s try again."
                  : uk
                    ? "Зараз не вдається з’єднатися з помічником. Твоє запитання збережено — спробуй ще раз трохи пізніше."
                    : "We can’t reach the assistant right now. Your question is saved — please try again shortly.",
            );
          }
          setIsLoading(false);
        },
        onDone: () => {
          if (activeRequest.current !== assistantId) return;
          setMessages((prev) =>
            prev.map((m) =>
              m.id === assistantId ? { ...m, isStreaming: false } : m,
            ),
          );
          setIsLoading(false);
        },
      });
    },
    [inputValue, isLoading, retryAfter, language, uk],
  );

  const handleRetry = () => {
    const last = [...messages].reverse().find((m) => m.role === "user");
    if (last) handleSubmit(last.content, true);
  };
  const handleNewConversation = () => {
    activeRequest.current = "";
    abortRef.current?.abort();
    sessionRef.current = generateId();
    try {
      sessionStorage.setItem("cb_session_id", sessionRef.current);
    } catch {
      /* Optional storage. */
    }
    setMessages([]);
    setInputValue("");
    setIsLoading(false);
    setErrorMsg(null);
    setRetryAfter(0);
  };
  const handleStop = () => {
    activeRequest.current = "";
    abortRef.current?.abort();
    setMessages((prev) =>
      prev
        .filter((m) => !m.isStreaming || m.content)
        .map((m) => ({ ...m, isStreaming: false })),
    );
    setIsLoading(false);
  };
  const handleFeedback = (id: string, feedback: 1 | -1) =>
    setMessages((prev) =>
      prev.map((m) => (m.id === id ? { ...m, feedback } : m)),
    );
  const questions = suggestions.length
    ? suggestions
    : starters[language].map((question, id) => ({ id, question }));

  return (
    <div
      className={`cb-app ${embedded ? "cb-app--embedded" : "cb-app--workspace"}`}
      lang={language}
      data-theme={isDark ? "dark" : "light"}
    >
      {!embedded && <KnowledgeField variant="chat" />}
      <header className="cb-topbar">
        <div className="cb-topbar__inner">
          <div className="cb-brand">
            <img
              className="cb-monogram"
              src="/kai.svg"
              alt=""
              width="32"
              height="28"
            />
            <div>
              <div className="cb-brand__title">Kafedra.AI</div>
              <span className="cb-brand__subtitle">
                {uk ? "ПРОСТІР ДЛЯ ЗАПИТАНЬ" : "A SPACE FOR QUESTIONS"}
              </span>
            </div>
          </div>
          {!embedded && (
            <a
              className="cb-back-to-site"
              href="/"
              aria-label={uk ? "Повернутися на сайт" : "Back to website"}
            >
              <ArrowLeft size={15} />
              <span>{uk ? "Повернутися на сайт" : "Back to website"}</span>
            </a>
          )}
          <div className="cb-topbar__actions">
            <div
              className="cb-lang-switcher"
              role="group"
              aria-label="Language"
            >
              {(["uk", "en"] as const).map((lang) => (
                <button
                  key={lang}
                  className={`cb-lang-btn ${language === lang ? "cb-lang-btn--active" : ""}`}
                  onClick={() => switchLanguage(lang)}
                  aria-pressed={language === lang}
                >
                  {lang === "uk" ? "UA" : "EN"}
                </button>
              ))}
            </div>
            <span className="cb-toolbar-divider" aria-hidden="true" />
            <button
              className="cb-action-btn"
              onClick={handleNewConversation}
              aria-label={uk ? "Новий чат" : "New chat"}
              title={uk ? "Новий чат" : "New chat"}
            >
              <Plus size={18} />
              <span className="cb-hide-mobile">{uk ? "Новий" : "New"}</span>
            </button>
            <button
              className="cb-action-btn cb-theme"
              onClick={toggleTheme}
              aria-label={uk ? "Змінити тему" : "Toggle theme"}
            >
              {isDark ? <Sun size={16} /> : <Moon size={16} />}
            </button>
            {embedded && (
              <>
                <span
                  className="cb-toolbar-divider cb-panel-divider"
                  aria-hidden="true"
                />
                <a
                  className="cb-action-btn cb-expand"
                  href="/chat"
                  aria-label={
                    uk ? "Відкрити окрему сторінку чату" : "Open full chat"
                  }
                  title={uk ? "Окрема сторінка" : "Full page"}
                >
                  <ArrowUpRight size={17} />
                </a>
                <button
                  className="cb-action-btn cb-close"
                  onClick={onClose}
                  aria-label={uk ? "Закрити чат" : "Close chat"}
                  title={uk ? "Закрити чат" : "Close chat"}
                >
                  <X size={18} />
                </button>
              </>
            )}
          </div>
        </div>
      </header>
      <main className="cb-main">
        <div
          className={`cb-main__inner ${!messages.length ? "cb-main__inner--empty" : ""}`}
        >
          {!messages.length ? (
            <div className="cb-welcome">
              <div className="cb-welcome__heading">
                <h1>
                  {uk ? (
                    <>
                      Про що хочеш
                      <br />
                      <em>запитати?</em>
                    </>
                  ) : (
                    <>
                      What would you
                      <br />
                      <em>like to know?</em>
                    </>
                  )}
                </h1>
                <ChatSky />
              </div>
              <p className="cb-welcome__description">
                {uk
                  ? "Вступ, навчання та життя в Острозькій академії."
                  : "Admissions, courses and life at Ostroh Academy."}
              </p>
              <div className="cb-suggestions">
                <div className="cb-suggestions__label">
                  {uk ? "НАПРИКЛАД" : "FOR EXAMPLE"}
                  <span className="cb-rule-line" aria-hidden="true" />
                </div>
                {questions.map((item, index) => (
                  <button
                    key={item.id}
                    className="cb-suggestion-chip"
                    onClick={() => handleSubmit(item.question)}
                  >
                    <span className="cb-suggestion-number">
                      {String(index + 1).padStart(2, "0")}
                    </span>
                    <span>{item.question}</span>
                    <ArrowUpRight size={17} />
                  </button>
                ))}
              </div>
            </div>
          ) : (
            <>
              <div className="cb-conversation-label">
                <span>{uk ? "ТВІЙ ДІАЛОГ" : "YOUR CONVERSATION"}</span>
                <span aria-hidden="true" className="cb-rule-line" />
              </div>
              <MessageList
                messages={messages}
                isLoading={isLoading}
                lang={language}
                onFeedback={handleFeedback}
              />
            </>
          )}
          {retryAfter > 0 && (
            <div className="cb-rate-limit-banner" role="alert">
              <span className="cb-notice-index">i</span>
              <div>
                <strong>
                  {uk ? "Зробімо невелику паузу" : "Let’s take a short pause"}
                </strong>
                <p>
                  {uk
                    ? `Наступне запитання можна надіслати через ${retryAfter} с.`
                    : `You can send another question in ${retryAfter}s.`}
                </p>
              </div>
            </div>
          )}
          {errorMsg && (
            <div className="cb-error-banner" role="alert">
              <div className="cb-error-banner__heading">
                <span className="cb-notice-index">!</span>
                <strong>
                  {uk ? "Зв’язок перервався" : "Connection interrupted"}
                </strong>
                <button
                  className="cb-error-dismiss"
                  onClick={() => setErrorMsg(null)}
                  aria-label={uk ? "Закрити повідомлення" : "Dismiss message"}
                >
                  <X size={16} />
                </button>
              </div>
              <p className="cb-error-banner__content">{errorMsg}</p>
              <button className="cb-error-retry" onClick={handleRetry}>
                <RotateCcw size={13} />
                {uk ? "Повторити" : "Retry"}
                <ArrowRight size={14} />
              </button>
            </div>
          )}
        </div>
      </main>
      <footer className="cb-dock">
        <div className="cb-dock__inner">
          <MessageInput
            value={inputValue}
            onChange={setInputValue}
            onSubmit={() => handleSubmit()}
            isLoading={isLoading}
            language={language}
            blocked={retryAfter > 0}
            onStop={handleStop}
          />
          <div className="cb-bottomline">
            {!embedded && (
              <a href="/admin">
                {uk ? "Адміністрування" : "Administration"}{" "}
                <ArrowUpRight size={10} />
              </a>
            )}
            <span>
              {uk
                ? "Перевіряй важливу інформацію."
                : "Verify important information."}
            </span>
          </div>
        </div>
      </footer>
    </div>
  );
}
