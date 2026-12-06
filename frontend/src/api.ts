export type Voice = {
  id: string;
  label: string;
  lang: string;
  zh: boolean;
};

export type VoiceCacheStat = {
  voice: string;
  label: string;
  files: number;
  bytes: number;
};

export type CacheStats = {
  files: number;
  bytes: number;
  voices: VoiceCacheStat[];
};

export type HistoryItem = {
  id: string;
  voice: string;
  label: string;
  text: string;
  bytes: number;
  updatedAt: string;
};

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message);
  }
}

export async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    ...init,
    headers: { ...(init?.body instanceof FormData ? {} : { "Content-Type": "application/json" }), ...init?.headers },
  });
  if (res.status === 401) {
    location.href = "/login?next=" + encodeURIComponent(location.pathname + location.search);
  }
  if (!res.ok) {
    const body = await res.json().catch(() => ({}));
    throw new ApiError(res.status, body.error ?? "请求失败");
  }
  return res.status === 204 ? (undefined as T) : res.json();
}

const base = "/api/tts";

export const api = {
  voices: () => request<Voice[]>(`${base}/voices`),
  cache: () => request<CacheStats>(`${base}/cache`),
  clearCache: (voice?: string) => request<void>(voice ? `${base}/cache?voice=${encodeURIComponent(voice)}` : `${base}/cache`, { method: "DELETE" }),
  history: (q?: string, voice?: string) => {
    const params = new URLSearchParams();
    if (q) params.set("q", q);
    if (voice) params.set("voice", voice);
    const qs = params.toString();
    return request<HistoryItem[]>(qs ? `${base}/history?${qs}` : `${base}/history`);
  },
  historyAudioUrl: (id: string, download?: boolean) =>
    `${base}/history/${encodeURIComponent(id)}/audio${download ? "?download=1" : ""}`,
  deleteHistory: (id: string) => request<void>(`${base}/history/${encodeURIComponent(id)}`, { method: "DELETE" }),
  clearHistory: () => request<void>(`${base}/history`, { method: "DELETE" }),
  async synthesize(voice: string, text: string): Promise<Blob> {
    const res = await fetch(`${base}/synthesize`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ voice, text }),
    });
    if (res.status === 401) {
      location.href = "/login?next=" + encodeURIComponent(location.pathname + location.search);
    }
    if (!res.ok) {
      const body = await res.json().catch(() => ({}));
      throw new ApiError(res.status, body.error ?? "合成失败");
    }
    return res.blob();
  },
};

export function errorText(err: unknown) {
  return err instanceof Error ? err.message : "操作失败";
}

export function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
  return `${(bytes / 1024 / 1024 / 1024).toFixed(2)} GB`;
}
