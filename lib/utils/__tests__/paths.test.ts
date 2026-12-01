import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { withBasePath } from '../paths';

afterEach(() => vi.unstubAllEnvs());

describe('withBasePath', () => {
  it.each(['', '/nav'])('resolves public resources with base path %j', (basePath) => {
    vi.stubEnv('NEXT_PUBLIC_BASE_PATH', basePath);
    expect(withBasePath('/data.json')).toBe(`${basePath}/data.json`);
    expect(withBasePath('wallpapers/example.webp')).toBe(`${basePath}/wallpapers/example.webp`);
    expect(withBasePath('/site.webmanifest')).toBe(`${basePath}/site.webmanifest`);
  });

  it.each(['', '/nav'])('keeps manifest and browser icons within %j', (basePath) => {
    const manifestUrl = `https://nav.test${basePath}/site.webmanifest`;
    const manifest = JSON.parse(readFileSync(resolve('public/site.webmanifest'), 'utf8').replace(/^\uFEFF/, ''));
    expect(new URL(manifest.start_url, manifestUrl).pathname).toBe(`${basePath}/`);
    expect(new URL(manifest.scope, manifestUrl).pathname).toBe(`${basePath}/`);
    for (const icon of manifest.icons) {
      const path = new URL(icon.src, manifestUrl).pathname;
      expect(path).toBe(`${basePath}/${icon.src}`);
      expect(readFileSync(resolve('public', icon.src)).length).toBeGreaterThan(0);
    }
    const config = readFileSync(resolve('public/browserconfig.xml'), 'utf8');
    for (const [, src] of config.matchAll(/src="([^"]+)"/g)) {
      expect(new URL(src, `https://nav.test${basePath}/browserconfig.xml`).pathname).toBe(`${basePath}/${src}`);
      expect(readFileSync(resolve('public', src)).length).toBeGreaterThan(0);
    }
  });
});
