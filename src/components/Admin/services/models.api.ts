import { api, ADMIN_BASE } from "./client";
import type { OpenRouterModelInfo, OpenRouterModelsResponse, OpenRouterSelectionMode } from "@/types/openrouter";

export const fetchAdminModels = (refresh = false) =>
  api<OpenRouterModelsResponse>(`${ADMIN_BASE}/models${refresh ? "?refresh=true" : ""}`);

export const saveAdminModelSelection = (payload: {
  selection_mode: OpenRouterSelectionMode;
  active_model_id?: string;
  vision_model_id?: string;
}) =>
  api<OpenRouterModelsResponse>(`${ADMIN_BASE}/models/selection`, {
    method: "PUT",
    body: JSON.stringify(payload),
  });

export const probeAdminModel = (modelId: string) =>
  api<{ model: OpenRouterModelInfo }>(`${ADMIN_BASE}/models/probe`, {
    method: "POST",
    body: JSON.stringify({ model_id: modelId }),
  });

