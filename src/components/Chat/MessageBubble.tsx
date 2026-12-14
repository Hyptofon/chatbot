import { useEffect, useRef, useState } from "react";
import { Check, Copy, ThumbsDown, ThumbsUp } from "lucide-react";
import ReactMarkdown from "react-markdown";
import { submitFeedback } from "./api";
import type { ChatMessage } from "./types";

export function MessageBubble({
  message,
  lang = "uk",
  onFeedback,
}: {
  message: ChatMessage;
  lang?: "uk" | "en";
  onFeedback: (id: string, value: 1 | -1) => void;
}) {
  const user = message.role === "user";
  const uk = lang === "uk";
  const [copied, setCopied] = useState(false);
  const [feedbackError, setFeedbackError] = useState(false);
  const [rating, setRating] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(message.content);
      setCopied(true);
      timer.current = setTimeout(() => setCopied(false), 2000);
    } catch {
      /* Clipboard may be disabled by the browser. */
    }
  };
  const feedback = async (value: 1 | -1) => {
    if (message.feedback != null || rating || !message.queryHash) return;
    setRating(true);
    setFeedbackError(false);
    try {
      await submitFeedback({ query_hash: message.queryHash, feedback: value });
      onFeedback(message.id, value);
    } catch {
      setFeedbackError(true);
    } finally {
      setRating(false);
    }
  };
  return (
    <article className={`cb-message cb-message--${message.role}`}>
      <div className="cb-message__byline">
        <span className="cb-author-mark" aria-hidden="true">
          {user ? "↗" : <img src="/kai.svg" width="20" height="18" alt="" />}
        </span>
        <span>{user ? (uk ? "Ти" : "You") : "Kafedra.AI"}</span>
        {!user && message.isStreaming && (
          <span className="cb-writing-label">
            {uk ? "формує відповідь" : "writing"}
          </span>
        )}
      </div>
      <div className="cb-message__text">
        {user ? (
          <p>{message.content}</p>
        ) : (
          <>
            <ReactMarkdown>{message.content}</ReactMarkdown>
            {message.isStreaming && !message.content ? (
              <div className="cb-thinking" role="status">
                <span className="cb-pulse" aria-hidden="true">
                  {Array.from({ length: 12 }, (_, i) => (
                    <i key={i} style={{ animationDelay: -i * 0.125 + "s" }} />
                  ))}
                </span>
                <span>
                  {uk
                    ? "Шукаю в базі знань академії"
                    : "Looking through the academy’s knowledge base"}
                </span>
              </div>
            ) : (
              message.isStreaming && (
                <span className="cb-cursor" aria-hidden="true" />
              )
            )}
          </>
        )}
      </div>
      {!user && !message.isStreaming && message.content && (
        <div className="cb-message__footer">
          <button
            className="cb-feedback__copy"
            onClick={copy}
            aria-label={uk ? "Копіювати" : "Copy"}
            title={uk ? "Копіювати відповідь" : "Copy answer"}
          >
            {copied ? <Check size={13} /> : <Copy size={13} />}
            <span aria-live="polite">
              {copied
                ? uk
                  ? "Скопійовано"
                  : "Copied"
                : uk
                  ? "Копіювати"
                  : "Copy"}
            </span>
          </button>
          {message.queryHash && (
            <div className="cb-feedback">
              <span className="cb-feedback__label">
                {message.feedback
                  ? uk
                    ? "Дякуємо"
                    : "Thank you"
                  : uk
                    ? "Корисно?"
                    : "Helpful?"}
              </span>
              <button
                className={`cb-feedback__btn ${message.feedback === 1 ? "is-rated" : ""}`}
                disabled={message.feedback != null || rating}
                onClick={() => feedback(1)}
                aria-label={
                  uk ? "Позначити відповідь як корисну" : "Mark as helpful"
                }
              >
                <ThumbsUp size={13} />
              </button>
              <button
                className={`cb-feedback__btn ${message.feedback === -1 ? "is-rated" : ""}`}
                disabled={message.feedback != null || rating}
                onClick={() => feedback(-1)}
                aria-label={
                  uk
                    ? "Позначити відповідь як некорисну"
                    : "Mark as not helpful"
                }
              >
                <ThumbsDown size={13} />
              </button>
            </div>
          )}
          {feedbackError && (
            <span className="cb-feedback-error" role="status">
              {uk ? "Не вдалося зберегти оцінку" : "Could not save feedback"}
            </span>
          )}
        </div>
      )}
    </article>
  );
}
