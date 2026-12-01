import { DataSchema, type LinkItem } from "../types/types";
import type { ApiServerSettings, StorageAdapter } from "./types";

export interface ApiServerSaveMetadata {
  deletedCategoryIds?: string[];
  deletedTodoIds?: string[];
  deletedNoteIds?: string[];
}

export class ApiServerAdapter implements StorageAdapter {
  private baseUrl: string;

  constructor(private config: ApiServerSettings) {
    let url = (config.baseUrl || "").trim();
    if (url && !/^https?:\/\//i.test(url)) url = `http://${url}`;
    this.baseUrl = url.replace(/\/+$/, '');
  }

  private async request(path: string, options?: RequestInit): Promise<Response> {
    const headers: Record<string, string> = {};
    if (options?.headers) {
      const h = options.headers;
      if (Array.isArray(h)) { for (const [k, v] of h) headers[k] = v; }
      else if ('forEach' in h && typeof h.forEach === 'function') { h.forEach((v: string, k: string) => { headers[k] = v; }); }
      else { Object.assign(headers, h as Record<string, string>); }
    }
    if (this.config.token) headers['Authorization'] = `Bearer ${this.config.token}`;
    if (!(options?.body instanceof FormData)) headers['Content-Type'] ??= 'application/json';
    const url = this.baseUrl ? `${this.baseUrl}${path}` : path;
    return fetch(url, { ...options, headers });
  }

  async load(): Promise<DataSchema> {
    const res = await this.request('/api/v1/data');
    // 401/5xx/SPA 回退的 HTML 都是加载失败：返回 null 会被当成"没有数据"，随后用本地旧数据覆盖后端
    if (!res.ok || !ApiServerAdapter.isJsonResponse(res)) {
      const body = await res.json().catch(() => null) as { message?: string } | null;
      throw new Error(body?.message || `后端数据加载失败 (${res.status})`);
    }
    return res.json() as Promise<DataSchema>;
  }

  /**
   * 响应必须是 JSON：SPA 回退的静态托管会把任意路径回退成 index.html
   * （200 + text/html），只看状态码会把失败误判为成功。
   */
  private static isJsonResponse(res: Response): boolean {
    return (res.headers.get('content-type') || '').includes('application/json');
  }

  async save(data: DataSchema, metadata?: ApiServerSaveMetadata): Promise<boolean> {
    const orderedLinks = (items: LinkItem[]): LinkItem[] => items.map((item, order) => ({
      ...item,
      order,
      ...(item.children ? { children: orderedLinks(item.children) } : {}),
    }));
    const payload: DataSchema & ApiServerSaveMetadata = {
      ...data,
      categories: data.categories.map((category, order) => ({
        ...category,
        order,
        links: orderedLinks(category.links),
      })),
    };
    for (const [field, deletedField] of [
      ['categories', 'deletedCategoryIds'], ['todos', 'deletedTodoIds'], ['notes', 'deletedNoteIds'],
    ] as const) {
      const items = payload[field];
      if (!Array.isArray(items)) continue;
      // 同一 id 只 upsert 一次，且不能同时删除；缺失数组不代表清空。
      const unique = [...new Map(items.map(item => [item.id, item])).values()];
      Object.assign(payload, { [field]: unique });
      if (metadata?.[deletedField]) {
        const ids = new Set(unique.map(item => item.id));
        payload[deletedField] = [...new Set(metadata[deletedField])].filter(id => !ids.has(id));
      }
    }
    try {
      const res = await this.request('/api/v1/data', { method: 'PUT', body: JSON.stringify(payload) });
      return res.ok && ApiServerAdapter.isJsonResponse(res);
    } catch (err) {
      console.warn('[ApiServerAdapter] save failed:', err);
      return false;
    }
  }

  async testConnection(): Promise<void> {
    const headers: Record<string, string> = {};
    if (this.config.token) headers['Authorization'] = `Bearer ${this.config.token}`;
    const url = this.baseUrl ? `${this.baseUrl}/api/v1/health` : '/api/v1/health';
    const res = await fetch(url, { headers });
    if (!res.ok || !ApiServerAdapter.isJsonResponse(res)) {
      throw new Error(`后端连接失败 (${res.status})`);
    }
  }

  async uploadFile(file: File, filename: string, onProgress?: (progress: number) => void): Promise<string> {
    const formData = new FormData();
    formData.append('file', file, filename);
    onProgress?.(30);
    const res = await this.request('/api/v1/upload', { method: 'POST', body: formData });
    onProgress?.(100);
    if (!res.ok) throw new Error('上传失败');
    const data = await res.json();
    return this.baseUrl ? new URL(data.url, `${this.baseUrl}/`).toString() : data.url;
  }
}
