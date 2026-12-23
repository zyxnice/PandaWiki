// Page for tests/contribute-check.test.mjs: the check of contributions
// (@panda-wiki/ui/contributeCheck) and the page readers see, to compare what
// the one reports with what the other shows.
import type { KBDetail } from '@/assets/type';
import { StoreContext } from '@/provider';
import { ThemeStoreProvider } from '@/provider/themeStore';
import Doc from '@/views/node';
import { useTiptap, type UseTiptapReturn } from '@ctzhian/tiptap';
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
const Any = () => {
  const tiptap = useTiptap({ editable: false, immediatelyRender: false });
  useEffect(() => {
    editor = tiptap.editor ?? editor;
  }, [tiptap.editor]);
  return null;
};
root.render(<Any />);
const ready = (async () => {
  while (!editor) await frame();
  return (editor as any).markdown.instance;
})();

const check = ({ markdown, before, now, limit }: Sample) => {
  const start = performance.now();
  const result = { failed: '', added: [] as string[], ms: 0 };
  try {
    result.added = contributeAdditions(
      editor!,
      { content: before, markdown },
      { content: now, markdown },
      limit,
    ).map(additionLabel);
  } catch (error) {
    result.failed = String(error);
  }
  result.ms = performance.now() - start;
  return result;
};

/** what loads something, is drawn as a flowchart or leaves the text */
const SHOWN =
  'img, source, iframe, frame, video, audio, embed, object, image, .node-flow, .node-inlineAttachment, .node-blockAttachment, [style*="fixed"], [style*="url("], [style*="image-set("]';

/** opens the page of a document and lists what it shows besides text; null when it cannot be shown */
const read = async ({ markdown, now }: Sample, key: number) => {
  // as on a page just loaded: every editor adds its syntax to the same marked
  const marked = await ready;
  marked.setOptions(marked.getDefaults());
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
  while (!text && !asSource() && !crashed) {
    await frame();
    text = document.querySelector('.tiptap.ProseMirror');
  }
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
        node?.attrs?.url ||
        el.getAttribute('src') ||
        el.getAttribute('poster');
      if (address) return `${node?.type.name ?? el.localName} ${address}`;
      return el.hasAttribute('style') && `style ${el.getAttribute('style')}`;
    })
    .filter(Boolean) as string[];
};

Object.assign(window, {
  /** also: whether the editors of the page still have their own syntax */
  check: async (samples: Sample[]) => {
    const marked = await ready;
    const syntax = marked.defaults.extensions;
    const results = samples.map(check);
    return { results, kept: marked.defaults.extensions === syntax };
  },
  read: async (samples: Sample[]) => {
    const shown: (string[] | null)[] = [];
    for (const [i, it] of samples.entries()) shown.push(await read(it, i));
    return shown;
  },
});
