import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ExecutionContext, GroupItem } from '../registry';
import { handler as docker } from '../docker';
import { handler as wol } from '../wol';
import { handler as stats } from '../stats';

const { toast } = vi.hoisted(() => ({ toast: { success: vi.fn(), error: vi.fn() } }));
vi.mock('sonner', () => ({ toast }));

const json = (data: unknown, status = 200) => new Response(JSON.stringify(data), { status });

/** follow=true 的 SSE 流：推完给定帧后，end=false 时永不结束（运行中的容器） */
function sse(frames: string[], end = false) {
  const encoder = new TextEncoder();
  return new Response(new ReadableStream<Uint8Array>({
    start(controller) {
      for (const frame of frames) controller.enqueue(encoder.encode(frame));
      if (end) controller.close();
    },
  }));
}

function makeCtx(signal?: AbortSignal) {
  const groups: { label: string; items: GroupItem[] }[][] = [];
  const ctx: ExecutionContext = { setGroups: g => { groups.push(g); }, setLoading: vi.fn(), closePalette: vi.fn(), signal };
  return { ctx, last: () => groups.at(-1)![0] };
}

const signalOf = (fetchMock: { mock: { calls: unknown[][] } }) => (fetchMock.mock.calls[0][1] as RequestInit).signal!;

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  toast.success.mockReset();
  toast.error.mockReset();
});

describe('/docker logs', () => {
  it('stops after the tail lines of a never-ending stream and aborts the request', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch')
      .mockResolvedValue(sse(Array.from({ length: 120 }, (_, i) => `data: line ${i}\n\n`)));
    const { ctx, last } = makeCtx();
    await docker(['logs', 'nginx'], ctx);
    expect(fetchMock).toHaveBeenCalledWith('/api/v1/admin/docker/logs/nginx', expect.anything());
    expect(signalOf(fetchMock).aborted).toBe(true);
    const item = last().items[0];
    expect(item.multiline).toBe(true);
    expect(item.title.split('\n')).toHaveLength(100);
    expect(item.title).not.toContain('data:');
  });

  it('gives up on a quiet running container after the timeout', async () => {
    vi.useFakeTimers();
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(sse(['data: only line\n\n']));
    const { ctx, last } = makeCtx();
    const done = docker(['logs', 'nginx'], ctx);
    await vi.advanceTimersByTimeAsync(2000);
    await done;
    expect(signalOf(fetchMock).aborted).toBe(true);
    expect(last().items[0].title).toBe('only line');
  });

  it('aborts as soon as the palette signal fires', async () => {
    const palette = new AbortController();
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(sse(['data: booting\n\n']));
    const { ctx } = makeCtx(palette.signal);
    const setGroups = vi.spyOn(ctx, 'setGroups');
    const done = docker(['logs', 'nginx'], ctx);
    await new Promise(resolve => setTimeout(resolve, 20));
    palette.abort();
    await done;
    expect(signalOf(fetchMock).aborted).toBe(true);
    expect(setGroups).not.toHaveBeenCalled();
    expect(ctx.setLoading).not.toHaveBeenCalled();
  });

  it('shows only frame content for a stopped container', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(sse(['data: a\n\ndata: b\n\n', 'event: end\ndata: \n\n']));
    const { ctx, last } = makeCtx();
    await docker(['logs', 'nginx'], ctx);
    expect(last().items[0].title).toBe('a\nb');
  });
});

describe('/docker cancellation', () => {
  it.each([{ args: [] }, { args: ['logs', 'nginx'] }, { args: ['restart', 'nginx'] }])('does not request or update UI with an already-aborted signal: %j', async ({ args }) => {
    const controller = new AbortController();
    controller.abort();
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(json({ success: true }));
    const { ctx } = makeCtx(controller.signal);
    const setGroups = vi.spyOn(ctx, 'setGroups');
    await docker(args, ctx);
    expect(fetchMock).not.toHaveBeenCalled();
    expect(setGroups).not.toHaveBeenCalled();
    expect(ctx.setLoading).not.toHaveBeenCalled();
    expect(ctx.closePalette).not.toHaveBeenCalled();
    expect(toast.success).not.toHaveBeenCalled();
    expect(toast.error).not.toHaveBeenCalled();
  });

  it('checks cancellation after the toast import before starting an action', async () => {
    const controller = new AbortController();
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(json({ success: true }));
    const { ctx } = makeCtx(controller.signal);
    const done = docker(['stop', 'nginx'], ctx);
    controller.abort();
    await done;
    expect(fetchMock).not.toHaveBeenCalled();
    expect(ctx.setLoading).not.toHaveBeenCalled();
  });

  it('aborts an in-flight action and suppresses late notifications and closing', async () => {
    const controller = new AbortController();
    let resolveAction!: (response: Response) => void;
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(() => new Promise(resolve => { resolveAction = resolve; }));
    const { ctx } = makeCtx(controller.signal);
    const done = docker(['restart', 'nginx'], ctx);
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
    controller.abort();
    resolveAction(json({ success: true }));
    await done;
    expect(signalOf(fetchMock).aborted).toBe(true);
    expect(toast.success).not.toHaveBeenCalled();
    expect(toast.error).not.toHaveBeenCalled();
    expect(ctx.closePalette).not.toHaveBeenCalled();
    expect(ctx.setLoading).not.toHaveBeenCalled();
  });
});

 describe('/docker', () => {
  it('lists containers using the { stats } response shape', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => String(input).endsWith('/containers')
      ? json({ containers: [{ id: 'c1', name: '/nginx', image: 'library/nginx:latest', state: 'running' }] })
      : json({ stats: [{ name: 'nginx', cpuPercent: 3, memUsage: 50 * 1048576 }] }));
    const { ctx, last } = makeCtx();
    await docker([], ctx);
    expect(toast.error).not.toHaveBeenCalled();
    expect(last().items[0]).toMatchObject({ title: 'nginx', dockerName: 'nginx' });
    expect(last().items[0].description).toContain('💻3%');
  });
});

describe('/wol', () => {
  const targets = () => json({ targets: [{ id: 't1', name: 'NAS', mac: 'AA:BB:CC:DD:EE:FF' }, { id: 't2', name: 'Router' }] });

  it('lists MAC-configured targets as directly executable items', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(targets());
    const { ctx, last } = makeCtx();
    await wol([], ctx);
    expect(last().items).toEqual([expect.objectContaining({ title: 'NAS', prefix: 'wol', args: ['NAS'] })]);
  });

  it('calls the wake endpoint and reports the backend result', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(targets()).mockResolvedValueOnce(json({ success: true }))
      .mockResolvedValueOnce(targets()).mockResolvedValueOnce(json({ message: '唤醒失败，请检查 MAC 地址' }, 500));
    await wol(['NAS'], makeCtx().ctx);
    expect(fetchMock).toHaveBeenNthCalledWith(2, '/api/v1/admin/monitor/wol/t1', expect.objectContaining({ method: 'POST' }));
    expect(toast.success).toHaveBeenCalledWith('已发送 WOL 唤醒包到 NAS');
    await wol(['NAS'], makeCtx().ctx);
    expect(toast.error).toHaveBeenCalledWith('WOL 唤醒失败：唤醒失败，请检查 MAC 地址');
  });
});

describe('/stats', () => {
  it('renders unsupported (-1) metrics as — instead of fake numbers', async () => {
    const unsupported = { total: -1, used: -1, usedPercent: -1 };
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(json({
      system: { cpu: { usage: -1, cores: -1 }, memory: unsupported, disk: unsupported, uptime: -1 },
    }));
    const { ctx, last } = makeCtx();
    await stats([], ctx);
    expect(last().items[0]).toMatchObject({ title: '💻 CPU  —  ·  —', description: '—' });
    expect(JSON.stringify(last())).not.toMatch(/-1|-0\.0|1% \/ 核/);
  });
});
