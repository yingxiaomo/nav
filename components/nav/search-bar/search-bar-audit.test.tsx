// @vitest-environment-options {"url":"https://nav.example.com/"}
import React, { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { SearchBar } from './index';
import { useUIStore } from '@/lib/stores';
import { request } from '@/lib/utils/api';
import { openExternalUrl } from '@/lib/utils/url';
import { STORAGE_CONFIG_KEY } from '@/lib/adapters/storage';

vi.mock('@/lib', () => ({
  useSearchHistory: () => ({ history: [], addSearch: vi.fn(), removeSearch: vi.fn(), clearHistory: vi.fn() }),
}));
vi.mock('@/lib/utils/api', () => ({ request: vi.fn() }));
vi.mock('@/lib/utils/url', async (original) => ({
  ...await original<typeof import('@/lib/utils/url')>(),
  openExternalUrl: vi.fn(),
}));
vi.mock('framer-motion', () => ({
  useReducedMotion: () => true,
  motion: { div: ({ children, className }: React.ComponentProps<'div'>) => <div className={className}>{children}</div> },
}));

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>(yes => { resolve = yes; });
  return { promise, resolve };
}
const response = (data: unknown) => ({ ok: true as const, status: 200, data });
let root: Root;
let container: HTMLDivElement;
let input: HTMLInputElement;
async function type(value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

beforeEach(async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  localStorage.clear();
  useUIStore.setState({ deployMode: 'backend', backendAvailable: true, authLoggedIn: true });
  vi.mocked(request).mockReset();
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root.render(<SearchBar />));
  input = container.querySelector('input')!;
});
afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  vi.unstubAllGlobals();
});

describe('nav audit: private search state', () => {
  it('clears cached private results on logout and cannot reveal them by refocusing', async () => {
    vi.mocked(request)
      .mockResolvedValueOnce(response({ suggestions: [] }))
      .mockResolvedValueOnce(response([{ title: 'Private note', type: 'note' }]));
    await type('private');
    expect(container.textContent).toContain('Private note');
    await act(async () => useUIStore.getState().setAuthStatus(false));
    expect(container.textContent).not.toContain('Private note');
    await act(async () => input.focus());
    expect(container.textContent).not.toContain('Private note');
  });

  it.each(['suggest', 'search'] as const)('discards an in-flight %s response even after logout/login in one render', async stage => {
    const pending = deferred<ReturnType<typeof response>>();
    if (stage === 'search') vi.mocked(request).mockResolvedValueOnce(response({ suggestions: [] }));
    vi.mocked(request).mockReturnValueOnce(pending.promise);
    await type('private');
    expect(request).toHaveBeenCalledTimes(stage === 'suggest' ? 1 : 2);
    await act(async () => {
      useUIStore.getState().setAuthStatus(false);
      useUIStore.getState().setAuthStatus(true);
    });
    await act(async () => pending.resolve(response(stage === 'suggest'
      ? { suggestions: ['Old private suggestion'] }
      : [{ title: 'Old private note', type: 'note' }])));
    expect(container.textContent).not.toContain('Old private');
    expect(request).toHaveBeenCalledTimes(stage === 'suggest' ? 1 : 2);
  });

  it('filters non-bookmark results from anonymous responses', async () => {
    await act(async () => useUIStore.getState().setAuthStatus(false));
    vi.mocked(request)
      .mockResolvedValueOnce(response({ suggestions: [] }))
      .mockResolvedValueOnce(response([
        { title: 'Visible bookmark', type: 'bookmark', url: 'https://example.com' },
        { title: 'Hidden note', type: 'note' },
        { title: 'Hidden todo', type: 'todo' },
      ]));
    await type('visible');
    expect(container.textContent).toContain('Visible bookmark');
    expect(container.textContent).not.toContain('Hidden');
  });

  it('invalidates in-flight search results when the storage configuration changes', async () => {
    const pending = deferred<ReturnType<typeof response>>();
    vi.mocked(request)
      .mockResolvedValueOnce(response({ suggestions: [] }))
      .mockReturnValueOnce(pending.promise);
    await type('private');
    await act(async () => {
      localStorage.setItem(STORAGE_CONFIG_KEY, JSON.stringify({ type: 'api-server', apiServer: { baseUrl: 'https://other.example.com', token: '' } }));
      window.dispatchEvent(new Event('storage'));
    });
    await act(async () => pending.resolve(response([{ title: 'Previous backend note', type: 'note' }])));
    expect(container.textContent).not.toContain('Previous backend note');
  });
});

describe('nav audit: submitting an auto-selected global result', () => {
  // 无历史、无顶层书签命中、网络建议为空时，首项就是被默认选中的全局结果
  async function submitWithGlobal(result: Record<string, unknown>) {
    vi.mocked(openExternalUrl).mockClear();
    vi.mocked(request)
      .mockResolvedValueOnce(response({ suggestions: [] }))
      .mockResolvedValueOnce(response([result]));
    await type('nested');
    expect(container.textContent).toContain(String(result.title));
    await act(async () => {
      container.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
    });
  }

  it('opens the url of the selected global result', async () => {
    await submitWithGlobal({ title: 'Nested bookmark', type: 'bookmark', url: 'https://nested.example.com/' });
    expect(openExternalUrl).toHaveBeenCalledWith('https://nested.example.com/');
  });

  it('searches the typed query when the selected global result has no url', async () => {
    await submitWithGlobal({ title: 'Nested note', type: 'note' });
    expect(openExternalUrl).toHaveBeenCalledWith('https://www.google.com/search?q=nested');
  });
});
