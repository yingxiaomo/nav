import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useUIStore } from '@/lib/stores';
import { CommandPalette } from '../command-palette';
import { SSHTerminalPanel } from '../ssh-terminal';

const { toast, xterm } = vi.hoisted(() => ({
  toast: { success: vi.fn(), error: vi.fn() },
  xterm: { fit: vi.fn() },
}));
vi.mock('sonner', () => ({ toast }));
vi.mock('@xterm/xterm/css/xterm.css', () => ({}));
vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    cols = 80; rows = 24; options = {};
    private resizeListener?: () => void;
    loadAddon(addon: { term?: unknown }) { addon.term = this; }
    open() {} writeln() {} write() {} dispose() {} onData() {}
    onResize(listener: () => void) { this.resizeListener = listener; }
    resize(cols: number, rows: number) { this.cols = cols; this.rows = rows; this.resizeListener?.(); }
  },
}));
vi.mock('@xterm/addon-fit', () => ({
  FitAddon: class {
    term?: { resize: (cols: number, rows: number) => void };
    fit() { xterm.fit(); this.term?.resize(120, 40); }
  },
}));

let root: Root;
let container: HTMLDivElement;
const json = (data: unknown) => new Response(JSON.stringify(data));
const input = () => container.querySelector('input')!;
const key = (k: string) => act(async () => { input().dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true })); });
async function type(value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input(), value);
    input().dispatchEvent(new Event('input', { bubbles: true }));
  });
}
const wait = (ms: number) => act(async () => { await new Promise(resolve => setTimeout(resolve, ms)); });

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
  vi.unstubAllGlobals();
  useUIStore.setState({ isCommandPaletteOpen: false, activePanel: null, sshConnectRequest: null });
});

describe('CommandPalette', () => {
  beforeEach(async () => {
    useUIStore.setState({ isCommandPaletteOpen: true, activePanel: 'ssh' });
    await act(async () => root.render(<CommandPalette allBookmarks={[]} onOpenLink={() => {}} />));
  });

  it('keeps its own Escape away from the global handler that closes the panel below', async () => {
    const globalEsc = vi.fn();
    window.addEventListener('keydown', globalEsc);
    await key('Escape');
    window.removeEventListener('keydown', globalEsc);
    expect(globalEsc).not.toHaveBeenCalled();
    expect(useUIStore.getState()).toMatchObject({ isCommandPaletteOpen: false, activePanel: 'ssh' });
  });

  it('runs no-arg /wol and wakes the picked device instead of rewriting it to /docker', async () => {
    const targets = () => json({ targets: [{ id: 't1', name: 'NAS', mac: 'AA:BB:CC:DD:EE:FF' }] });
    const fetchMock = vi.spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(targets()).mockResolvedValueOnce(targets()).mockResolvedValueOnce(json({ success: true }));
    await type('/wol');
    await key('Enter');
    await vi.waitFor(() => expect(container.textContent).toContain('可唤醒设备'));
    await act(async () => { [...container.querySelectorAll('button')].find(b => b.textContent?.includes('NAS'))!.click(); });
    await vi.waitFor(() => expect(toast.success).toHaveBeenCalledWith('已发送 WOL 唤醒包到 NAS'));
    expect(fetchMock).toHaveBeenCalledWith('/api/v1/admin/monitor/wol/t1', expect.objectContaining({ method: 'POST' }));
    expect(input()?.value ?? '').not.toContain('/docker');
  });

  it('shows multiline Docker logs without rewriting the command when output is selected', async () => {
    const stream = 'data: start is just log text\ndata: \ndata: event: end\ndata: fixture-beta\n\nevent: end\ndata: \n\n';
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(stream));
    await type('/docker logs nginx');
    await key('Enter');
    await vi.waitFor(() => expect(container.textContent).toContain('日志: nginx'));
    const output = container.querySelector<HTMLElement>('.whitespace-pre-wrap')!;
    expect(output.textContent).toBe('start is just log text\n\nevent: end\nfixture-beta');
    await act(async () => output.closest('button')!.click());
    expect(input().value).toBe('/docker logs nginx');
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it.each(['NAS uptime', 'NAS'])('does not execute or open SSH after delayed aliases resolve on close: %s', async args => {
    let resolveAliases!: (response: Response) => void;
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(input => String(input).endsWith('/checks')
      ? new Promise(resolve => { resolveAliases = resolve; })
      : Promise.resolve(json({ value: '', output: 'late output' })));
    const openSSH = vi.spyOn(useUIStore.getState(), 'openSSHConnection');
    await type('/ssh ' + args);
    await key('Enter');
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
    await act(async () => useUIStore.setState({ isCommandPaletteOpen: false }));
    await act(async () => resolveAliases(json({ targets: [{ name: 'NAS', url: '10.0.0.2', sshUser: 'root', sshPass: 'x' }] })));
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(openSSH).not.toHaveBeenCalled();
    expect((fetchMock.mock.calls[0][1] as RequestInit).signal?.aborted).toBe(true);
  });

  it('aborts in-flight SSH exec and ignores its late result after reopening', async () => {
    let resolveExec!: (response: Response) => void;
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(input => {
      if (String(input).endsWith('/checks')) return Promise.resolve(json({ targets: [{ name: 'NAS', url: '10.0.0.2', sshUser: 'root', sshPass: 'x' }] }));
      if (String(input).endsWith('/device_config')) return Promise.resolve(json({ value: '' }));
      return new Promise(resolve => { resolveExec = resolve; });
    });
    await type('/ssh NAS uptime');
    await key('Enter');
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(3));
    await act(async () => useUIStore.setState({ isCommandPaletteOpen: false }));
    expect((fetchMock.mock.calls[2][1] as RequestInit).signal?.aborted).toBe(true);
    await act(async () => useUIStore.setState({ isCommandPaletteOpen: true }));
    expect(container.textContent).not.toContain('执行中...');
    await act(async () => resolveExec(json({ output: 'late SSH output' })));
    expect(container.textContent).not.toContain('late SSH output');
  });

  it.each(['start', 'stop', 'restart', 'logs'])('executes selected Docker %s for an action-named container', async action => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      if (String(input).endsWith('/containers')) return json({ containers: [{ id: 'c1', name: '/restart', image: 'nginx', state: 'running' }] });
      if (String(input).endsWith('/stats')) return json({ stats: [] });
      if (String(input).includes('/logs/')) return new Response('data: selected logs\n\nevent: end\n\n');
      return json({ success: true });
    });
    await type('/docker');
    await key('Enter');
    await vi.waitFor(() => expect(container.textContent).toContain('Docker 容器'));
    await key('Enter');
    expect(container.textContent).toContain('Docker 操作');
    const labels = ['启动容器', '停止容器', '重启容器', '查看日志'];
    const index = [...container.querySelectorAll('button')].findIndex(b => b.textContent?.includes(labels[['start', 'stop', 'restart', 'logs'].indexOf(action)]));
    for (let i = 0; i < index; i++) await key('ArrowDown');
    await key('Enter');
    const destination = action === 'logs' ? '/api/v1/admin/docker/logs/restart' : `/api/v1/admin/docker/restart/${action}`;
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledWith(destination, expect.anything()));
    expect(fetchMock).toHaveBeenCalledTimes(3);
  });

  it('preserves typed action-first Docker syntax', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(json({ success: true }));
    await type('/docker stop restart');
    await key('Enter');
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledWith('/api/v1/admin/docker/restart/stop', expect.objectContaining({ method: 'POST' })));
  });

  it('aborts a running /docker logs stream when the palette closes', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(new ReadableStream()));
    await type('/docker logs nginx');
    await key('Enter');
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalled());
    await act(async () => useUIStore.setState({ isCommandPaletteOpen: false }));
    expect((fetchMock.mock.calls[0][1] as RequestInit).signal!.aborted).toBe(true);
  });
});

describe('SSHTerminalPanel', () => {
  const sockets: { readyState: number; sent: string[]; onopen?: () => void }[] = [];
  const observers: { fire: () => void }[] = [];

  beforeEach(() => {
    sockets.length = 0; observers.length = 0; xterm.fit.mockReset();
    vi.stubGlobal('WebSocket', Object.assign(class {
      readyState = 0; sent: string[] = []; onopen?: () => void;
      constructor() { sockets.push(this); }
      send(data: string) { this.sent.push(data); }
      close() {}
    }, { OPEN: 1 }));
    vi.stubGlobal('ResizeObserver', class {
      constructor(callback: () => void) { observers.push({ fire: callback }); }
      observe() {} disconnect() {}
    });
  });

  it('opens sessions only while visible, skips fit while hidden and syncs the PTY size on connect', async () => {
    useUIStore.setState({ activePanel: null, sshConnectRequest: { name: 'nas', host: '10.0.0.2', user: 'root', pass: 'x', port: 22, token: 1 } });
    await act(async () => root.render(<SSHTerminalPanel />));
    await wait(120);
    expect(sockets).toHaveLength(0);

    await act(async () => useUIStore.setState({ activePanel: 'ssh' }));
    await wait(120);
    expect(sockets).toHaveLength(1);
    const termDiv = container.querySelector<HTMLDivElement>('.absolute.inset-0.p-1')!;
    observers[0].fire(); // 隐藏状态：jsdom 中尺寸为 0
    expect(xterm.fit).not.toHaveBeenCalled();

    Object.defineProperties(termDiv, { clientWidth: { value: 800 }, clientHeight: { value: 400 } });
    observers[0].fire(); // 重新显示：fit 到 120x40，但 WebSocket 尚未打开，resize 发不出去
    expect(xterm.fit).toHaveBeenCalledTimes(1);
    expect(sockets[0].sent).toHaveLength(0);

    sockets[0].readyState = 1;
    sockets[0].onopen!();
    expect(sockets[0].sent.map(s => JSON.parse(s))).toEqual([
      expect.objectContaining({ type: 'auth', host: '10.0.0.2' }),
      { type: 'resize', cols: 120, rows: 40 },
    ]);
  });
});
