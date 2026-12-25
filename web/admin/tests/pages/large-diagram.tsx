// Page for tests/large-diagram.test.mjs: which diagrams are large, and what
// the editor, the version views and the preview of a contribution do with
// them.
import VersionDiff from '@/components/VersionDiff';
import ContributePreview from '@/pages/contribution/ContributePreview';
import { Editor, useTiptap, type UseTiptapReturn } from '@ctzhian/tiptap';
import { isLargeFlow } from '@ctzhian/tiptap/dist/extension/component/Flow/utils';
import type { ReactNode } from 'react';
import { createRoot } from 'react-dom/client';

const ASK = '这张图比较大，点击显示';
const frame = () => new Promise(r => requestAnimationFrame(r));
const escape = (code: string) =>
  code.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;');
const html = (code: string, text = '文字') =>
  `<p>${text}</p><div data-type="flow" data-code="${escape(code)}"></div>`;

const charts = (el: Element) => [...el.querySelectorAll('.node-flow, .flow')];
const drawn = (el: Element) => el.querySelectorAll('svg[id^="mermaid"]').length;
const asks = (el: Element) =>
  [...el.querySelectorAll('button')].filter(it => it.textContent === ASK);

async function open(page: ReactNode, look: (el: Element) => Promise<unknown>) {
  const el = document.body.appendChild(document.createElement('section'));
  const root = createRoot(el);
  root.render(page);
  while (!charts(el).length) await frame();
  // time enough to start drawing, and to finish it
  for (let i = 0; i < 5; i++) await frame();
  while (
    charts(el).some(
      it =>
        !it.querySelector('svg[id^="mermaid"]') &&
        !asks(it).length &&
        !it.querySelector('pre'),
    )
  )
    await frame();
  const result = await look(el);
  root.unmount();
  el.remove();
  return result;
}

const state = (el: Element) => ({
  drawn: drawn(el),
  asks: asks(el).length,
  sources: [...el.querySelectorAll('pre')].map(it => it.textContent),
});

const run = async (small: string, large: string) => {
  const out: Record<string, unknown> = {};

  // the editor
  let ref: UseTiptapReturn;
  let updates = 0;
  const Edit = ({ code }: { code: string }) => {
    ref = useTiptap({
      content: html(code),
      contentType: 'html',
      editable: true,
      immediatelyRender: true,
      onUpdate: () => updates++,
    });
    return <Editor editor={ref.editor} />;
  };
  out['edit small'] = await open(<Edit code={small} />, async el => state(el));
  out['edit large'] = await open(<Edit code={large} />, async el => {
    const before = { ...state(el), html: ref.editor.getHTML() };
    updates = 0;
    asks(el)[0].click();
    while (!drawn(el)) await frame();
    const after = { ...state(el), html: ref.editor.getHTML() };
    // another code is asked for again
    ref.editor.commands.command(({ tr }) => {
      tr.doc.descendants((node, pos) => {
        if (node.type.name === 'flow')
          tr.setNodeAttribute(pos, 'code', node.attrs.code + '\n  A->>B: 新');
      });
      return true;
    });
    for (let i = 0; i < 5; i++) await frame();
    return { before, after, updates: updates - 1, changed: state(el) };
  });

  // one version, and two compared
  out['version small'] = await open(
    <VersionDiff newContent={html(small)} newContentType='html' />,
    async el => state(el),
  );
  for (const [name, content, type] of [
    ['html', html(large), 'html'],
    ['md', '文字\n\n```mermaid\n' + large + '\n```\n', 'md'],
  ])
    out[`version ${name}`] = await open(
      <VersionDiff newContent={content} newContentType={type} />,
      async el => state(el),
    );
  out.diff = await open(
    <VersionDiff
      oldContent={html(large, '旧')}
      oldContentType='html'
      newContent={html(large, '新')}
      newContentType='html'
    />,
    async el => state(el),
  );

  // the preview of a contribution draws it, and only then is done
  for (const [name, code] of Object.entries({ small, large })) {
    const el = document.body.appendChild(document.createElement('section'));
    const root = createRoot(el);
    out[`preview ${name}`] = await new Promise(resolve =>
      root.render(
        <ContributePreview
          content={html(code)}
          markdown={false}
          onDrawn={result =>
            resolve({ result, drawn: drawn(el), asks: asks(el).length })
          }
        />,
      ),
    );
    root.unmount();
    el.remove();
  }
  return out;
};

Object.assign(window, { run, isLargeFlow });
