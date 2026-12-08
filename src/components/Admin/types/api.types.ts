export interface AnalyticsSummary {
  total_queries: number;
  blocked_queries: number;
  positive_feedback: number;
  negative_feedback: number;
  avg_response_ms: number;
}

export interface DailyStat {
  date: string;
  total_queries: number;
  blocked_queries: number;
  avg_response_ms: number;
  positive_feedback: number;
  negative_feedback: number;
}

export interface TopQuery {
  query_text: string;
  count: number;
  language: string;
  last_seen: string;
}

export interface FeedbackStat {
  total: number;
  positive: number;
  negative: number;
  ratio: number;
}

export interface DocumentRecord {
  id: string;
  filename: string;
  doc_type: string;
  language: string;
  chunk_count: number;
  summary: string;
  uploaded_by: string;
  uploaded_at: string;
}

export interface AuditEntry {
  id: number;
  admin_email: string;
  action: string;
  target: string;
  ip: string;
  created_at: string;
}

export interface AuditResponse {
  entries: AuditEntry[];
  total: number;
  offset: number;
  limit: number;
}

export interface QueryRow {
  query_hash: string;
  query_text: string;
  language: string;
  response_ms: number;
  sources_cnt: number;
  feedback: number;
  is_blocked: number;
  created_at: string;
}

export interface PromptVariant {
  id: number;
  name: string;
  language: string;
  prompt_text: string;
  is_active: boolean;
  usage_count: number;
  avg_score: number;
}

export type Role = "super_admin" | "chatbot_admin";
export type AdminStatus = "active" | "disabled" | "pending";

export interface AdminUser {
  id: number;
  email: string;
  role: Role;
  status: AdminStatus;
}

export interface ReindexAllResult {
  status: string;
  count: number;
}
