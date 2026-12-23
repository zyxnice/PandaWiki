// Page for tests/editor-create.test.mjs: creates the editor (editable, as the
// document editor does, and read-only) on stored content holding frames,
// block links and attachments with addresses the page must not use, records
// every frame or link that is given such an address at any moment, and reads
// back what saving, copying and exporting produce.
import { Editor, useTiptap } from '@ctzhian/tiptap';
import { createRoot } from 'react-dom/client';

// Harmless markers only: nothing here is meant to run.
const DATA_URL = 'data:text/html,<b>marker</b>';
const JS_URL = 'javascript:window.__marker=1';
const esc = (s: string) => s.replace(/&/g, '&amp;').replace(/"/g, '&quot;');
export const CONTENT = [
  '<p>START</p>',
  `<iframe src="${esc(DATA_URL)}" width="100%" height="60"></iframe>`,
  `<iframe src="${JS_URL}" width="100%" height="60"></iframe>`,
  '<iframe src="https://example.com/" width="100%" height="60"></iframe>',
  `<a type="block" href="${JS_URL}">BLOCK_LINK</a>`,
  `<div data-tag="attachment" data-url="${JS_URL}" data-title="f.pdf" data-size="1" data-type="block"></div>`,
  '<p>END</p>',
].join('');

const isSafe = (v: string | null) => {
  try {
    return ['http:', 'https:'].includes(
      new URL(v || '', location.href).protocol,
    );
  } catch {
    return false;
  }
};
const seen: string[] = [];
const check = (el: Element, name: string, value: string | null) => {
  if (!value) return;
  if (el.tagName === 'IFRAME' && name === 'src' && !isSafe(value))
    seen.push(`iframe src ${value.slice(0, 20)}`);
  if (el.tagName === 'A' && name === 'href' && !isSafe(value))
    seen.push(`a href ${value.slice(0, 20)}`);
};
// every way the editor and React set these attributes
const setAttribute = Element.prototype.setAttribute;
Element.prototype.setAttribute = function (name: string, value: string) {
  check(this, name.toLowerCase(), String(value));
  return setAttribute.call(this, name, value);
};
for (const [proto, prop] of [
  [HTMLIFrameElement.prototype, 'src'],
  [HTMLAnchorElement.prototype, 'href'],
] as const) {
  const desc = Object.getOwnPropertyDescriptor(proto, prop)!;
  Object.defineProperty(proto, prop, {
    ...desc,
    set(value: string) {
      check(this, prop, String(value));
      desc.set!.call(this, value);
    },
  });
}

type Ref = ReturnType<typeof useTiptap>;
const refs: Record<string, Ref> = {};
const Page = ({ editable }: { editable: boolean }) => {
  const ref = useTiptap({
    content: CONTENT,
    editable,
    immediatelyRender: true,
    exclude: ['invisibleCharacters', 'youtube', 'mention'],
  });
  refs[editable ? 'editable' : 'readonly'] = ref;
  return <Editor editor={ref.editor} />;
};

const attrsOf = (ref: Ref) => {
  const out: Record<string, string>[] = [];
  ref.editor!.state.doc.descendants(node => {
    if (['iframe', 'blockLink', 'blockAttachment'].includes(node.type.name))
      out.push({
        type: node.type.name,
        src: node.attrs.src,
        href: node.attrs.href,
        url: node.attrs.url,
      });
  });
  return out;
};

(window as unknown as { editorCreate: Promise<unknown> }).editorCreate =
  (async () => {
    for (const editable of [true, false]) {
      const el = document.body.appendChild(document.createElement('div'));
      createRoot(el).render(<Page editable={editable} />);
    }
    await new Promise(r => setTimeout(r, 1500));
    const out: Record<string, unknown> = { seen };
    for (const [mode, ref] of Object.entries(refs)) {
      const editor = ref.editor!;
      const opened = attrsOf(ref);
      const html = ref.getHTML();
      const view = editor.view as unknown as {
        serializeForClipboard: (s: unknown) => { dom: HTMLElement };
      };
      const clipboard = view.serializeForClipboard(
        editor.state.doc.slice(0, editor.state.doc.content.size),
      ).dom.innerHTML;
      const markdown = ref.getMarkdown();
      // what was saved, opened again
      editor.commands.setContent(html);
      const reopened = attrsOf(ref);
      out[mode] = { opened, reopened, html, clipboard, markdown };
    }
    out.seen = seen;
    out.marker = (window as unknown as { __marker?: number }).__marker ?? 0;
    out.text = document.body.innerText;
    return out;
  })();
