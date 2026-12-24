export class APIError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message);
  }
}
export async function api<T>(path: string, options: RequestInit = {}): Promise<T> {
  const response = await fetch(`/admin/api${path}`, {
    ...options,
    cache: "no-store",
    headers: { "Content-Type": "application/json", "X-Gateway-Admin": "1", ...options.headers },
  });
  if (!response.ok) throw new APIError(response.status, await response.text());
  if (response.status === 204) return undefined as T;
  return response.json() as Promise<T>;
}
/** Owner is Admin plus providers (upstream credentials) and people's roles. */
export type Role = "owner" | "admin" | "viewer" | "none";
export const roleLabel: Record<Role, string> = {
  owner: "Owner",
  admin: "Admin",
  viewer: "Viewer",
  none: "No console",
};
export type Principal = {
  id: string;
  email: string;
  role: Role;
  can_read_payload: boolean;
  auth_mode: "disabled" | "oidc";
};
export type Key = {
  policy_name?: string;
  id: string;
  name: string;
  prefix: string;
  allowed_models: string[];
  rpm: number;
  concurrency: number;
  monthly_budget_microusd: number;
  revoked_at: string | null;
};
export type Policy = {
  name: string;
  allowed_models: string[];
  rpm: number;
  concurrency: number;
  monthly_budget_microusd: number;
  /** Connectors the matching identities may call through /v1/mcp. */
  allowed_connectors: string[];
};
/** An external tool server reached through /v1/mcp. The credential itself is never returned. */
/** A connector the gateway provides itself (email); it works once the configuration turns it on. */
export type BuiltinConnector = { name: string; configured: boolean };

export type Connector = {
  name: string;
  kind: "remote_mcp";
  url: string;
  enabled: boolean;
  credential_configured: boolean;
  /** shared: one stored token for everyone; per_user: each person connects their own account (OAuth). */
  auth: "shared" | "per_user";
  oauth_issuer: string;
  oauth_client_id: string;
  oauth_scopes: string;
  /** The header a shared credential is sent in; empty means Authorization: Bearer. */
  auth_header: string;
  connected_users: number;
  created_at: string;
  updated_at: string;
};
export type Model = {
  free?: boolean;
  adaptive?: boolean;
  cache_ttl_seconds?: number;
  fallbacks?: { alias: string; provider: string }[];
  provider: string;
  model: string;
  context_window_tokens?: number;
  quantization?: string;
  max_input_tokens: number;
  max_output_tokens: number;
  input_usd_per_million: number;
  output_usd_per_million: number;
  /** What the model accepts, for clients such as Ant Code; absent means not stated. */
  images?: boolean;
  pdf?: boolean;
  thinking?: boolean;
  thinking_budget?: number;
  default_max_tokens?: number;
  /** Ask the engine to skip reasoning on every request; see config.Model.DisableThinking. */
  disable_thinking?: boolean;
};
export type Catalog = {
  route_health?: Record<
    string,
    { state: "paused" | "probing" | "awaiting_probe"; retry_at: string }
  >;
  models: Record<string, Model>;
  providers: Record<
    string,
    {
      type: string;
      base_url: string;
      configured: boolean;
      source: "config" | "ui";
      engine_kind?: string;
      engine_node?: string;
    }
  >;
};
export type RequestLog = {
  id: string;
  key_id: string | null;
  model: string;
  provider: string;
  stream: boolean;
  state: string;
  http_status: number;
  input_tokens: number;
  output_tokens: number;
  cost_microusd: number;
  usage_status: string;
  started_at: string;
  finished_at: string | null;
  first_output_at: string | null;
  error_code: string;
};
export type CaptureEvent = {
  id: number;
  stage: string;
  attempt_id: string | null;
  payload_text: string;
  payload_base64: string;
  created_at: string;
};
export type Overview = {
  requests: number;
  completed: number;
  tokens: number;
  cost_microusd: number;
  estimated_requests: number;
};
/** Where a managed pool ran an attempt. */
export type ServedBy = {
  pool: string;
  replica: string;
  node: string;
  /** Missing when Queen did not start the process that answered. */
  operation?: string;
  /** Missing unless the machine proved the placement shortly before. */
  devices?: string[];
};
export type Attempt = {
  served_by?: ServedBy | null;
  id: string;
  request_id: string;
  ordinal: number;
  provider: string;
  model: string;
  state: string;
  http_status: number;
  started_at: string;
  finished_at: string | null;
};
export type RequestDetail = { request: RequestLog; attempts: Attempt[] };
export type AnalyticsRow = {
  name: string;
  id?: string;
  requests: number;
  errors: number;
  tokens: number;
  cost_microusd: number;
  p95_latency_ms: number | null;
};
export type AnalyticsPoint = {
  time: string;
  requests: number;
  errors: number;
  tokens: number;
  cost_microusd: number;
  p95_latency_ms: number | null;
};
export type Analytics = {
  since: string;
  until: string;
  summary: {
    requests: number;
    completed: number;
    running: number;
    errors: number;
    error_rate: number;
    tokens: number;
    cost_microusd: number;
    estimated_requests: number;
    cache_hits: number;
    p50_latency_ms: number | null;
    p95_latency_ms: number | null;
    p99_latency_ms: number | null;
    p95_ttft_ms: number | null;
    avg_ttft_ms: number | null;
  };
  series: AnalyticsPoint[];
  by_provider: {
    provider: string;
    attempts: number;
    failed: number;
    extra_attempts: number;
    p95_ms: number | null;
    latest_id: string | null;
    latest_state: string | null;
    latest_status: number | null;
  }[];
  issues: { code: string; latest_id: string; total: number }[];
  by_model: AnalyticsRow[];
  by_key: AnalyticsRow[];
};
export { money, milliseconds } from "./format";
