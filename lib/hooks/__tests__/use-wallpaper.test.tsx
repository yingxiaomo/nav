import React, { act, useEffect } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { useWallpaper } from '../use-wallpaper';
import { DEFAULT_DATA, type DataSchema } from '@/lib/types/types';

let root: Root;
let container: HTMLDivElement;
let current = '';
function Harness({ data }: { data: DataSchema }) {
  const { currentWallpaper } = useWallpaper(['/wallpapers/a.webp', '/wallpapers/b.webp'], data);
  useEffect(() => { current = currentWallpaper; });
  return null;
}
const withSettings = (settings: Partial<DataSchema['settings']>): DataSchema =>
  ({ ...structuredClone(DEFAULT_DATA), settings: { ...DEFAULT_DATA.settings, ...settings } });
const render = (data: DataSchema) => act(async () => root.render(<Harness data={data} />));

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  // jsdom 不加载图片：设置 src 即视为加载完成
  vi.stubGlobal('Image', class {
    onload: (() => void) | null = null;
    set src(value: string) { if (value) queueMicrotask(() => this.onload?.()); }
  });
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
});
afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it('applies a loaded non-local wallpaper without reshuffling local ones on unrelated data changes', async () => {
  const random = vi.spyOn(Math, 'random').mockReturnValue(0);
  await render(withSettings({}));
  expect(current).toBe('/wallpapers/a.webp');
  await render(withSettings({ wallpaperType: 'url', wallpaper: 'https://img.test/w.jpg' }));
  expect(current).toBe('https://img.test/w.jpg');
  await render(withSettings({}));
  expect(current).toBe('/wallpapers/a.webp');
  random.mockReturnValue(0.99);
  await render({ ...withSettings({}), categories: [{ id: 'c', title: 'C', links: [] }] });
  expect(current).toBe('/wallpapers/a.webp');
});
