import React, { act, useEffect, useState } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { DEFAULT_DATA, type DataSchema } from '@/lib/types/types';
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
    await mount(<Harness initial={fixture()} render={(data, setData) => <ManageLinksTab localData={data} setLocalData={setData} />} />);
    await click(document.querySelectorAll<HTMLButtonElement>('button[title="移动到..."]')[0]);
    await click(button('Empty Folder', document.querySelector('[role="dialog"]')!));

    const links = latest.categories[0].links;
    expect(links.map(item => item.id)).toEqual(['folder']);
    expect(links[0].children?.map(item => item.id)).toEqual(['link']);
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
