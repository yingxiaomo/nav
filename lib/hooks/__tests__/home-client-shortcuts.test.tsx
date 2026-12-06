// @vitest-environment-options {"url":"https://nav.example.com/"}
import React, { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import HomeClient from '@/components/home-client';
import { createAdapter } from '@/lib/adapters/storage';
import { getRegisteredShortcuts } from '@/lib/hooks/use-keyboard-shortcuts';
import { DEFAULT_DATA, type DataSchema } from '@/lib/types/types';
import { useUIStore } from '@/lib/stores';

const captured: { grid?: Record<string, unknown>; search?: { onLocalSearch: (query: string) => void } } = {};
const ssh = vi.hoisted(() => ({ mounts: 0, unmounts: 0 }));
vi.mock('@/lib/adapters/storage', async (original) => ({
  ...await original<typeof import('@/lib/adapters/storage')>(),
  createAdapter: vi.fn(),
}));
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn(), info: vi.fn(), warning: vi.fn() } }));
vi.mock('@/components/ui/sonner', () => ({ Toaster: () => null }));
vi.mock('@/lib/hooks/use-backend-check', () => ({ useBackendCheck: () => {} }));
vi.mock('@/lib/hooks/use-auth-status', () => ({ useAuthStatus: () => {} }));
vi.mock('@/components/features/ssh-terminal', async () => {
  const { useEffect } = await import('react');
  return {
    SSHTerminalPanel: () => {
      useEffect(() => { ssh.mounts++; return () => { ssh.unmounts++; }; }, []);
      return <div data-testid="ssh-panel" />;
    },
  };
});
vi.mock('@/components/features/system-status-floater', () => ({ SystemStatusFloater: () => null }));
vi.mock('@/components/features/auth-setup-dialog', () => ({ AuthSetupDialog: () => null }));
vi.mock('@/components/features/features-launcher', () => ({ FeaturesLauncher: () => null }));
vi.mock('@/components/features/command-palette', () => ({ CommandPalette: () => null }));
vi.mock('@/components/nav/clock', () => ({ ClockWidget: () => null }));
vi.mock('@/components/nav/search-bar', () => ({
  // React 19 的 ref 是普通 prop，桩组件无需 forwardRef
  SearchBar: (props: { onLocalSearch: (query: string) => void }) => { captured.search = props; return null; },
}));
vi.mock('@/components/nav/link-grid', () => ({
  LinkGrid: (props: Record<string, unknown>) => { captured.grid = props; return null; },
}));
vi.mock('@/components/nav/settings/add-link-tab', () => ({
  AddLinkTab: ({ localData, setLocalData }: { localData: DataSchema; setLocalData: (data: DataSchema) => void }) => (
    <input aria-label="draft title" value={localData.settings.title}
      onChange={event => setLocalData({ ...localData, settings: { ...localData.settings, title: event.target.value } })} />
  ),
}));

const remote: DataSchema = { ...structuredClone(DEFAULT_DATA), settings: { ...DEFAULT_DATA.settings, title: 'remote' },
  categories: [{ id: 'cat', title: 'Bookmarks', links: [{ id: 'a', title: 'Saved', url: 'https://a.test' }, { id: 'b', title: 'Other', url: 'https://b.test' }] }] };
const adapter = { load: vi.fn(), save: vi.fn(), loadSnapshot: vi.fn(), saveSnapshot: vi.fn() };
let root: Root;
let container: HTMLDivElement;

async function waitFor(check: () => void) {
  for (let i = 0; ; i++) {
    try { check(); return; } catch (error) { if (i > 100) throw error; }
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 20)); });
  }
}
const button = (text: string) => [...document.querySelectorAll('button')].find(item => item.textContent?.trim() === text);
const keydown = (target: Element, init: KeyboardEventInit) =>
  act(async () => { target.dispatchEvent(new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init })); });
async function openSettings() {
  await act(async () => useUIStore.getState().setSettingsOpen(true));
  await waitFor(() => expect(document.querySelector('input[aria-label="draft title"]')).toBeTruthy());
}

beforeEach(async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  localStorage.clear();
  useUIStore.setState({ deployMode: 'backend', backendAvailable: true, authLoggedIn: true, isSettingsOpen: false, activePanel: null });
  sessionStorage.clear();
  adapter.load.mockReset().mockResolvedValue(structuredClone(remote));
  adapter.loadSnapshot.mockReset().mockResolvedValue({ data: structuredClone(remote), etag: '"old"' });
  adapter.save.mockReset().mockResolvedValue(true);
  adapter.saveSnapshot.mockReset().mockImplementation(async (data: DataSchema) => await adapter.save(data) ? '"new"' : null);
  vi.mocked(createAdapter).mockResolvedValue(adapter);
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root.render(<HomeClient initialWallpapers={[]} />));
  await waitFor(() => expect(captured.grid?.categories).toEqual(remote.categories));
});
afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  vi.unstubAllGlobals();
});

describe('home-client shortcuts and search wiring', () => {
  it('no longer registers meta+t or meta+n', () => {
    const keys = getRegisteredShortcuts().map(shortcut => shortcut.key);
    expect(keys).toContain('meta+s');
    expect(keys).not.toContain('meta+t');
    expect(keys).not.toContain('meta+n');
  });

  it('withholds link reordering while a local search filters the grid', async () => {
    expect(captured.grid?.onLinkReorder).toBeTypeOf('function');
    await act(async () => captured.search!.onLocalSearch('saved'));
    expect(captured.grid?.onLinkReorder).toBeUndefined();
    expect(captured.grid?.onReorder).toBeUndefined();
  });

  it('lets Radix close only the nested dialog on Esc and keeps settings open', async () => {
    await openSettings();
    await act(async () => button('云同步')!.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 })));
    await waitFor(() => expect(button('恢复默认模板')).toBeEnabled());
    await act(async () => button('恢复默认模板')!.click());
    await waitFor(() => expect(document.querySelectorAll('[role="dialog"], [role="alertdialog"]')).toHaveLength(2));
    await keydown(document.activeElement || document.body, { key: 'Escape' });
    await waitFor(() => expect(document.querySelectorAll('[role="dialog"], [role="alertdialog"]')).toHaveLength(1));
    expect(useUIStore.getState().isSettingsOpen).toBe(true);
  });

  it('saves the settings draft on Ctrl+S instead of the main data', async () => {
    await openSettings();
    const input = document.querySelector<HTMLInputElement>('input[aria-label="draft title"]')!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, 'draft only');
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
    await keydown(input, { key: 's', ctrlKey: true });
    await waitFor(() => expect(adapter.save).toHaveBeenCalled());
    expect(adapter.save).toHaveBeenCalledTimes(1);
    expect(adapter.save.mock.calls[0][0].settings.title).toBe('draft only');
  });

  it('still closes floating panels on Esc when settings is closed', async () => {
    await act(async () => useUIStore.getState().setActivePanel('todo'));
    await keydown(document.body, { key: 'Escape' });
    expect(useUIStore.getState().activePanel).toBeNull();
  });

  it('keeps the SSH panel mounted while hidden so open sessions survive', async () => {
    const hidden = () => !!document.querySelector('[data-testid="ssh-panel"]')!.closest('[hidden]');
    const mounts = ssh.mounts, unmounts = ssh.unmounts;
    expect(hidden()).toBe(true);
    await act(async () => useUIStore.getState().togglePanel('ssh'));
    expect(hidden()).toBe(false);
    await act(async () => useUIStore.getState().setActivePanel('todo'));
    expect(hidden()).toBe(true);
    await act(async () => useUIStore.getState().setActivePanel('ssh'));
    await keydown(document.body, { key: 'Escape' });
    expect(hidden()).toBe(true);
    expect([ssh.mounts - mounts, ssh.unmounts - unmounts]).toEqual([0, 0]);
  });
});
