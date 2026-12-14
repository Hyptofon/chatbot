/**
 * @module Chat/api
 * Public-facing API layer for the chat widget.
 * Handles SSE streaming (streamChat), feedback submission, and suggestions.
 * Base URL is set via the PUBLIC_API_URL env variable.
 */
const getApiBase = (): string => {
  let url = "";
  if (typeof import.meta !== "undefined" && import.meta.env?.PUBLIC_API_URL) {
    url = (import.meta.env.PUBLIC_API_URL as string).trim();
  }
  if (
    typeof window !== "undefined" &&
    window.location.protocol === "https:" &&
    url.startsWith("http://")
  ) {
    return "";
  }
  return url || (typeof window !== "undefined" ? "" : "http://localhost:8280");
};
const API_BASE = getApiBase();

/** Supported UI and chat languages. */
export type Language = "uk" | "en";
import type { OpenRouterModelsResponse } from "@/types/openrouter";

/**
 * A RAG source document reference returned by the backend in the SSE `sources` event.
 * @property document_name - Original filename from the knowledge base.
 * @property score         - Cosine similarity score (0–1).
 * @property page_number   - Chunk sequence number within the document.
 */
export interface Source {
  document_name: string;
  score: number;
  page_number: number;
}

/**
 * Payload for the POST /api/v1/feedback endpoint.
 * @property query_hash - SHA-256 prefix returned in the SSE `meta` event.
 * @property feedback   - +1 for positive, -1 for negative.
 */
export interface FeedbackPayload {
  query_hash: string;
  feedback: 1 | -1;
}

/**
 * Callbacks for the SSE streaming session opened by {@link streamChat}.
 * @property onToken   - Called for each streamed text token.
 * @property onSources - Called once when the `sources` SSE event arrives.
 * @property onMeta    - Called once with the query_hash for feedback submission.
 * @property onError   - Called on network error, rate-limit, or backend error.
 * @property onDone    - Called when the `[DONE]` sentinel is received.
 */
export interface StreamCallbacks {
  onToken: (token: string) => void;
  onSources: (sources: Source[]) => void;
  onMeta: (queryHash: string) => void;
  onError: (code: string, message: string) => void;
  onDone: () => void;
}

/**
 * Opens an SSE stream to POST /api/v1/chat/stream.
 * Uses fetch + ReadableStream (not EventSource) because EventSource doesn't
 * support POST bodies.
 * Returns an AbortController so the caller can cancel the stream.
 */
export function streamChat(
  message: string,
  language: Language,
  sessionId: string,
  callbacks: StreamCallbacks,
  model?: string,
): AbortController {
  const controller = new AbortController();

  (async () => {
    let timeoutId: ReturnType<typeof setTimeout> | undefined;
    let timedOut = false;
    let finished = false;
    const resetTimeout = () => {
      clearTimeout(timeoutId);
      timeoutId = setTimeout(() => {
        timedOut = true;
        controller.abort();
      }, 45000);
    };
    try {
      resetTimeout();
      const payloadBody: Record<string, string> = {
        message,
        language,
        session_id: sessionId,
      };
      if (model && model.trim()) {
        payloadBody.model = model.trim();
      }
      const res = await fetch(`${API_BASE}/api/v1/chat/stream`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payloadBody),
        signal: controller.signal,
      });

      if (!res.ok || !res.body) {
        const body = await res.text();
        // HTML error pages and upstream diagnostics must never become UI copy.
        let errMsg = "The assistant is temporarily unavailable.";
        let errCode = "service_unavailable";

        if (res.status === 429) {
          errCode = "rate_limit_exceeded";
          errMsg = "__retry:60__Rate limit exceeded. Please try again later.";
        } else if (body.length <= 16384 && !body.trimStart().startsWith("<")) {
          const payload = body.match(/data: (\{.*?\})/)?.[1] ?? body;
          if (payload) {
            try {
              const parsed = JSON.parse(payload);
              if (parsed.error === "validation_error")
                errCode = "validation_error";
            } catch {}
          }
        }

        callbacks.onError(errCode, errMsg);
        return;
      }

      if (!res.headers.get("content-type")?.includes("text/event-stream")) {
        await res.body.cancel();
        callbacks.onError("service_unavailable", "Expected an event stream.");
        return;
      }

      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buffer = "";
      let currentEvent = "message";

      const processLine = (line: string) => {
        if (finished) return;
        if (line === "") {
          currentEvent = "message";
          return;
        }
        if (line.startsWith(":")) {
          // SSE keepalive comment keeps stream alive without emitting tokens.
          return;
        }
        if (line.startsWith("event: ")) {
          currentEvent = line.slice(7).trim();
          return;
        }
        if (!line.startsWith("data: ")) {
          return;
        }

        const data = line.slice(6);
        if (data === "[DONE]") {
          finished = true;
          callbacks.onDone();
          return;
        }

        if (currentEvent === "sources") {
          try {
            const parsed = JSON.parse(data);
            if (Array.isArray(parsed)) {
              callbacks.onSources(parsed as Source[]);
            }
          } catch {}
          return;
        }
        if (currentEvent === "meta") {
          try {
            const parsed = JSON.parse(data);
            if (parsed?.query_hash) {
              callbacks.onMeta(parsed.query_hash);
            }
          } catch {}
          return;
        }
        if (currentEvent === "error") {
          finished = true;
          try {
            const parsed = JSON.parse(data);
            if (parsed?.error) {
              callbacks.onError(
                parsed.error,
                parsed.error === "rate_limit_exceeded"
                  ? `__retry:${Math.min(300, Math.max(1, Number(parsed.retry_after_seconds) || 60))}__`
                  : "The assistant could not complete the request.",
              );
              return;
            }
          } catch {}
          callbacks.onError(
            "stream_error",
            "The assistant could not complete the request.",
          );
          return;
        }

        callbacks.onToken(data.replace(/\\n/g, "\n"));
      };

      resetTimeout();

      while (true) {
        const { done, value } = await reader.read();
        resetTimeout();
        if (done) {
          clearTimeout(timeoutId);
          buffer += decoder.decode();
          if (buffer.trim() !== "") {
            for (const rem of buffer.split("\n")) {
              processLine(rem.replace(/\r$/, ""));
            }
          }
          break;
        }

        buffer += decoder.decode(value, { stream: true });
        const lines = buffer.split("\n");
        buffer = lines.pop() ?? "";

        for (const rawLine of lines) {
          processLine(rawLine.replace(/\r$/, ""));
        }
        if (finished) {
          await reader.cancel();
          break;
        }
      }
      if (!finished)
        callbacks.onError(
          "network_error",
          "The response ended unexpectedly. Please try again.",
        );
    } catch (err) {
      if (timedOut) {
        callbacks.onError("timeout", "Network connection timed out.");
      } else if ((err as Error).name !== "AbortError") {
        callbacks.onError("network_error", (err as Error).message);
      }
    } finally {
      clearTimeout(timeoutId);
    }
  })();

  return controller;
}

/**
 * Submits a thumbs-up or thumbs-down rating for an assistant message.
 * Calls POST /api/v1/feedback.
 *
 * @param payload - Query hash and feedback value (+1 / -1).
 * @throws If the server responds with a non-2xx status.
 */
export async function submitFeedback(payload: FeedbackPayload): Promise<void> {
  const res = await fetch(`${API_BASE}/api/v1/feedback`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  if (!res.ok) {
    throw new Error(`Feedback submission failed: ${res.status}`);
  }
}

/**
 * A suggested starter question displayed as chip buttons before the first message.
 * @property id       - SQLite row ID.
 * @property question - Question text shown to the user.
 * @property language - Language of the question.
 * @property is_auto  - True if generated automatically from analytics.
 * @property priority - Sorting priority (lower = higher priority).
 */
export interface SuggestedQuestion {
  id: number;
  question: string;
  language: Language;
  is_auto: boolean;
  priority: number;
}

/**
 * Fetches up to 3 suggested questions from GET /api/v1/suggestions.
 * Returns an empty array on error (network failures are non-fatal).
 *
 * @param language - Filter suggestions by language.
 */
export async function fetchSuggestions(
  language: Language,
): Promise<SuggestedQuestion[]> {
  try {
    const res = await fetch(
      `${API_BASE}/api/v1/suggestions?lang=${language}&limit=3`,
    );
    if (!res.ok) return [];
    return (await res.json()) as SuggestedQuestion[];
  } catch (err) {
    console.error("Failed to fetch suggestions", err);
    return [];
  }
}

/**
 * Fetches OpenRouter model catalog metadata and live health/vision capabilities
 * from GET /api/v1/models.
 */
export async function fetchPublicModels(): Promise<OpenRouterModelsResponse | null> {
  try {
    const res = await fetch(`${API_BASE}/api/v1/models`);
    if (!res.ok) return null;
    return (await res.json()) as OpenRouterModelsResponse;
  } catch (err) {
    console.error("Failed to fetch public models", err);
    return null;
  }
}
