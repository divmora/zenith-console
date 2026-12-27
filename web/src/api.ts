// API client for /api/v1. Writes carry the session's CSRF token; a 401
// sends the browser to sign-in and back to the current page.

let csrf = "";

export function setCSRF(token: string) {
  csrf = token;
}

export class APIError extends Error {
  status: number;
  feature?: string;
  constructor(message: string, status: number, feature?: string) {
    super(message);
    this.status = status;
    this.feature = feature;
  }
}

export function signIn() {
  location.href = "/auth/login?next=" + encodeURIComponent(location.pathname + location.search);
}

export async function api<T = unknown>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = {};
  if (method !== "GET") headers["X-CSRF-Token"] = csrf;
  if (body !== undefined) headers["Content-Type"] = "application/json";
  const r = await fetch(path, { method, headers, cache: "no-store", body: body === undefined ? undefined : JSON.stringify(body) });
  if (r.status === 401) {
    signIn();
    throw new APIError("signed out", 401);
  }
  if (r.status === 204) return undefined as T;
  const text = await r.text();
  let data: any = {};
  try {
    data = text ? JSON.parse(text) : {};
  } catch {
    data = { error: text };
  }
  if (!r.ok) throw new APIError((data && data.error) || "HTTP " + r.status, r.status, data && data.feature);
  return data as T;
}

export const get = <T = unknown>(path: string) => api<T>("GET", path);
export const post = <T = unknown>(path: string, body?: unknown) => api<T>("POST", path, body);
export const put = <T = unknown>(path: string, body?: unknown) => api<T>("PUT", path, body);
export const patch = <T = unknown>(path: string, body?: unknown) => api<T>("PATCH", path, body);
export const del = <T = unknown>(path: string) => api<T>("DELETE", path);

// getText reads a plain-text endpoint (the diff).
export async function getText(path: string): Promise<string> {
  const r = await fetch(path, { cache: "no-store" });
  if (r.status === 401) {
    signIn();
    throw new APIError("signed out", 401);
  }
  if (!r.ok) throw new APIError("HTTP " + r.status, r.status);
  return r.text();
}
