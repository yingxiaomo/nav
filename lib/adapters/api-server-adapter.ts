import { DataSchema, type LinkItem } from "../types/types";
import type { ApiServerSettings, StorageAdapter } from "./types";
import { deepEqual } from '../utils/common';

export interface ApiServerSaveMetadata {
  deletedCategoryIds?: string[];
  deletedTodoIds?: string[];
  deletedNoteIds?: string[];
}

export class NavDataConflict extends Error {
  constructor() { super('服务器数据已更新，请先保留草稿，再重新加载最新数据'); }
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
    return (await this.loadSnapshot()).data;
  }

  async loadSnapshot(): Promise<{ data: DataSchema; etag: string | null }> {
    const res = await this.request('/api/v1/data', { cache: 'no-store' });
    // 401/5xx/SPA 回退的 HTML 都是加载失败：返回 null 会被当成"没有数据"，随后用本地旧数据覆盖后端
    if (!res.ok || !ApiServerAdapter.isJsonResponse(res)) {
      const body = await res.json().catch(() => null) as { message?: string } | null;
      throw new Error(body?.message || `后端数据加载失败 (${res.status})`);
    }
    return { data: await res.json() as DataSchema, etag: res.headers.get('ETag') };
  }

  /**
   * 响应必须是 JSON：SPA 回退的静态托管会把任意路径回退成 index.html
   * （200 + text/html），只看状态码会把失败误判为成功。
   */
  private static isJsonResponse(res: Response): boolean {
    return (res.headers.get('content-type') || '').includes('application/json');
  }

  async save(data: DataSchema, base?: { data: DataSchema; etag: string }): Promise<boolean> {
    return base ? !!await this.saveSnapshot(data, base.data, base.etag) : false;
  }

  async saveSnapshot(data: DataSchema, base: DataSchema, etag: string, metadata?: ApiServerSaveMetadata): Promise<string | null> {
    const orderedLinks = (items: LinkItem[]): LinkItem[] => items.map((item, order) => ({
      ...item,
      order,
      ...(item.children ? { children: orderedLinks(item.children) } : {}),
    }));
    const orderedCategories = (snapshot: DataSchema) => snapshot.categories.map((category, order) => ({
      ...category, order, links: orderedLinks(category.links),
    }));
    const payload: Record<string, unknown> = {};
    const settings = Object.fromEntries(Object.entries(data.settings).filter(([key, value]) =>
      !deepEqual(value, base.settings[key as keyof DataSchema['settings']]),
    ));
    if (Object.keys(settings).length) payload.settings = settings;
    if (!deepEqual(data.pinnedLinks ?? [], base.pinnedLinks ?? [])) payload.pinnedLinks = data.pinnedLinks ?? [];
    for (const [field, deletedField, items, previous] of [
      ['categories', 'deletedCategoryIds', orderedCategories(data), orderedCategories(base)],
      ['todos', 'deletedTodoIds', data.todos, base.todos],
      ['notes', 'deletedNoteIds', data.notes, base.notes],
    ] as const) {
      if (!items) continue;
      const unique = new Map(items.map(item => [item.id, item]));
      const old = new Map(previous?.map(item => [item.id, item]));
      const changed = [...unique.values()].filter(item => !deepEqual(item, old.get(item.id)));
      if (changed.length) payload[field] = changed;
      const deleted = (metadata?.[deletedField] ?? [...old.keys()]).filter(id => !unique.has(id));
      if (deleted.length) payload[deletedField] = [...new Set(deleted)];
    }
    const res = await this.request('/api/v1/data', {
      method: 'PUT', headers: { 'If-Match': etag }, body: JSON.stringify(payload),
    }).catch(() => null);
    if (res?.status === 412 || res?.status === 428) throw new NavDataConflict();
    return res?.ok && ApiServerAdapter.isJsonResponse(res) ? res.headers.get('ETag') : null;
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
