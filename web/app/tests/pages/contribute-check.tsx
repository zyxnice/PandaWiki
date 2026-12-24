// Page for tests/contribute-check.test.mjs: the check of contributions
// (@panda-wiki/ui/contributeCheck) and the page readers see, to compare what
// the one reports with what the other shows.
import type { KBDetail } from '@/assets/type';
import { StoreContext } from '@/provider';
import { ThemeStoreProvider } from '@/provider/themeStore';
import Doc from '@/views/node';
import {
  Editor as EditorView,
  useTiptap,
  type UseTiptapReturn,
} from '@ctzhian/tiptap';
import {
  additionLabel,
  contributeAdditions,
} from '@panda-wiki/ui/contributeCheck';
import { useEffect } from 'react';
import { createRoot } from 'react-dom/client';

type Editor = NonNullable<UseTiptapReturn['editor']>;
interface Sample {
  markdown: boolean;
  before: string;
  now: string;
  limit?: number;
}

// a blank page has no cookies
Object.defineProperty(document, 'cookie', { get: () => '', set: () => {} });

const kbDetail = { base_url: '', settings: {} } as unknown as KBDetail;
const frame = () => new Promise(resolve => requestAnimationFrame(resolve));
let crashed = false;
const newRoot = () => {
  document.body.textContent = '';
  crashed = false;
  return createRoot(document.body.appendChild(document.createElement('div')), {
    onUncaughtError: () => (crashed = true),
  });
};
let root = newRoot();

let editor: Editor | undefined;
// one to edit rich text, which knows more syntax than the page of a reader:
// nothing below may depend on the other editors of a page
const Any = () => {
  const tiptap = useTiptap({ editable: true, immediatelyRender: false });
  useEffect(() => {
    editor = tiptap.editor ?? editor;
  }, [tiptap.editor]);
  return null;
};
root.render(<Any />);
const ready = (async () => {
  while (!editor) await frame();
})();

const check = ({ markdown, before, now, limit }: Sample) => {
  const start = performance.now();
  const result = {
    failed: '',
    added: [] as string[],
    links: [] as string[],
    ms: 0,
  };
  try {
    const { added, links } = contributeAdditions(
      editor!,
      { content: before, markdown },
      { content: now, markdown },
      limit,
    );
    result.added = added.map(additionLabel);
    result.links = links;
  } catch (error) {
    result.failed = String(error);
  }
  result.ms = performance.now() - start;
  return result;
};

/** what loads something, is drawn as a flowchart or a formula, or leaves the text */
const SHOWN =
  'img, source, iframe, frame, video, audio, embed, object, image, .node-flow, .node-inlineMath, .node-blockMath, .node-inlineAttachment, .node-blockAttachment, [style*="fixed"], [style*="url("], [style*="image-set("]';

/** opens the page of a document and lists what it shows besides text; null when it cannot be shown */
const read = async ({ markdown, now }: Sample, key: number) => {
  await ready;
  root.render(
    <ThemeStoreProvider themeMode='light'>
      <StoreContext.Provider value={{ kbDetail }}>
        <Doc
          key={key}
          node={{
            id: `n${key}`,
            type: 2,
            content: now,
            meta: { content_type: markdown ? 'md' : 'html' },
          }}
        />
      </StoreContext.Provider>
    </ThemeStoreProvider>,
  );
  let text: Element | null = null;
  // the page shows the source as plain text instead (SourceFallback)
  const asSource = () => document.querySelector('pre[data-copy-protected]');
  // (not before a frame: until then it may be that of the document before)
  do {
    await frame();
    text = document.querySelector('.tiptap.ProseMirror');
  } while (!text && !asSource() && !crashed);
  // the page sets the content once more in the next frame
  for (let i = 0; i < 3; i++) await frame();
  if (crashed) root = newRoot();
  if (crashed || !text || asSource()) return null;
  return [...text.querySelectorAll(SHOWN)]
    .filter(el => !el.closest('.node-inlineLink, .node-blockLink')) // the icon of a site
    .map(el => {
      const node = (el as any).pmViewDesc?.node;
      const address =
        node?.attrs?.code ||
        node?.attrs?.latex ||
        node?.attrs?.url ||
        el.getAttribute('src') ||
        el.getAttribute('poster');
      if (address) return `${node?.type.name ?? el.localName} ${address}`;
      return el.hasAttribute('style') && `style ${el.getAttribute('style')}`;
    })
    .filter(Boolean) as string[];
};

let editing: UseTiptapReturn['editor'];
const Editing = ({ html }: { html: string }) => {
  const { editor } = useTiptap({
    editable: true,
    content: html,
    immediatelyRender: true,
  });
  useEffect(() => {
    editing = editor;
  }, [editor]);
  return editor && <EditorView editor={editor} />;
};

Object.assign(window, {
  check: async (samples: Sample[]) => {
    await ready;
    return samples.map(check);
  },
  read: async (samples: Sample[]) => {
    const shown: (string[] | null)[] = [];
    for (const [i, it] of samples.entries()) shown.push(await read(it, i));
    return shown;
  },
  /** what the links of a document are given on the page of a reader and in the editor */
  links: async (html: string) => {
    const seen = () =>
      [...document.querySelectorAll('.ProseMirror .link-wrapper')].map(it => ({
        rel: it.querySelector('a[href]')?.getAttribute('rel'),
        html: it.outerHTML,
      }));
    await read({ markdown: false, before: '', now: html }, 0);
    const reader = seen();
    const text = document.querySelector('.ProseMirror')?.textContent;
    root.render(<Editing html={html} />);
    for (let i = 0; i < 10; i++) await frame();
    const opened: unknown[] = [];
    window.open = (...args) => {
      opened.push(args);
      return null;
    };
    document
      .querySelectorAll<HTMLElement>('.ProseMirror a[href]')
      .forEach(a => {
        const { x, y, width, height } = a.getBoundingClientRect();
        const at = {
          bubbles: true,
          cancelable: true,
          clientX: x + width / 2,
          clientY: y + height / 2,
        };
        a.dispatchEvent(new MouseEvent('mousedown', at));
        a.dispatchEvent(new MouseEvent('mouseup', at));
      });
    return { reader, text, editor: seen(), saved: editing!.getHTML(), opened };
  },
});
