import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AuthSetupDialog } from './auth-setup-dialog';

let root: Root;
let container: HTMLDivElement;
const fetchMock = vi.fn();
const bootstrapSecret = 'bootstrap-test-only';

const reply = (ok: boolean, status: number, body: unknown, headers = new Headers()) => ({ ok, status, headers, json: async () => body });
async function settle() {
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)); });
}
async function type(placeholder: string, value: string) {
  const input = container.querySelector<HTMLInputElement>(`input[placeholder="${placeholder}"]`)!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}
async function submitSetup(setupReply: ReturnType<typeof reply>, dataReply?: ReturnType<typeof reply>) {
  fetchMock.mockImplementation(async (url: string, options: RequestInit) => {
    if (url.endsWith('/api/v1/auth/status')) return reply(true, 200, { setupRequired: true });
    if (url.endsWith('/api/v1/data') && options.method === 'GET') return dataReply;
    return setupReply;
  });
  await act(async () => root.render(<AuthSetupDialog baseUrl="" />));
  await settle();
  await type('服务端配置的初始化密钥', bootstrapSecret);
  await type('用户名（至少 2 个字符）', 'admin');
  await type('设置密码（至少 6 位）', 'secret123');
  await type('确认密码', 'secret123');
  const submit = [...container.querySelectorAll('button')].find(item => item.textContent?.includes('初始化并登录'))!;
  await act(async () => submit.click());
  await settle();
}

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('fetch', fetchMock);
  fetchMock.mockReset();
  localStorage.clear();
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
});
afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  vi.unstubAllGlobals();
});

describe('AuthSetupDialog', () => {
  it('shows the Chinese message from the error body before the English status text', async () => {
    await submitSetup(reply(false, 403, { error: 'Forbidden', message: '初始化密钥错误' }));
    expect(container.textContent).toContain('初始化密钥错误');
    expect(container.textContent).not.toContain('Forbidden');
  });

  it('does not report a network error after setup succeeded when local data is corrupt', async () => {
    localStorage.setItem('clean-nav-local-data', '{broken');
    await submitSetup(reply(true, 201, { success: true }));
    expect(container.textContent).not.toContain('网络错误');
    // 只有 status 与 setup 两次请求：损坏的本地数据不发 PUT
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it('sends the bootstrap secret only to setup, and imports local data with the fresh ETag', async () => {
    const localData = { settings: { title: 'My Nav' } };
    localStorage.setItem('clean-nav-local-data', JSON.stringify(localData));
    await submitSetup(reply(true, 201, { success: true }), reply(true, 200, {}, new Headers({ ETag: '"v1"' })));
    expect(fetchMock).toHaveBeenCalledTimes(4);
    const [, [setupUrl, setup], [getUrl, get], [putUrl, put]] = fetchMock.mock.calls;
    expect(setupUrl).toBe('/api/v1/auth/setup');
    expect(JSON.parse(setup.body)).toMatchObject({ username: 'admin', bootstrapSecret });
    expect(getUrl).toBe('/api/v1/data');
    expect(get).toMatchObject({ method: 'GET', body: undefined });
    expect(putUrl).toBe('/api/v1/data');
    expect(put).toMatchObject({ method: 'PUT', headers: { 'If-Match': '"v1"' }, body: JSON.stringify(localData) });
  });

  it('does not import local data without an ETag', async () => {
    localStorage.setItem('clean-nav-local-data', '{}');
    await submitSetup(reply(true, 201, { success: true }), reply(true, 200, {}));
    expect(fetchMock).toHaveBeenCalledTimes(3);
  });
});
