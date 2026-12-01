import React, { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { BookmarkSidebar } from './bookmark-sidebar';
import { useUIStore } from '@/lib/stores';
import type { Category } from '@/lib/types';

vi.mock('next/image', () => ({ default: () => null }));

const deepLink = { id: 'deep', title: 'Deep link', url: 'https://deep.example.com' };
const categories = (title: string): Category[] => [{
  id: 'cat', title,
  links: [{ id: 'folder', title: 'Folder', url: '', type: 'folder', children: [deepLink] }],
}];
let root: Root;
let container: HTMLDivElement;
const button = (text: string) => [...container.querySelectorAll('button')]
  .find(b => b.title === text || b.textContent?.trim() === text)!;
const click = (text: string) => act(async () => button(text).click());

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  useUIStore.setState({ sidebarCollapsed: true });
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
});
afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  vi.unstubAllGlobals();
});

describe('nav audit: bookmark sidebar', () => {
  it('shows data that arrived after mount on the first expand', async () => {
    await act(async () => root.render(<BookmarkSidebar categories={[]} pinnedLinks={[]} />));
    await act(async () => root.render(<BookmarkSidebar categories={categories('Remote')} pinnedLinks={[]} />));
    await click('展开侧边栏');
    expect(container.textContent).toContain('Remote');
  });

  it('recognises a pinned nested link and unpins it by its own id', async () => {
    const onUnpinLink = vi.fn();
    useUIStore.setState({ sidebarCollapsed: false });
    await act(async () => root.render(<BookmarkSidebar categories={categories('Cat')} pinnedLinks={[deepLink]} onUnpinLink={onUnpinLink} />));
    await click('Cat');
    await click('Folder');
    await click('取消固定');
    expect(onUnpinLink).toHaveBeenCalledWith('deep');
  });
});
