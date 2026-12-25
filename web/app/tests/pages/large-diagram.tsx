// Page for tests/large-diagram.test.mjs: opens documents with diagrams on the
// document page (views/node), one React root each, and reports whether they
// are drawn, when, and what copying them gives.
import Doc from '@/views/node';
import type { UseTiptapReturn } from '@ctzhian/tiptap';
import { createRoot } from 'react-dom/client';

const body = document.body;
const frame = () => new Promise(r => requestAnimationFrame(r));
const button = (el: Element) =>
  [...el.querySelectorAll('button')].find(it =>
    it.textContent?.includes('点击显示'),
  );

/** until every diagram is drawn, wrong, or waits for a click */
async function settled(el: Element) {
  const isOpen = () => {
    const charts = [...el.querySelectorAll('.node-flow')];
    return (
      charts.length > 0 &&
      charts.every(it => it.querySelector('svg') || it.textContent)
    );
  };
  while (!isOpen()) await frame();
  // laid out and on the screen
  await frame();
  await new Promise(r => setTimeout(r));
}

const report = (el: Element, start: number) => ({
  ms: Math.round(performance.now() - start),
  charts: el.querySelectorAll('.node-flow svg[id^="mermaid"]').length,
  buttons: [...el.querySelectorAll('.node-flow button')].map(
    it => it.textContent,
  ),
  sources: [...el.querySelectorAll('.node-flow pre')].map(it => it.textContent),
  text: [...el.querySelectorAll('.node-flow')].map(it =>
    it.querySelector('svg') ? '' : it.textContent,
  ),
});

const show = async (content: string, type: 'md' | 'html', click = false) => {
  const el = body.appendChild(document.createElement('section'));
  const root = createRoot(el);
  const start = performance.now();
  root.render(
    <Doc node={{ id: 'doc', content, meta: { content_type: type } }} />,
  );
  await settled(el);
  // the page sets the content a second time
  await new Promise(r => setTimeout(r, 100));
  await settled(el);
  const opened = report(el, start);
  const { editor } = el.querySelector('.ProseMirror') as unknown as {
    editor: UseTiptapReturn['editor'] & { getMarkdown: () => string };
  };
  const saved = () => ({
    html: editor.getHTML(),
    markdown: type === 'md' ? editor.getMarkdown() : '',
    copied: editor.view.serializeForClipboard(
      editor.state.doc.slice(0, editor.state.doc.content.size),
    ).dom.innerHTML,
  });
  const before = saved();
  let clicked;
  if (click) {
    const from = performance.now();
    // drawn in a task of its own, after a frame that says so: nothing is
    // shown while it is drawn
    const { setTimeout } = window;
    const tasks: (() => void)[] = [];
    window.setTimeout = ((task: () => void) =>
      tasks.push(task)) as unknown as typeof setTimeout;
    button(el)!.click();
    for (let i = 0; i < 20; i++) await frame();
    const said = el.querySelector('.node-flow button')?.textContent;
    window.setTimeout = setTimeout;
    for (const task of tasks) task();
    while (el.querySelector('.node-flow button')) await frame();
    clicked = { ...report(el, from), said };
  }
  const after = saved();
  root.unmount();
  el.remove();
  return { opened, clicked, before, after };
};

Object.assign(window, { show });
