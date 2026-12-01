import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiServerAdapter } from '../api-server-adapter';
import { DropboxAdapter } from '../dropbox-adapter';
import { GoogleDriveAdapter } from '../google-drive-adapter';

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });

afterEach(() => vi.restoreAllMocks());

// load() 的 null 只表示"数据文件还不存在"；其它失败必须抛出，否则调用方会用本地旧缓存覆盖远端
describe('adapter load() failure contract', () => {
  it('ApiServerAdapter rejects 401, 5xx and SPA-fallback HTML instead of returning null', async () => {
    const adapter = new ApiServerAdapter({ baseUrl: '' });
    const fetchMock = vi.spyOn(globalThis, 'fetch');
    fetchMock.mockResolvedValueOnce(json({ error: 'Unauthorized', message: '请先登录' }, 401));
    await expect(adapter.load()).rejects.toThrow('请先登录');
    fetchMock.mockResolvedValueOnce(new Response('oops', { status: 502 }));
    await expect(adapter.load()).rejects.toThrow('502');
    fetchMock.mockResolvedValueOnce(new Response('<html></html>', { status: 200, headers: { 'content-type': 'text/html' } }));
    await expect(adapter.load()).rejects.toThrow();
    fetchMock.mockResolvedValueOnce(json({ settings: {}, categories: [] }));
    await expect(adapter.load()).resolves.toEqual({ settings: {}, categories: [] });
  });

  it('DropboxAdapter maps 409 path/not_found to null and rejects other failures', async () => {
    const adapter = new DropboxAdapter({ token: 't', path: '/nav.json' });
    const fetchMock = vi.spyOn(globalThis, 'fetch');
    fetchMock.mockResolvedValueOnce(json({ error_summary: 'path/not_found/..' }, 409));
    await expect(adapter.load()).resolves.toBeNull();
    fetchMock.mockResolvedValueOnce(json({ error_summary: 'too_many_requests/..' }, 429));
    await expect(adapter.load()).rejects.toThrow('429');
  });

  it('GoogleDriveAdapter rejects a missing file id because save() cannot create it', async () => {
    const adapter = new GoogleDriveAdapter({ token: 't', fileId: 'missing', filename: 'nav.json' });
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(new Response('', { status: 404 }));
    await expect(adapter.load()).rejects.toThrow('404');
  });
});
