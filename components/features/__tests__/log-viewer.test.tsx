import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { LogViewer } from '../log-viewer';

let root: Root;
let container: HTMLDivElement;
let source: EventTarget & { onmessage?: (event: MessageEvent) => void; close: ReturnType<typeof vi.fn> };

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('EventSource', vi.fn(function () {
    source = Object.assign(new EventTarget(), { close: vi.fn() });
    return source;
  }));
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
});

afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  vi.unstubAllGlobals();
});

it('preserves multiline log whitespace and closes on the genuine end event', async () => {
  await act(async () => root.render(<LogViewer containerName="test" baseUrl="" onClose={() => {}} />));
  const data = 'alpha\n\n  stack trace\nevent: end';
  await act(async () => source.onmessage!(new MessageEvent('message', { data })));
  const line = [...container.querySelectorAll('div')].find(el => el.textContent === data && el.children.length === 0)!;
  expect(line.className).toContain('whitespace-pre-wrap');
  expect(source.close).not.toHaveBeenCalled();
  source.dispatchEvent(new Event('end'));
  expect(source.close).toHaveBeenCalledTimes(1);
  await act(async () => root.unmount());
  expect(source.close).toHaveBeenCalledTimes(2);
});
