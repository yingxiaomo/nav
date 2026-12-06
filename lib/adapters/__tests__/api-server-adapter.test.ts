import { describe, expect, it, vi } from 'vitest';
import { ApiServerAdapter, NavDataConflict } from '../api-server-adapter';
import type { DataSchema } from '../../types/types';

const data: DataSchema = {
  settings: { title: 'Nav', wallpaper: '', wallpaperType: 'local', wallpaperList: [], blurLevel: 'medium' },
  categories: [{ id: 'cat-1', title: 'Bookmarks', links: [] }],
  todos: [],
  notes: [],
  pinnedLinks: [],
};

describe('ApiServerAdapter.save', () => {
  it('sends deletion metadata, de-duplicates ids, and preserves an empty pinnedLinks array', async () => {
    vi.restoreAllMocks();
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response('{"success":true}', { status: 200, headers: { 'content-type': 'application/json', ETag: '"new"' } }),
    );
    const adapter = new ApiServerAdapter({ baseUrl: 'https://nav.test', token: 'secret' });

    const base = { ...data, categories: [], pinnedLinks: [{ id: 'p', title: 'Pinned', url: 'https://nav.test' }] };
    expect(await adapter.saveSnapshot(data, base, '"old"', {
      deletedCategoryIds: ['cat-1', 'cat-2', 'cat-2'],
      deletedTodoIds: ['todo-1'],
      deletedNoteIds: ['note-1'],
    })).toBe('"new"');

    const [, init] = fetchMock.mock.calls[0];
    const body = JSON.parse(String(init?.body));
    expect(body.categories).toHaveLength(1);
    expect(body.deletedCategoryIds).toEqual(['cat-2']);
    expect(body.deletedTodoIds).toEqual(['todo-1']);
    expect(body.deletedNoteIds).toEqual(['note-1']);
    expect(body.pinnedLinks).toEqual([]);
  });

  it('rewrites category and nested bookmark order from the current arrays', async () => {
    vi.restoreAllMocks();
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response('{"success":true}', { status: 200, headers: { 'content-type': 'application/json', ETag: '"new"' } }),
    );
    const reordered: DataSchema = {
      ...data,
      categories: [
        { id: 'cat-2', title: 'Second', order: 8, links: [{ id: 'folder', title: 'Folder', url: '', type: 'folder', order: 4, children: [{ id: 'link', title: 'Link', url: 'https://nav.test', order: 9 }] }] },
        { id: 'cat-1', title: 'First', order: 2, links: [] },
      ],
    };
    const adapter = new ApiServerAdapter({ baseUrl: 'https://nav.test' });

    await adapter.saveSnapshot(reordered, data, '"old"');

    const body = JSON.parse(String(fetchMock.mock.calls[0][1]?.body));
    expect(body.categories.map((category: { order: number }) => category.order)).toEqual([0, 1]);
    expect(body.categories[0].links[0].order).toBe(0);
    expect(body.categories[0].links[0].children[0].order).toBe(0);
  });

  it('sends only changed settings and treats a stale version as a conflict', async () => {
    vi.restoreAllMocks();
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response('{}', { status: 412 }));
    const adapter = new ApiServerAdapter({ baseUrl: '' });
    const edited = { ...data, settings: { ...data.settings, title: 'Renamed' } };

    await expect(adapter.saveSnapshot(edited, data, '"old"')).rejects.toBeInstanceOf(NavDataConflict);
    const [, init] = fetchMock.mock.calls[0];
    expect(new Headers(init?.headers).get('If-Match')).toBe('"old"');
    expect(JSON.parse(String(init?.body))).toEqual({ settings: { title: 'Renamed' } });
  });

  it('resolves upload paths against the configured backend', async () => {
    vi.restoreAllMocks();
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response('{"url":"/uploads/wallpaper.webp"}', { status: 200 }),
    );
    const adapter = new ApiServerAdapter({ baseUrl: 'https://api.nav.test' });

    await expect(adapter.uploadFile(new File(['image'], 'wallpaper.webp'), 'wallpaper.webp'))
      .resolves.toBe('https://api.nav.test/uploads/wallpaper.webp');
  });

  it('returns false without changing the request contract on network failure', async () => {
    vi.restoreAllMocks();
    vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('offline'));
    const adapter = new ApiServerAdapter({ baseUrl: '' });
    await expect(adapter.saveSnapshot(data, data, '"old"')).resolves.toBeNull();
  });
});
