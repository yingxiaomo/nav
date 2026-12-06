import React, { act, useEffect, useState } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { toast } from 'sonner';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { DEFAULT_DATA, type DataSchema, type LinkItem } from '@/lib/types/types';
import * as tree from '@/lib/utils/tree';
import { ManageLinksTab } from './manage-links-tab';
import { GeneralTab } from './general-tab';
import { StorageTab } from './storage-tab';

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn(), info: vi.fn(), warning: vi.fn() } }));

let root: Root;
let container: HTMLDivElement;
let latest: DataSchema;

function fixture(): DataSchema {
  return {
    ...structuredClone(DEFAULT_DATA),
    categories: [{ id: 'cat', title: 'Bookmarks', icon: '', links: [
      { id: 'link', title: 'Saved', url: 'https://example.com' },
      // 后端 children,omitempty：空文件夹往返后没有 children 键
      { id: 'folder', title: 'Empty Folder', url: '', type: 'folder' },
    ] }],
    todos: [{ id: 'todo', text: 'Keep me', completed: false, createdAt: 1 }],
    notes: [{ id: 'note', title: 'Keep me too', content: 'body', updatedAt: 1 }],
  };
}
function Harness({ initial, render }: {
  initial: DataSchema;
  render: (data: DataSchema, setData: React.Dispatch<React.SetStateAction<DataSchema>>) => React.ReactNode;
}) {
  const [data, setData] = useState(initial);
  useEffect(() => { latest = data; });
  return <>{render(data, setData)}</>;
}
async function flush(milliseconds = 1) {
  await act(async () => { await vi.advanceTimersByTimeAsync(milliseconds); });
}
async function mount(node: React.ReactNode) {
  await act(async () => root.render(node));
  await flush();
}
async function mountManageLinks(initial: DataSchema) {
  await mount(<Harness initial={initial} render={(data, setData) => (
    <ManageLinksTab localData={data} setLocalData={update => {
      const next = update(latest);
      if (next === latest) return false;
      latest = next;
      setData(next);
      return true;
    }} />
  )} />);
}
function button(text: string, scope: ParentNode = document) {
  const match = [...scope.querySelectorAll('button')].find(item => item.textContent?.trim() === text);
  expect(match, `button ${text}`).toBeTruthy();
  return match!;
}
async function click(element: HTMLElement) {
  await act(async () => {
    element.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }));
    element.click();
  });
  await flush();
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  localStorage.clear();
  vi.clearAllMocks();
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
});
afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  vi.clearAllTimers();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('ManageLinksTab: empty folders after a backend round trip', () => {
  it('lists the folder as a move target and keeps the moved link inside it', async () => {
    await mountManageLinks(fixture());
    await click(document.querySelectorAll<HTMLButtonElement>('button[title="移动到..."]')[0]);
    await click(button('Empty Folder', document.querySelector('[role="dialog"]')!));

    const links = latest.categories[0].links;
    expect(links.map(item => item.id)).toEqual(['folder']);
    expect(links[0].children?.map(item => item.id)).toEqual(['link']);
  });
});

describe('ManageLinksTab: batch move', () => {
  function batchFixture() {
    const data = fixture();
    const first = data.categories[0];
    first.links.push(
      { id: 'parent', title: 'Parent', url: '', type: 'folder', children: [
        { id: 'child', title: 'Child', url: '', type: 'folder', children: [
          { id: 'grandchild', title: 'Grandchild', url: '', type: 'folder' },
        ] },
        { id: 'sibling', title: 'Sibling', url: '', type: 'folder' },
      ] },
      { id: 'second', title: 'Second', url: 'https://example.org' },
    );
    return data;
  }
  function title(text: string) {
    return document.querySelector<HTMLElement>(`span[title="${text}"]`)!;
  }
  async function select(text: string) {
    const row = title(text).closest('[aria-roledescription="sortable"]')!;
    await click(row.firstElementChild as HTMLElement);
  }
  async function openMove() {
    await click(button('批量移动'));
    return document.querySelector('[role="dialog"]')!;
  }

  it.each([false, true])('moves selected roots in selection order (target already populated: %s)', async (populated) => {
    const initial = batchFixture();
    const existing: LinkItem[] = populated ? [{ id: 'existing', title: 'Existing link', url: 'https://example.net' }] : [];
    if (populated) initial.categories[0].links[1].children = existing;
    await mountManageLinks(initial);
    await click(title('Parent'));
    await select('Child');
    await click(button('返回'));
    await select('Second');
    await select('Parent');
    await select('Saved');
    const dialog = await openMove();

    const options = [...dialog.querySelectorAll('button')].map(item => item.textContent?.trim());
    expect(options).toContain('Bookmarks');
    for (const name of ['Parent', 'Child', 'Grandchild', 'Sibling']) expect(options).not.toContain(name);
    await click(button('Empty Folder', dialog));

    const links = latest.categories[0].links;
    expect(links.map(item => item.id)).toEqual(['folder']);
    expect(links[0].children?.map(item => item.id)).toEqual([...existing.map(item => item.id), 'second', 'parent', 'link']);
    expect(links[0].children?.find(item => item.id === 'parent')?.children).toEqual(initial.categories[0].links[2].children);
    expect(toast.success).toHaveBeenCalledTimes(1);
  });

  it.each(['missing', 'link', 'descendant'] as const)('rejects a stale destination that is now %s', async (kind) => {
    const rendered = batchFixture();
    let actual = rendered;
    const commit = vi.fn();
    const setData = (update: (draft: DataSchema) => DataSchema) => {
      const next = update(actual);
      if (next === actual) return false;
      commit(next);
      return true;
    };
    await mount(<ManageLinksTab localData={rendered} setLocalData={setData} />);
    await select('Parent');
    const dialog = await openMove();
    const destination = button('Empty Folder', dialog);

    // The draft can change between rendering the option and applying the updater.
    actual = structuredClone(rendered);
    const links = actual.categories[0].links;
    const target = links[1];
    if (kind === 'missing') links.splice(1, 1);
    if (kind === 'link') target.type = 'link';
    if (kind === 'descendant') {
      links[2].children!.push(target);
      links.splice(1, 1);
    }
    const before = structuredClone(actual);
    await click(destination);

    expect(actual).toEqual(before);
    expect(commit).not.toHaveBeenCalled();
    expect(toast.success).not.toHaveBeenCalled();
    expect(toast.error).toHaveBeenCalledTimes(1);
  });

  it('discards all staged changes if a later insertion fails', async () => {
    const insert = tree.moveNodeToTree;
    const spy = vi.spyOn(tree, 'moveNodeToTree').mockImplementationOnce(insert).mockReturnValueOnce(false);
    const initial = batchFixture();
    const before = structuredClone(initial);
    await mountManageLinks(initial);
    await select('Saved');
    await select('Second');
    const dialog = await openMove();
    await click(button('Empty Folder', dialog));

    expect(spy).toHaveBeenCalledTimes(2);
    expect(latest).toBe(initial);
    expect(latest).toEqual(before);
    expect(toast.success).not.toHaveBeenCalled();
    expect(toast.error).toHaveBeenCalledTimes(1);
  });
});

describe('GeneralTab: autosave keeps the last change', () => {
  it('sends the pending autosave immediately when the tab unmounts', async () => {
    const onSave = vi.fn().mockResolvedValue(true);
    await mount(<Harness initial={fixture()} render={(data, setData) => <GeneralTab localData={data} setLocalData={setData} onSave={onSave} />} />);
    await click(button('直显模式'));
    expect(onSave).not.toHaveBeenCalled();

    await act(async () => root.render(null));
    await flush(1000);
    expect(onSave).toHaveBeenCalledTimes(1);
    expect(onSave.mock.calls[0][0].settings.homeLayout).toBe('list');
  });

  it('applies an uploaded wallpaper without rolling back edits made during the upload', async () => {
    const initial = fixture();
    initial.settings = { ...initial.settings, title: 'Before', wallpaperType: 'url' };
    let finishUpload!: (url: string) => void;
    const uploadWallpaper = vi.fn(() => new Promise<string>(resolve => { finishUpload = resolve; }));
    const onSave = vi.fn().mockResolvedValue(true);
    await mount(<Harness initial={initial} render={(data, setData) =>
      <GeneralTab localData={data} setLocalData={setData} onSave={onSave} uploadWallpaper={uploadWallpaper} />} />);

    const fileInput = document.querySelector<HTMLInputElement>('input[type="file"]')!;
    Object.defineProperty(fileInput, 'files', { value: [new File(['x'], 'wall.png', { type: 'image/png' })] });
    await act(async () => { fileInput.dispatchEvent(new Event('change', { bubbles: true })); });
    const titleInput = [...document.querySelectorAll<HTMLInputElement>('input')].find(input => input.value === 'Before')!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(titleInput, 'Edited');
      titleInput.dispatchEvent(new Event('input', { bubbles: true }));
    });
    await act(async () => finishUpload('https://cdn.example.com/wall.webp'));
    await flush();

    expect(latest.settings).toMatchObject({ title: 'Edited', wallpaperType: 'url', wallpaper: 'https://cdn.example.com/wall.webp' });
    expect(onSave).toHaveBeenCalledTimes(1);
    expect(onSave.mock.calls[0][0].settings).toMatchObject({ title: 'Edited', wallpaper: 'https://cdn.example.com/wall.webp' });
  });
});

describe('StorageTab: restore default template', () => {
  it('replaces bookmarks only and keeps existing todos and notes', async () => {
    const template = { settings: { ...DEFAULT_DATA.settings, title: 'Template' }, categories: [{ id: 'tpl', title: 'Template', icon: '', links: [] }] };
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => structuredClone(template) }));
    const onSave = vi.fn().mockResolvedValue(true);
    const data = fixture();
    await mount(<StorageTab config={{ type: 'github' }} setConfig={vi.fn()} localData={data} setLocalData={vi.fn()} onSave={onSave} />);

    await click(button('恢复默认模板'));
    await click(button('恢复', document.querySelector('[role="dialog"]')!));
    await click(button('恢复', document.querySelector('[role="dialog"]')!));

    expect(onSave).toHaveBeenCalledTimes(1);
    const saved: DataSchema = onSave.mock.calls[0][0];
    expect(saved.categories.map(category => category.id)).toEqual(['tpl']);
    expect(saved.todos).toEqual(data.todos);
    expect(saved.notes).toEqual(data.notes);
  });
});
