import { api, ADMIN_BASE, clearToken, setToken } from "./client";
import type {
  AnalyticsSummary,
  DailyStat,
  TopQuery,
  FeedbackStat,
  AuditResponse,
  QueryRow,
  PromptVariant,
  AdminUser,
} from "../types/api.types";

export const loginWithPassword = async (
  password: string,
): Promise<{ token: string; user: AdminUser }> => {
  const res = await api<{ token: string; user: AdminUser }>(
    `${ADMIN_BASE}/auth/login`,
    {
      method: "POST",
      body: JSON.stringify({ password }),
    },
  );
  if (!res.token) throw new Error("Не вдалося увійти");
  setToken(res.token);
  return res;
};

export const logout = async (): Promise<void> => {
  try {
    await api<unknown>(`${ADMIN_BASE}/auth/logout`, { method: "POST" });
  } finally {
    clearToken();
  }
};

export const fetchMe = () => api<AdminUser>(`${ADMIN_BASE}/me`);

export const fetchSummary = (days = 30) =>
  api<AnalyticsSummary>(`${ADMIN_BASE}/analytics/summary?days=${days}`);
export const fetchDaily = (days = 30) =>
  api<DailyStat[]>(`${ADMIN_BASE}/analytics/daily?days=${days}`);
export const fetchTopQueries = (days = 30, limit = 10) =>
  api<TopQuery[]>(
    `${ADMIN_BASE}/analytics/top-queries?days=${days}&limit=${limit}`,
  );
export const fetchFeedback = (days = 30) =>
  api<FeedbackStat>(`${ADMIN_BASE}/analytics/feedback?days=${days}`);

export const fetchAudit = (offset = 0, limit = 5) =>
  api<AuditResponse>(`${ADMIN_BASE}/audit?offset=${offset}&limit=${limit}`);

export const fetchQueries = (days = 30, limit = 50) =>
  api<QueryRow[]>(`${ADMIN_BASE}/queries?days=${days}&limit=${limit}`);

export const fetchPrompts = () => api<PromptVariant[]>(`${ADMIN_BASE}/prompts`);
export const createPrompt = (prompt: Partial<PromptVariant>) =>
  api<unknown>(`${ADMIN_BASE}/prompts`, {
    method: "POST",
    body: JSON.stringify(prompt),
  });
export const togglePromptActive = (id: number, isActive: boolean) =>
  api<unknown>(`${ADMIN_BASE}/prompts/${id}/active`, {
    method: "PATCH",
    body: JSON.stringify({ is_active: isActive }),
  });
export const updatePrompt = (id: number, promptText: string) =>
  api<unknown>(`${ADMIN_BASE}/prompts/${id}`, {
    method: "PATCH",
    body: JSON.stringify({ prompt_text: promptText }),
  });
export const deletePrompt = (id: number) =>
  api<unknown>(`${ADMIN_BASE}/prompts/${id}`, {
    method: "DELETE",
  });
