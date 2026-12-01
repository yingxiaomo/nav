import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useBackendCheck } from '../use-backend-check';
import { useUIStore } from '@/lib/stores';

function Probe() {
  useBackendCheck();
  return null;
}

let root: Root;
let container: HTMLDivElement;
const fetchMock = vi.fn();

async function advance(milliseconds: number) {
  await act(async () => { await vi.advanceTimersByTimeAsync(milliseconds); });
}

beforeEach(async () => {
  vi.useFakeTimers();
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('fetch', fetchMock);
  fetchMock.mockReset();
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
});
afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  vi.clearAllTimers();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('useBackendCheck: deploy mode detection', () => {
  it('settles a pure static host as static within 2 seconds instead of the 15 second poll', async () => {
    useUIStore.setState({ deployMode: 'unknown', backendAvailable: true });
    // SPA 回退：200 + index.html
    fetchMock.mockResolvedValue({ ok: true, json: async () => { throw new SyntaxError('Unexpected token <'); } });
    await act(async () => root.render(<Probe />));
    await advance(1);
    expect(useUIStore.getState().deployMode).toBe('unknown');

    await advance(1500);
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(useUIStore.getState()).toMatchObject({ deployMode: 'static', backendAvailable: false });
  });

  it('keeps the 15 second debounce and fail-closed backend mode once the deploy mode is known', async () => {
    useUIStore.setState({ deployMode: 'backend', backendAvailable: true });
    fetchMock.mockRejectedValue(new TypeError('Failed to fetch'));
    await act(async () => root.render(<Probe />));
    await advance(2000);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(useUIStore.getState().backendAvailable).toBe(true);

    await advance(13000);
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(useUIStore.getState()).toMatchObject({ deployMode: 'backend', backendAvailable: false });
  });
});
