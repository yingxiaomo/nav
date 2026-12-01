import { afterEach, describe, expect, it, vi } from 'vitest';

afterEach(() => {
  vi.unstubAllEnvs();
  vi.resetModules();
});

describe('deployment configuration', () => {
  it('exports a static project site with its configured base path', async () => {
    vi.stubEnv('NODE_ENV', 'production');
    vi.stubEnv('DOCKER_BUILD', undefined);
    vi.stubEnv('VERCEL', undefined);
    vi.stubEnv('NEXT_PUBLIC_BASE_PATH', '/nav');
    const { default: config } = await import('../../../next.config');
    expect(config.output).toBe('export');
    expect(config.basePath).toBe('/nav');
    expect(config.env?.NEXT_PUBLIC_BASE_PATH).toBe('/nav');
    expect(config.rewrites).toBeUndefined();
  });

  it('keeps Docker builds at the root by default', async () => {
    vi.stubEnv('NODE_ENV', 'production');
    vi.stubEnv('DOCKER_BUILD', 'true');
    vi.stubEnv('VERCEL', undefined);
    vi.stubEnv('NEXT_PUBLIC_BASE_PATH', undefined);
    const { default: config } = await import('../../../next.config');
    expect(config.output).toBe('standalone');
    expect(config.basePath).toBe('');
  });

  it('proxies API and uploaded resources to the same development backend', async () => {
    vi.stubEnv('NODE_ENV', 'development');
    vi.stubEnv('DOCKER_BUILD', undefined);
    vi.stubEnv('VERCEL', undefined);
    vi.stubEnv('NEXT_PUBLIC_BASE_PATH', undefined);
    const { default: config } = await import('../../../next.config');
    expect(await config.rewrites?.()).toEqual([
      { source: '/api/:path*', destination: 'http://localhost:8642/api/:path*' },
      { source: '/uploads/:path*', destination: 'http://localhost:8642/uploads/:path*' },
    ]);
  });
});
