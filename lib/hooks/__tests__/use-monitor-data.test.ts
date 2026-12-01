import { act, createElement, useEffect } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useMonitorData } from '../use-monitor-data';

const { useMonitorConfigMock } = vi.hoisted(() => ({ useMonitorConfigMock: vi.fn() }));
vi.mock('../use-monitor-config', () => ({ useMonitorConfig: useMonitorConfigMock }));

let root: Root;
let container: HTMLDivElement;
let result: ReturnType<typeof useMonitorData>;

function Harness() {
  const value = useMonitorData();
  useEffect(() => { result = value; });
  return null;
}

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  container = document.createElement('div');
  root = createRoot(container);
});

afterEach(async () => {
  await act(async () => root.unmount());
  vi.restoreAllMocks();
  useMonitorConfigMock.mockReset();
  vi.unstubAllGlobals();
});

describe('useMonitorData', () => {
  it('does not query an inactive backend', async () => {
    useMonitorConfigMock.mockReturnValue({ baseUrl: null, authHeaders: {}, isActive: false });
    const fetchMock = vi.spyOn(globalThis, 'fetch');
    await act(async () => root.render(createElement(Harness)));
    expect(fetchMock).not.toHaveBeenCalled();
    expect(result.targets).toEqual([]);
  });

  it('uses configured authentication and discards responses from a previous backend', async () => {
    useMonitorConfigMock.mockReturnValue({
      baseUrl: 'https://first.test', authHeaders: { Authorization: 'Bearer first' }, isActive: true,
    });
    let resolveOld!: (response: Response) => void;
    const fetchMock = vi.spyOn(globalThis, 'fetch')
      .mockImplementationOnce(() => new Promise<Response>(resolve => { resolveOld = resolve; }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ targets: [{ id: 'new' }] })));
    await act(async () => root.render(createElement(Harness)));
    expect(fetchMock).toHaveBeenNthCalledWith(1, 'https://first.test/api/v1/admin/monitor/all', {
      headers: { Authorization: 'Bearer first' },
    });
    useMonitorConfigMock.mockReturnValue({
      baseUrl: 'https://second.test', authHeaders: { Authorization: 'Bearer second' }, isActive: true,
    });
    await act(async () => root.render(createElement(Harness)));
    expect(fetchMock).toHaveBeenNthCalledWith(2, 'https://second.test/api/v1/admin/monitor/all', {
      headers: { Authorization: 'Bearer second' },
    });
    expect(result.targets.map(target => target.id)).toEqual(['new']);
    await act(async () => {
      resolveOld(new Response(JSON.stringify({ targets: [{ id: 'old' }] })));
    });
    expect(result.targets.map(target => target.id)).toEqual(['new']);

    useMonitorConfigMock.mockReturnValue({ baseUrl: null, authHeaders: {}, isActive: false });
    await act(async () => root.render(createElement(Harness)));
    expect(result.targets).toEqual([]);
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it('reads container stats and docker metadata from the backend MonitorAllResponse keys', async () => {
    useMonitorConfigMock.mockReturnValue({ baseUrl: 'https://nav.test', authHeaders: {}, isActive: true });
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(new Response(JSON.stringify({
      containers: [{ id: 'c1', name: 'nginx' }],
      stats: [{ name: 'nginx', cpuPercent: 1.5, memUsage: 1, memLimit: 2, memPercent: 50 }],
      metadata: { nginx: { name: 'nginx', label: 'Web', url: 'http://nas.test:8080', order: 2 } },
    })));
    await act(async () => root.render(createElement(Harness)));
    expect(result.containerStats.map(stat => stat.name)).toEqual(['nginx']);
    expect(result.dockerMeta.nginx).toMatchObject({ label: 'Web', url: 'http://nas.test:8080', order: 2 });
  });
});
