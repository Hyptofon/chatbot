import type { APIRoute } from "astro";
import { getSecret } from "astro:env/server";

// Vite has a development proxy; this route also supports the standalone Node build.
// The destination is server-configured, never supplied by the visitor.
const allowed = new Set(["chat/stream", "feedback", "suggestions", "models"]);
const unavailable = () =>
  Response.json({ error: "service_unavailable" }, { status: 503 });

export const ALL: APIRoute = async ({ request, params, url }) => {
  const path = params.path ?? "";
  if (!allowed.has(path))
    return Response.json({ error: "not_found" }, { status: 404 });
  const expected = ["chat/stream", "feedback"].includes(path) ? "POST" : "GET";
  if (request.method !== expected)
    return new Response(null, { status: 405, headers: { Allow: expected } });
  const rawBase = (
    getSecret("API_URL") ||
    import.meta.env.PUBLIC_API_URL ||
    "http://127.0.0.1:8280"
  ).trim();
  const base = /^https?:\/\//i.test(rawBase) ? rawBase : `http://${rawBase}`;
  try {
    const target = new URL(`/api/v1/${path}`, base);
    target.search = url.search;
    const upstream = await fetch(target, {
      method: request.method,
      headers: {
        "Content-Type": "application/json",
        Accept:
          path === "chat/stream" ? "text/event-stream" : "application/json",
      },
      body: request.method === "POST" ? await request.text() : undefined,
      signal: request.signal,
      redirect: "error",
    });
    const type = upstream.headers.get("content-type") || "";
    if (
      !type.includes("application/json") &&
      !type.includes("text/event-stream")
    ) {
      await upstream.body?.cancel();
      return unavailable();
    }
    const headers = new Headers({
      "Content-Type": type,
      "Cache-Control": "no-store",
      "X-Accel-Buffering": "no",
    });
    const retry = upstream.headers.get("retry-after");
    if (retry) headers.set("Retry-After", retry);
    return new Response(upstream.body, { status: upstream.status, headers });
  } catch {
    return unavailable();
  }
};
