import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { MonitorEditDialog } from '../monitor-edit-dialog';
import { SystemStatusFloater } from '../system-status-floater';

const { toast, monitorData } = vi.hoisted(() => ({
  toast: { success: vi.fn(), error: vi.fn() },
  monitorData: {
    sys: null, checks: [], targets: [], containerStats: [], uptime: 0, refresh: () => {},
    containers: [{ id: 'c1', name: 'nginx', image: 'nginx', state: 'running', status: '', ports: '', created: '' }],
    dockerMeta: { nginx: { label: 'Web', url: 'http://nas.test:8080', icon: ':Box:' } },
  },
}));
vi.mock('sonner', () => ({ toast }));
vi.mock('@/lib/hooks/use-monitor-data', () => ({ useMonitorData: () => monitorData }));
vi.mock('@/lib/hooks/use-monitor-config', () => ({
  useMonitorConfig: () => ({ baseUrl: '', authHeaders: {}, isActive: true }),
}));

let root: Root;
let container: HTMLDivElement;
const buttons = (text: string) => [...document.querySelectorAll('button')].filter(b => b.textContent?.trim() === text);
const click = (el: Element) => act(async () => { el.dispatchEvent(new MouseEvent('click', { bubbles: true })); });
async function type(el: HTMLInputElement, value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(el, value);
    el.dispatchEvent(new Event('input', { bubbles: true }));
  });
}
async function openContainerMenu() {
  await act(async () => {
    container.querySelector('[data-container-name="nginx"]')!
      .dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 10, clientY: 10 }));
  });
}

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
});
afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  vi.restoreAllMocks();
  toast.error.mockReset();
  vi.unstubAllGlobals();
});

describe('MonitorEditDialog add mode', () => {
  it('submits the MAC and SSH credentials typed into the form', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response('{}'));
    const onSaved = vi.fn();
    await act(async () => root.render(
      <MonitorEditDialog target={{ id: '', name: '', url: '' }} baseUrl="" authHeaders={{}} onClose={() => {}} onSaved={onSaved} />,
    ));
    const field = (placeholder: string) => container.querySelector<HTMLInputElement>(`input[placeholder^="${placeholder}"]`)!;
    await type(field('名称'), 'NAS');
    await type(field('http://'), 'http://192.168.1.2:5000');
    await type(field('MAC'), 'AA:BB:CC:DD:EE:FF');
    await type(field('SSH 用户名'), 'root');
    await type(field('SSH 密码'), 'secret');
    await click(buttons('添加')[0]);
    expect(fetchMock).toHaveBeenCalledWith('/api/v1/admin/monitor/checks', expect.objectContaining({ method: 'POST' }));
    expect(JSON.parse(fetchMock.mock.calls[0][1]!.body as string)).toEqual({
      name: 'NAS', url: 'http://192.168.1.2:5000', mac: 'AA:BB:CC:DD:EE:FF', sshUser: 'root', sshPass: 'secret',
    });
    expect(onSaved).toHaveBeenCalled();
  });
});

describe('SystemStatusFloater docker menu', () => {
  it('restores the edit entry, prefilled from docker metadata', async () => {
    await act(async () => root.render(<SystemStatusFloater />));
    expect(container.textContent).toContain('Web');
    await openContainerMenu();
    await click(buttons('编辑')[0]);
    expect(container.textContent).toContain('编辑 Docker 容器');
    expect(container.querySelector<HTMLInputElement>('input[placeholder="名称"]')!.value).toBe('Web');
  });

  it('asks before stopping a container and reports a failed request', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response('{}', { status: 500 }));
    await act(async () => root.render(<SystemStatusFloater />));
    await openContainerMenu();
    await click(buttons('停止')[0]);
    expect(fetchMock).not.toHaveBeenCalled();
    expect(document.body.textContent).toContain('确定停止容器「Web」？');
    await click(buttons('停止')[0]);
    expect(fetchMock).toHaveBeenCalledWith('/api/v1/admin/docker/nginx/stop', expect.objectContaining({ method: 'POST' }));
    expect(toast.error).toHaveBeenCalledWith('容器停止失败，请确认登录状态');
  });
});
