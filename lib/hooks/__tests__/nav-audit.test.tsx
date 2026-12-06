// @vitest-environment-options {"url":"https://nav.example.com/"}
import React, { act, useEffect, type ReactNode } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useNavData, LOCAL_DATA_KEY } from '../use-nav-data';
import { useStorageConfig } from '../use-storage-config';
import { NavDataConflict, type ApiServerAdapter } from '@/lib/adapters/api-server-adapter';
import { createAdapter, STORAGE_CONFIG_KEY } from '@/lib/adapters/storage';
import { DEFAULT_DATA, type DataSchema } from '@/lib/types/types';
import { useUIStore } from '@/lib/stores';
import { SettingsDialog } from '@/components/nav/settings/settings-dialog';
import { API_DRAFT_KEY, clearSensitiveLocalData } from '@/lib/utils/local-cleanup';
import { toast } from 'sonner';

vi.mock('@/lib/adapters/storage', async (original) => ({
  ...await original<typeof import('@/lib/adapters/storage')>(),
  createAdapter: vi.fn(),
}));
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn(), info: vi.fn(), warning: vi.fn() } }));
const mounts = { add: 0 };
vi.mock('@/components/nav/settings/add-link-tab', () => ({
  AddLinkTab: ({ localData, setLocalData }: { localData: DataSchema; setLocalData: (data: DataSchema) => void }) => {
    useEffect(() => { mounts.add++; }, []);
    return <>
      <input aria-label="draft title" value={localData.settings.title}
        onChange={event => setLocalData({ ...localData, settings: { ...localData.settings, title: event.target.value } })} />
      <input aria-label="inline edit" data-inline-edit />
    </>;
  },
}));
vi.mock('@/components/nav/settings/manage-links-tab', () => ({ ManageLinksTab: () => null }));
vi.mock('@/components/nav/settings/general-tab', () => ({ GeneralTab: () => null }));

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<T>((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
}
function fixture(title = 'remote'): DataSchema {
  return { ...structuredClone(DEFAULT_DATA), settings: { ...DEFAULT_DATA.settings, title },
    categories: [{ id: 'cat', title: 'Bookmarks', icon: '', links: [{ id: 'link', title: 'Saved', url: 'https://example.com' }] }],
    notes: [{ id: 'note', title: 'Private', content: 'secret', updatedAt: 1 }],
    todos: [{ id: 'todo', text: 'Saved todo', completed: false, createdAt: 1 }] };
}
// GET /api/v1/data 的匿名响应：省略 todos/notes
function anonymous(title = 'remote'): DataSchema {
  const data: Partial<DataSchema> = fixture(title);
  delete data.todos;
  delete data.notes;
  return data as DataSchema;
}
const github = (path = 'data.json') => ({ type: 'github' as const, github: { token: 't', owner: 'o', repo: 'r', branch: 'main', path } });
let root: Root;
let container: HTMLDivElement;
let client: QueryClient;
let nav: ReturnType<typeof useNavData>;
let storage: ReturnType<typeof useStorageConfig>;
let apiETag: string;
const adapter = {
  load: vi.fn(), save: vi.fn(), testConnection: vi.fn(),
  loadSnapshot: vi.fn<ApiServerAdapter['loadSnapshot']>(),
  saveSnapshot: vi.fn<ApiServerAdapter['saveSnapshot']>(),
};

function Harness({ dialog = false }: { dialog?: boolean }) {
  const navState = useNavData([]);
  const storageState = useStorageConfig();
  useUIStore(state => state.authLoggedIn); // HomeContent 订阅登录态，翻转时重渲染并重新拉取
  useEffect(() => { nav = navState; storage = storageState; });
  return dialog ? <SettingsDialog data={navState.data} onSave={navState.handleSave} isSaving={navState.isSaving} dataReady={navState.isDataReady}
    hasUnsavedChanges={navState.hasUnsavedChanges} syncError={navState.syncError} uploadWallpaper={navState.uploadWallpaper} /> : null;
}
async function flush(milliseconds = 1) {
  await act(async () => { await vi.advanceTimersByTimeAsync(milliseconds); });
}
async function mount(children: ReactNode = <Harness />) {
  await act(async () => root.render(<QueryClientProvider client={client}>{children}</QueryClientProvider>));
  await flush();
}
function button(text: string) {
  const match = [...document.querySelectorAll('button')].find(item => item.textContent?.trim() === text);
  expect(match, `button ${text}`).toBeTruthy();
  return match!;
}
async function click(element: HTMLElement) {
  await act(async () => {
    element.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }));
    element.click();
  });
  await flush();
}
async function editTitle(value: string) {
  const input = document.querySelector<HTMLInputElement>('input[aria-label="draft title"]')!;
  expect(input).toBeTruthy();
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}
// 复刻 components/home-client.tsx 登录态翻转的处理
async function authFlip(loggedIn: boolean) {
  await act(async () => {
    const wasLoggedIn = useUIStore.getState().authLoggedIn;
    useUIStore.getState().setAuthStatus(loggedIn);
    client.removeQueries({ queryKey: ['navData'] });
    if (wasLoggedIn && !loggedIn) clearSensitiveLocalData();
  });
  await flush(10);
  await flush(10);
}
function keydown(target: Element, init: KeyboardEventInit) {
  return act(async () => { target.dispatchEvent(new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init })); });
}

beforeEach(() => {
  vi.clearAllMocks();
  vi.useFakeTimers();
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  localStorage.clear();
  sessionStorage.clear();
  useUIStore.setState({ deployMode: 'backend', backendAvailable: true, authLoggedIn: true, isSettingsOpen: false });
  adapter.load.mockReset().mockResolvedValue(fixture());
  adapter.save.mockReset().mockResolvedValue(true);
  apiETag = '"v1"';
  adapter.loadSnapshot.mockReset().mockImplementation(async () => ({
    data: await adapter.load(), etag: useUIStore.getState().authLoggedIn ? apiETag : '"public"',
  }));
  adapter.saveSnapshot.mockReset().mockImplementation(async (data, _base, etag, metadata) => {
    if (!useUIStore.getState().authLoggedIn) return null;
    if (etag !== apiETag) throw new NavDataConflict();
    if (!await adapter.save(data, metadata)) return null;
    adapter.load.mockResolvedValue(structuredClone(data));
    apiETag = `"v${adapter.saveSnapshot.mock.calls.length + 1}"`;
    return apiETag;
  });
  vi.mocked(createAdapter).mockReset().mockResolvedValue(adapter);
  client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: Infinity } } });
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
});
afterEach(async () => {
  await act(async () => root.unmount());
  client.clear();
  container.remove();
  vi.clearAllTimers();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
  vi.restoreAllMocks();
});

describe('nav audit: snapshot readiness and storage selection', () => {
  it('uses same-origin backend storage on an ordinary public domain only after backend detection', async () => {
    useUIStore.setState({ deployMode: 'unknown', backendAvailable: true });
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: false }));
    await mount();
    expect(window.location.hostname).toBe('nav.example.com');
    expect(storage.config).toBeNull();
    await act(async () => useUIStore.getState().setBackendAvailable(true));
    await flush();
    expect(storage.config).toEqual({ type: 'api-server', apiServer: { baseUrl: '', token: '' } });
    await act(async () => useUIStore.getState().setBackendAvailable(false));
    expect(storage.config?.type).toBe('api-server');
  });

  it('keeps explicit storage configuration and publishes corrections to mounted consumers', async () => {
    const github = { type: 'github' as const, github: { token: 'token', owner: 'owner', repo: 'repo', branch: 'main', path: 'data.json' } };
    localStorage.setItem(STORAGE_CONFIG_KEY, JSON.stringify(github));
    await mount();
    expect(storage.config).toEqual(github);
    await act(async () => storage.setConfig({ type: 'api-server', apiServer: { baseUrl: '', token: '' } }));
    await flush();
    expect(storage.config?.type).toBe('api-server');
    expect(JSON.parse(localStorage.getItem(STORAGE_CONFIG_KEY)!)).toEqual(storage.config);
  });

  it('rejects saves until the remote snapshot has loaded and been applied', async () => {
    const pending = deferred<DataSchema>();
    adapter.load.mockReturnValue(pending.promise);
    await mount();
    let saved: boolean | undefined;
    await act(async () => { saved = await nav.handleSave(nav.data); });
    expect(saved).toBe(false);
    expect(adapter.save).not.toHaveBeenCalled();
    await act(async () => pending.resolve(fixture()));
    await flush();
    expect(nav.data.categories[0].id).toBe('cat');
    await act(async () => { saved = await nav.handleSave(nav.data); });
    expect(saved).toBe(true);
    expect(adapter.save.mock.calls[0][0].categories[0].id).toBe('cat');
  });

  it('does not let a late static template overwrite a newly detected backend snapshot', async () => {
    const pending = deferred<{ ok: boolean; json: () => Promise<DataSchema> }>();
    useUIStore.setState({ deployMode: 'unknown' });
    vi.stubGlobal('fetch', vi.fn().mockReturnValue(pending.promise));
    await mount();
    await act(async () => useUIStore.getState().setBackendAvailable(true));
    await flush();
    expect(nav.data.settings.title).toBe('remote');
    await act(async () => pending.resolve({ ok: true, json: async () => fixture('late template') }));
    await flush();
    expect(nav.data.settings.title).toBe('remote');
  });

  it.each(['deployed', 'cached', 'remote'] as const)('normalizes %s wallpaper JSON once without changing uploaded URLs', async source => {
    vi.stubEnv('NEXT_PUBLIC_BASE_PATH', '/nav');
    const data = fixture();
    data.settings.wallpaper = '/wallpapers/default.webp';
    data.settings.wallpaperList = [
      '/wallpapers/default.webp', '/nav/wallpapers/already.webp',
      'https://cdn.example.com/uploads/custom.webp', '/uploads/custom.webp',
    ];
    if (source === 'remote') adapter.load.mockResolvedValue(data);
    else {
      useUIStore.setState({ deployMode: 'static' });
      vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => data }));
      if (source === 'cached') localStorage.setItem(LOCAL_DATA_KEY, JSON.stringify(data));
    }
    await mount();
    expect(nav.isDataReady).toBe(true);
    expect(nav.data.settings.wallpaper).toBe('/nav/wallpapers/default.webp');
    expect(nav.data.settings.wallpaperList).toEqual([
      '/nav/wallpapers/default.webp', '/nav/wallpapers/already.webp',
      'https://cdn.example.com/uploads/custom.webp', '/uploads/custom.webp',
    ]);
    if (source === 'deployed') expect(fetch).toHaveBeenCalledWith('/nav/data.json');
  });

  it('keeps PUT /data incremental deletion metadata without a replacement flag', async () => {
    await mount();
    const snapshot = { ...nav.data, categories: [], todos: [], notes: [] };
    await act(async () => { await nav.handleSave(snapshot); });
    expect(adapter.saveSnapshot).toHaveBeenCalledWith(snapshot, fixture(), '"v1"', {
      deletedCategoryIds: ['cat'], deletedTodoIds: ['todo'], deletedNoteIds: ['note'],
    });
  });
});

describe('nav audit: edits made during a save', () => {
  it.each(['success', 'false', 'error'] as const)('retains newer hook data and dirty state after an old %s result', async result => {
    const pending = deferred<boolean>();
    adapter.save.mockReturnValue(pending.promise);
    await mount();
    const snapshot = fixture('submitted');
    let saving!: Promise<boolean>;
    await act(async () => { saving = nav.handleSave(snapshot); });
    await flush();
    await act(async () => nav.setData({ ...nav.data, settings: { ...nav.data.settings, title: 'newer edit' } }));
    snapshot.settings.title = 'caller mutation';
    await act(async () => {
      if (result === 'error') pending.reject(new Error('old request failed'));
      else pending.resolve(result === 'success');
      await vi.advanceTimersByTimeAsync(result === 'error' ? 7100 : 1);
      await saving;
    });
    expect(nav.data.settings.title).toBe('newer edit');
    expect(nav.hasUnsavedChanges).toBe(true);
    expect(nav.syncError).toBe(false);
    expect(localStorage.getItem(LOCAL_DATA_KEY)).toBeNull();
    expect(localStorage.getItem('clean-nav-sync-data')).toBeNull();
    const draft = JSON.parse(sessionStorage.getItem(API_DRAFT_KEY)!);
    expect(draft.data.settings.title).toBe('newer edit');
    expect(draft.etag).toBe(result === 'success' ? '"v2"' : '"v1"');
  });
});

describe('nav audit: per-tab API drafts', () => {
  async function reloadTab() {
    await act(async () => root.unmount());
    client.clear();
    root = createRoot(container);
    await mount();
  }

  it('restores an unsaved edit after a same-tab reload with the same ETag', async () => {
    await mount();
    await act(async () => nav.setData(fixture('draft in this tab')));
    expect(localStorage.getItem(LOCAL_DATA_KEY)).toBeNull();
    expect(sessionStorage.getItem(API_DRAFT_KEY)).toContain('draft in this tab');

    await reloadTab();
    expect(nav.data.settings.title).toBe('draft in this tab');
    expect(nav.hasUnsavedChanges).toBe(true);
    expect(nav.syncError).toBe(false);
    expect(adapter.saveSnapshot).not.toHaveBeenCalled();
    await act(async () => { expect(await nav.handleSave(nav.data)).toBe(true); });
    expect(adapter.saveSnapshot.mock.calls[0][2]).toBe('"v1"');
    expect(sessionStorage.getItem(API_DRAFT_KEY)).toBeNull();
    expect(localStorage.getItem(LOCAL_DATA_KEY)).toBeNull();
  });

  it('does not retry or rebase a conflicting draft after a same-tab reload', async () => {
    await mount();
    await act(async () => nav.setData(fixture('uncommitted edit')));
    const savedDraft = sessionStorage.getItem(API_DRAFT_KEY);
    expect(savedDraft).toContain('uncommitted edit');

    adapter.load.mockResolvedValue(fixture('external update'));
    apiETag = '"external"';
    await act(async () => { expect(await nav.handleSave(nav.data)).toBe(false); });
    await flush(7100);
    expect(adapter.saveSnapshot).toHaveBeenCalledTimes(1);
    expect(adapter.saveSnapshot.mock.calls[0][2]).toBe('"v1"');
    expect(adapter.save).not.toHaveBeenCalled();
    expect(nav.syncError).toBe(true);

    await reloadTab();
    expect(nav.data.settings.title).toBe('external update');
    expect(nav.hasUnsavedChanges).toBe(false);
    expect(nav.syncError).toBe(true);
    await act(async () => { expect(await nav.handleSave(fixture('uncommitted edit'))).toBe(false); });
    expect(nav.data.settings.title).toBe('external update');
    expect(sessionStorage.getItem(API_DRAFT_KEY)).toBe(savedDraft);
    expect(localStorage.getItem(LOCAL_DATA_KEY)).toBeNull();
    expect(adapter.saveSnapshot).toHaveBeenCalledTimes(1);
  });
});

describe('nav audit: keyboard-opened settings', () => {
  it('blocks data editing but leaves storage correction accessible while loading or failed', async () => {
    const pending = deferred<DataSchema>();
    adapter.load.mockReturnValue(pending.promise);
    await mount(<Harness dialog />);
    await act(async () => useUIStore.getState().setSettingsOpen(true));
    await flush();
    expect(button('保存')).toBeDisabled();
    expect(document.querySelector('input[aria-label="draft title"]')).toBeNull();
    await click(button('云同步'));
    expect(document.querySelector('button[role="combobox"]')).toBeEnabled();
    expect(button('测试连接配置')).toBeEnabled();
    expect(button('恢复默认模板')).toBeDisabled();
    expect(button('清空所有书签')).toBeDisabled();
    await act(async () => { pending.reject(new Error('offline')); await vi.advanceTimersByTimeAsync(1100); });
    expect(button('保存')).toBeDisabled();
    expect(document.querySelector('button[role="combobox"]')).toBeEnabled();
  });

  it('initializes a shortcut-opened draft from the applied remote snapshot', async () => {
    const pending = deferred<DataSchema>();
    adapter.load.mockReturnValue(pending.promise);
    await mount(<Harness dialog />);
    await act(async () => useUIStore.getState().setSettingsOpen(true));
    await act(async () => pending.resolve(fixture('loaded title')));
    await flush();
    await flush();
    expect(document.querySelector<HTMLInputElement>('input[aria-label="draft title"]')?.value).toBe('loaded title');
    await click(button('保存'));
    expect(adapter.save.mock.calls[0][0].categories).toEqual(fixture().categories);
    expect(adapter.save.mock.calls[0][0].settings.title).toBe('loaded title');
  });

  it('keeps a draft edited during saving open and dirty without silently saving it again', async () => {
    const pending = deferred<boolean>();
    adapter.save.mockReturnValue(pending.promise);
    await mount(<Harness dialog />);
    await act(async () => useUIStore.getState().setSettingsOpen(true));
    await flush();
    await click(button('保存'));
    await editTitle('new draft');
    await act(async () => pending.resolve(true));
    await flush(405);
    expect(adapter.save).toHaveBeenCalledTimes(1);
    expect(useUIStore.getState().isSettingsOpen).toBe(true);
    expect(document.querySelector<HTMLInputElement>('input[aria-label="draft title"]')?.value).toBe('new draft');
    expect(button('保存并同步')).toBeEnabled();
    await click(button('保存并同步'));
    expect(adapter.save.mock.calls[1][0].settings.title).toBe('new draft');
    expect(useUIStore.getState().isSettingsOpen).toBe(false);
  });

  it('allows retry after a failed save and preserves the newest draft', async () => {
    const pending = deferred<boolean>();
    adapter.save.mockReturnValue(pending.promise);
    await mount(<Harness dialog />);
    await act(async () => useUIStore.getState().setSettingsOpen(true));
    await flush();
    await click(button('保存'));
    await editTitle('retry this draft');
    await act(async () => pending.resolve(false));
    await flush(405);
    expect(button('同步失败')).toBeEnabled();
    expect(document.querySelector<HTMLInputElement>('input[aria-label="draft title"]')?.value).toBe('retry this draft');
    adapter.save.mockResolvedValue(true);
    await click(button('同步失败'));
    expect(adapter.save.mock.calls[1][0].settings.title).toBe('retry this draft');
  });
});

describe('nav audit round 2: deletion baseline, anonymous payloads, load results', () => {
  it('lists deletions against this tab\'s own snapshot, not the LAST_SYNC another tab rewrote', async () => {
    await mount();
    const newer = fixture();
    newer.categories.push({ id: 'cat-b', title: 'From tab B', links: [] });
    newer.todos!.push({ id: 'todo-b', text: 'From tab B', completed: false, createdAt: 2 });
    newer.notes!.push({ id: 'note-b', title: 'Tab B', content: 'x', updatedAt: 2 });
    localStorage.setItem('clean-nav-sync-data', JSON.stringify(newer));
    await act(async () => { await nav.handleSave({ ...nav.data, todos: [] }); });
    expect(adapter.save.mock.calls[0][1]).toEqual({ deletedCategoryIds: [], deletedTodoIds: ['todo'], deletedNoteIds: [] });
    await flush(10);
    await act(async () => { await nav.handleSave({ ...nav.data, notes: [] }); });
    expect(adapter.save.mock.calls[1][1]).toEqual({ deletedCategoryIds: [], deletedTodoIds: [], deletedNoteIds: ['note'] });
  });

  it('treats an api-server payload without todos/notes as anonymous: no diff, no dirty flag', async () => {
    useUIStore.setState({ authLoggedIn: false });
    adapter.load.mockResolvedValue(anonymous());
    await mount();
    expect(nav.isDataReady).toBe(true);
    expect(nav.hasUnsavedChanges).toBe(false);
    expect(toast.info).not.toHaveBeenCalled();
    expect(nav.data.todos ?? []).toEqual([]);
    expect(nav.data.notes ?? []).toEqual([]);
    expect(sessionStorage.getItem(API_DRAFT_KEY)).toBeNull();
  });

  it('still merges unsaved local todos when an old cloud JSON lacks the arrays', async () => {
    useUIStore.setState({ deployMode: 'static', backendAvailable: false });
    localStorage.setItem(STORAGE_CONFIG_KEY, JSON.stringify(github()));
    localStorage.setItem(LOCAL_DATA_KEY, JSON.stringify(fixture()));
    adapter.load.mockResolvedValue(anonymous());
    await mount();
    expect(nav.data.todos?.map(todo => todo.id)).toEqual(['todo']);
    expect(nav.data.notes?.map(note => note.id)).toEqual(['note']);
  });

  it('drops in-memory notes and todos when the post-logout snapshot is anonymous', async () => {
    await mount();
    expect(nav.data.notes?.[0].content).toBe('secret');
    await act(async () => nav.handlePinLink(nav.data.categories[0].links[0]));
    expect(sessionStorage.getItem(API_DRAFT_KEY)).toContain('secret');
    adapter.load.mockResolvedValue(anonymous());
    await authFlip(false);
    await act(async () => nav.handlePinLink(nav.data.categories[0].links[0]));
    expect(nav.data.notes ?? []).toEqual([]);
    expect(nav.data.todos ?? []).toEqual([]);
    expect(localStorage.getItem(LOCAL_DATA_KEY)).toBeNull();
    expect(sessionStorage.getItem(API_DRAFT_KEY)).toBeNull();
  });
  it('applies a missing remote file so a new storage location becomes ready and can be initialized', async () => {
    localStorage.setItem(STORAGE_CONFIG_KEY, JSON.stringify(github('a.json')));
    const empty = { load: vi.fn().mockResolvedValue(null), save: vi.fn().mockResolvedValue(true) };
    vi.mocked(createAdapter).mockImplementation(async config => config.type === 'webdav' ? empty : adapter);
    await mount();
    await act(async () => storage.setConfig({ type: 'webdav', webdav: { url: 'https://dav.test', path: '/new.json' } }));
    await flush(10);
    expect(nav.isDataReady).toBe(true);
    let saved: boolean | undefined;
    await act(async () => { saved = await nav.handleSave(nav.data); });
    expect(saved).toBe(true);
    expect(empty.save.mock.calls[0][0].categories[0].id).toBe('cat');
  });

  it('keeps saving blocked and warns when the remote load fails', async () => {
    useUIStore.setState({ deployMode: 'static', backendAvailable: false });
    localStorage.setItem(STORAGE_CONFIG_KEY, JSON.stringify(github()));
    localStorage.setItem(LOCAL_DATA_KEY, JSON.stringify(fixture('stale local copy')));
    adapter.load.mockRejectedValue(new Error('rate limited'));
    await mount();
    await flush(1100);
    expect(nav.isDataReady).toBe(false);
    let saved: boolean | undefined;
    await act(async () => { saved = await nav.handleSave(nav.data); });
    expect(saved).toBe(false);
    expect(adapter.save).not.toHaveBeenCalled();
    expect(toast.error).toHaveBeenCalledWith(expect.any(String), expect.objectContaining({ id: 'nav-data-load-error', description: 'rate limited' }));
  });
});

describe('nav audit round 2: settings draft follows the snapshot it was built from', () => {
  async function openSettings() {
    await act(async () => useUIStore.getState().setSettingsOpen(true));
    await flush();
  }
  const draftTitle = () => document.querySelector<HTMLInputElement>('input[aria-label="draft title"]');

  it('rebuilds an untouched draft after first-time cloud setup instead of pushing the template', async () => {
    useUIStore.setState({ deployMode: 'static', backendAvailable: false });
    const template = { ...structuredClone(DEFAULT_DATA), categories: [{ id: 'tpl', title: 'Template', links: [] }] };
    vi.stubGlobal('fetch', vi.fn(async () => ({ ok: true, json: async () => structuredClone(template) })));
    adapter.load.mockResolvedValue({ ...fixture('my data'), categories: [{ id: 'real', title: 'Mine', links: [] }] });
    await mount(<Harness dialog />);
    await openSettings();
    await act(async () => storage.setConfig(github()));
    await flush(10);
    await flush(10);
    expect(draftTitle()?.value).toBe('my data');
    await click(button('保存并同步'));
    expect(adapter.save.mock.calls[0][0].categories.map((category: { id: string }) => category.id)).toContain('real');
  });
  it('blocks saving an edited draft when a storage switch brings entries it never saw', async () => {
    localStorage.setItem(STORAGE_CONFIG_KEY, JSON.stringify(github('a.json')));
    await mount(<Harness dialog />);
    await openSettings();
    await editTitle('edited before switch');
    adapter.load.mockResolvedValue({ ...fixture('B'), categories: [{ id: 'cat-b', title: 'Other', links: [] }] });
    await act(async () => storage.setConfig(github('b.json')));
    await flush(10);
    await flush(10);
    expect(nav.isDataReady).toBe(true);
    expect(button('保存并同步')).toBeDisabled();
    expect(document.body.textContent).toContain('请关闭后重新打开设置');
    await keydown(draftTitle()!, { key: 's', ctrlKey: true });
    expect(adapter.save).not.toHaveBeenCalled();
  });

  it('blocks an edited anonymous draft from wiping todos and notes after logging in', async () => {
    useUIStore.setState({ authLoggedIn: false });
    adapter.load.mockResolvedValue(anonymous());
    await mount(<Harness dialog />);
    await openSettings();
    await editTitle('anonymous edit');
    await keydown(draftTitle()!, { key: 's', ctrlKey: true });
    await flush(405);
    expect(adapter.saveSnapshot).not.toHaveBeenCalled();
    expect(sessionStorage.getItem(API_DRAFT_KEY)).toBeNull();
    expect(localStorage.getItem(LOCAL_DATA_KEY)).toBeNull();

    adapter.load.mockResolvedValue(fixture());
    await authFlip(true);
    expect(nav.data.todos?.map(todo => todo.id)).toEqual(['todo']);
    expect(nav.data.notes?.map(note => note.id)).toEqual(['note']);
    expect(document.body.textContent).toContain('请关闭后重新打开设置');
    await keydown(draftTitle()!, { key: 's', ctrlKey: true });
    expect(adapter.saveSnapshot).not.toHaveBeenCalled();
  });

  it('keeps the settings tabs mounted while the snapshot refreshes after a save', async () => {
    await mount(<Harness dialog />);
    await openSettings();
    const before = mounts.add;
    await act(async () => { await nav.handleSave(nav.data); });
    await flush(10);
    await flush(10);
    expect(adapter.load).toHaveBeenCalledTimes(2);
    expect(mounts.add).toBe(before);
  });

  it('keeps settings open on Esc in an inline editor and saves the draft on Ctrl+S', async () => {
    await mount(<Harness dialog />);
    await openSettings();
    const inline = document.querySelector<HTMLInputElement>('input[aria-label="inline edit"]')!;
    await act(async () => inline.focus());
    await keydown(inline, { key: 'Escape' });
    await flush(10);
    expect(useUIStore.getState().isSettingsOpen).toBe(true);
    await editTitle('saved with shortcut');
    await keydown(draftTitle()!, { key: 's', ctrlKey: true });
    await flush(10);
    expect(adapter.save.mock.calls[0][0].settings.title).toBe('saved with shortcut');
  });
});
