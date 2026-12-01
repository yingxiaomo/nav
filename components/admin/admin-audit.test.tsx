// @vitest-environment-options {"url":"https://nav.example.com/"}
import React, { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { toast } from 'sonner';
import { request, type ApiResult } from '@/lib/utils/api';
import type { ConfirmState } from '@/lib/types/monitor';
import { req } from './admin-tabs';
import TodosTab from './tabs/todos-tab';
import BookmarksTab from './tabs/bookmarks-tab';
import SettingsTab from './tabs/settings-tab';
import LogsTab from './tabs/logs-tab';
import GalleryTab from './tabs/gallery-tab';
import BackupTab from './tabs/backup-tab';

vi.mock('@/lib/utils/api', () => ({ request: vi.fn() }));
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

const ok = (data: unknown): ApiResult<unknown> => ({ ok: true, status: 200, data });
const fail = (status: number, data?: unknown): ApiResult<unknown> => ({ ok: false, status, data });
let routes: Record<string, ApiResult<unknown>>;
let root: Root;
let container: HTMLDivElement;

const call = (method: string, path: string) =>
  vi.mocked(request).mock.calls.find(([, p, o]) => p === path && (o?.method ?? 'GET') === method);
const sent = (method: string, path: string) => call(method, path)?.[2]?.body;
const button = (label: string) => [...container.querySelectorAll('button')]
  .find(b => b.getAttribute('aria-label') === label || b.textContent?.trim() === label)!;
// 等 mock 请求链和随后的 setState 全部落地
const settle = () => act(async () => { await new Promise(resolve => setTimeout(resolve, 0)); });
async function render(ui: React.ReactElement) {
  await act(async () => root.render(ui));
  await settle();
}
async function click(el: Element) {
  await act(async () => (el as HTMLElement).click());
  await settle();
}
const confirmSpy = () => vi.fn<(opts: Omit<ConfirmState, 'open'>) => void>();

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  routes = {};
  vi.mocked(request).mockReset();
  vi.mocked(request).mockImplementation((async (_base: unknown, path: string, opts: { method?: string } = {}) =>
    routes[`${opts.method ?? 'GET'} ${path}`] ?? ok({})) as typeof request);
  vi.mocked(toast.success).mockReset();
  vi.mocked(toast.error).mockReset();
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
});
afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  vi.unstubAllGlobals();
});

describe('admin audit: req error text', () => {
  it('puts the Chinese message into data.error and keeps the fallback for network failures', async () => {
    routes['GET /x'] = fail(429, { error: 'Too Many Requests', message: '请求过于频繁' });
    expect(await req('GET', '/x')).toEqual({ ok: false, status: 429, data: { error: '请求过于频繁', message: '请求过于频繁' } });
    routes['GET /y'] = fail(0);
    expect((await req('GET', '/y')).data).toEqual({ error: '无法连接后端' });
  });
});

describe('admin audit: row updates keep untouched fields', () => {
  it('toggling a todo sends its text and surfaces the failure message', async () => {
    routes['GET /api/v1/todos'] = ok([{ id: 't1', text: 'Buy milk', completed: false, createdAt: 1 }]);
    routes['PUT /api/v1/todos/t1'] = fail(500, { error: 'Internal Server Error', message: '服务器内部错误' });
    await render(<TodosTab />);
    await click(container.querySelector('input[type="checkbox"]')!);
    expect(sent('PUT', '/api/v1/todos/t1')).toEqual({ text: 'Buy milk', completed: true });
    expect(toast.error).toHaveBeenCalledWith('服务器内部错误');
  });

  it('editing a bookmark sends back its icon and description', async () => {
    routes['GET /api/v1/bookmarks'] = ok([{ id: 'b1', title: 'Old', url: 'https://a.example', icon: 'https://a.example/i.png', description: 'keep me' }]);
    routes['GET /api/v1/categories'] = ok([]);
    await render(<BookmarksTab showConfirm={confirmSpy()} />);
    await click(button('编辑书签'));
    await click(button('保存书签'));
    expect(sent('PUT', '/api/v1/bookmarks/b1')).toEqual({ title: 'Old', url: 'https://a.example', icon: 'https://a.example/i.png', description: 'keep me' });
  });

  it('saving the bot config keeps the loaded proxy address', async () => {
    const config = { token: 'tok', chat_id: '1,2', proxy_url: 'http://10.0.0.1:7890' };
    routes['GET /api/v1/settings/bot_config'] = ok({ value: JSON.stringify(config) });
    await render(<SettingsTab />);
    await click(button('保存 Bot 配置'));
    expect(JSON.parse((sent('PUT', '/api/v1/settings') as { bot_config: string }).bot_config)).toEqual(config);
  });
});

describe('admin audit: logs and destructive actions', () => {
  it('renders log lines as plain text without double escaping', async () => {
    routes['GET /api/v1/admin/logs?lines=300'] = ok({ lines: ['[ERROR] dial: <nil> & done'] });
    await render(<LogsTab />);
    expect(container.textContent).toContain('[ERROR] dial: <nil> & done');
    expect(container.textContent).not.toContain('&lt;');
  });

  it('asks for confirmation before deleting a gallery image', async () => {
    const showConfirm = confirmSpy();
    routes['GET /api/v1/admin/uploads'] = ok({ files: [{ name: 'a.png', size: 1, mtime: 1 }] });
    await render(<GalleryTab showConfirm={showConfirm} />);
    await click(button('删除图片'));
    expect(showConfirm).toHaveBeenCalledTimes(1);
    expect(call('DELETE', '/api/v1/admin/uploads/a.png')).toBeUndefined();
    await act(async () => { await showConfirm.mock.calls[0][0].onConfirm(); });
    expect(call('DELETE', '/api/v1/admin/uploads/a.png')).toBeDefined();
  });

  it('recovers both import buttons when the file is not valid JSON', async () => {
    const showConfirm = confirmSpy();
    await render(<BackupTab showConfirm={showConfirm} />);
    for (const input of container.querySelectorAll('input[type="file"]')) {
      Object.defineProperty(input, 'files', { value: [{ text: async () => '{not json' }] });
    }
    await click(button('恢复数据'));
    await click(button('恢复全量数据'));
    expect(showConfirm.mock.calls[0][0].description).toContain('合并');
    for (const [opts] of showConfirm.mock.calls) await act(async () => { await opts.onConfirm(); });
    expect(vi.mocked(request).mock.calls.filter(([, , o]) => o?.method === 'PUT' || o?.method === 'POST')).toEqual([]);
    expect(container.textContent).not.toContain('恢复中');
    expect(container.textContent?.match(/文件不是有效的 JSON/g)).toHaveLength(2);
  });

  it('resets site data by deleting every current id and reports the real result', async () => {
    const showConfirm = confirmSpy();
    routes['GET /api/v1/data'] = ok({
      settings: { title: 'Mine' }, pinnedLinks: [{ id: 'p1', title: 'P', url: 'https://p.example' }],
      categories: [{ id: 'c1', title: 'A', links: [] }, { id: 'c2', title: 'B', links: [] }],
      todos: [{ id: 't1', text: 'x', completed: false }], notes: [{ id: 'n1', title: 'n', content: '' }],
    });
    await render(<BackupTab showConfirm={showConfirm} />);
    await click(button('清空站点数据'));
    await act(async () => { await showConfirm.mock.calls[0][0].onConfirm(); });
    const body = sent('PUT', '/api/v1/data');
    expect(body).toMatchObject({ pinnedLinks: [], deletedCategoryIds: ['c1', 'c2'], deletedTodoIds: ['t1'], deletedNoteIds: ['n1'] });
    // 新契约下空数组不再清表，不能再依赖 categories: []
    expect(body).not.toHaveProperty('categories');
    expect(toast.success).toHaveBeenCalledWith('站点数据已清空');

    vi.mocked(toast.success).mockClear();
    routes['PUT /api/v1/data'] = fail(401, { error: 'Unauthorized', message: '未登录或会话已过期' });
    await act(async () => { await showConfirm.mock.calls[0][0].onConfirm(); });
    expect(toast.success).not.toHaveBeenCalled();
    expect(toast.error).toHaveBeenCalledWith('未登录或会话已过期');
  });
});
