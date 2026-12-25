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
  COMPONENTS,
  contributeAdditions,
  editPage,
  isListed,
  LIMITS,
  measureDoc,
  openedIn,
  readerPage,
} from '@panda-wiki/ui/contributeCheck';
import { useEffect, type ReactNode } from 'react';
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
const wait = (ms: number) => new Promise(resolve => setTimeout(resolve, ms));

/** a place of its own on the page for one document */
class Place {
  crashed = false;
  dom = document.body.appendChild(document.createElement('div'));
  root = createRoot(this.dom, { onUncaughtError: () => (this.crashed = true) });
  get text() {
    return this.dom.querySelector('.tiptap.ProseMirror');
  }
  /** shows a document until the editor is done changing it by itself */
  async show(node: ReactNode) {
    this.root.render(node);
    // the page of a reader may show the source as plain text (SourceFallback)
    const asSource = () => this.dom.querySelector('pre[data-copy-protected]');
    while (!this.text && !asSource() && !this.crashed) await frame();
    // ids of headings and, on the page of a reader, the content once more in
    // the next frame, formulas after 100 ms (counted from the first timer
    // after the view is there), widths of columns
    for (let i = 0; i < 3; i++) await frame();
    await wait(200);
    return this.crashed || asSource() ? null : this.text;
  }
  remove() {
    this.root.unmount();
    this.dom.remove();
  }
}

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
new Place().root.render(<Any />);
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
  'img, source, iframe, frame, video, audio, embed, object, image, .node-flow, .node-inlineMath, .node-blockMath, .node-inlineAttachment, .node-blockAttachment, .node-uploadProgress, .node-excalidraw, [style*="fixed"], [style*="url("], [style*="image-set("]';

const listed = (text: Element) =>
  [...text.querySelectorAll(SHOWN)]
    .filter(el => !el.closest('.node-inlineLink, .node-blockLink')) // the icon of a site
    .map(el => {
      const node = (el as any).pmViewDesc?.node;
      const address =
        node?.attrs?.code ||
        node?.attrs?.latex ||
        node?.attrs?.url ||
        el.getAttribute('src') ||
        el.getAttribute('poster');
      const type = node?.type.name ?? el.localName;
      if (address || /^(uploadProgress|excalidraw)$/.test(type))
        return `${type} ${address ?? ''}`;
      return el.hasAttribute('style') && `style ${el.getAttribute('style')}`;
    })
    .filter(Boolean) as string[];

/** a document without what may differ: random ids */
const settled = (doc: unknown) =>
  JSON.stringify(doc, (key, value) => (key === 'id' ? undefined : value));

/**
 * The view of columns changes their widths when these do not add up, which the
 * check leaves out; the plugin of tables then corrects those in the columns.
 * Gives the columns of the check the widths they have on the page.
 */
const withWidthsOf = (opened: Editor, checked: Editor) => {
  const widths: unknown[] = [];
  opened.state.doc.descendants(it => {
    if (it.type.name === 'flipGridColumn') widths.push(it.attrs.width);
  });
  const { doc, tr } = checked.state;
  doc.descendants((it, pos) => {
    if (it.type.name !== 'flipGridColumn') return;
    const width = widths.shift();
    if (width !== it.attrs.width)
      tr.setNodeMarkup(pos, undefined, { ...it.attrs, width });
  });
  if (tr.docChanged) checked.view.dispatch(tr);
  return checked;
};

// the view of a picture without a width loads it once more to get one, and
// gives it 400 when it cannot: not before the documents are compared, as this
// also moves a picture that stands where none may be
const unloaded = new Set<{ onerror?: () => void }>();
window.Image = class {
  onerror?: () => void;
  constructor() {
    unloaded.add(this);
  }
} as unknown as typeof Image;
const pictures = async () => {
  // on a slow machine some only appear now
  do {
    for (const it of unloaded) it.onerror?.();
    unloaded.clear();
    await wait(50);
    for (let i = 0; i < 2; i++) await frame();
  } while (unloaded.size > 0);
};

/** the page of a reader */
const Reader = ({ markdown, now }: Sample) => (
  <ThemeStoreProvider themeMode='light'>
    <StoreContext.Provider value={{ kbDetail }}>
      <Doc
        node={{
          id: 'n',
          type: 2,
          content: now,
          meta: { content_type: markdown ? 'md' : 'html' },
        }}
      />
    </StoreContext.Provider>
  </ThemeStoreProvider>
);

let editing: UseTiptapReturn['editor'];
/** the editor of the console (admin/src/pages/document/editor/edit/Wrap.tsx) */
const Editing = ({ markdown, now }: Sample) => {
  const { editor } = useTiptap({
    ...editPage(markdown),
    content: now,
    immediatelyRender: true,
  });
  useEffect(() => {
    editing = editor;
  }, [editor]);
  return editor && <EditorView editor={editor} />;
};

/**
 * Opens a document and lists what it shows besides text; null when it cannot
 * be shown. differs: what the check compares is not what the page has now.
 */
const open = async (sample: Sample, reader: boolean) => {
  await ready;
  const place = new Place();
  const text = await place.show(
    reader ? <Reader {...sample} /> : <Editing {...sample} />,
  );
  let differs = '';
  let saved = true;
  if (text) {
    const opened: Editor = (text as any).editor;
    const { now: content, markdown } = sample;
    const now = settled(opened.getJSON());
    let checked = '';
    try {
      const page = reader ? readerPage : editPage;
      const body = { content, markdown };
      checked = settled(
        withWidthsOf(opened, openedIn(editor!, page, body, Infinity)).getJSON(),
      );
    } catch (error) {
      checked = String(error);
    }
    if (checked !== now) differs = `${now}\nfor the check: ${checked}`;
    try {
      opened.getHTML();
    } catch {
      saved = false;
    }
  }
  const close = () => {
    const shown = text && listed(text);
    place.remove();
    return { shown, differs, saved };
  };
  return close;
};

/** several at a time: most of the time they only wait */
const AT_A_TIME = 10;
const showAll = async (samples: Sample[], reader: boolean) => {
  const out: { shown: string[] | null; differs: string; saved: boolean }[] = [];
  for (let i = 0; i < samples.length; i += AT_A_TIME) {
    const opened = await Promise.all(
      samples.slice(i, i + AT_A_TIME).map(it => open(it, reader)),
    );
    await pictures();
    out.push(...opened.map(close => close()));
  }
  return out;
};

Object.assign(window, {
  limits: LIMITS,
  check: async (samples: Sample[]) => {
    await ready;
    return samples.map(check);
  },
  /**
   * The nodes and marks of the editor of each page that a component draws
   * (all with a view of their own, to be sure), and which of them have no
   * limit in limits.ts, or are not counted for the one they have.
   */
  components: async () => {
    await ready;
    const all = new Set<string>();
    const unlimited = new Set<string>();
    for (const page of [readerPage, editPage])
      for (const markdown of [false, true]) {
        const body = { content: 'a', markdown };
        const { extensionManager, schema } = openedIn(
          editor!,
          page,
          body,
          Infinity,
        );
        const { nodeViews, markViews } = extensionManager;
        for (const type of [
          ...Object.keys(nodeViews),
          ...Object.keys(markViews),
        ]) {
          all.add(type);
          const key = COMPONENTS[type];
          // fifty of it, with as little as it can have inside
          const node = schema.nodes[type]?.createAndFill();
          const text = schema.text('a');
          const paragraph = schema.nodes.paragraph;
          const one = !node
            ? text.mark([schema.marks[type].create()])
            : node.isInline
              ? node
              : null;
          const doc = schema.nodes.doc.create(
            null,
            Array.from({ length: 50 }, () =>
              one ? paragraph.create(null, [text, one, text]) : node!,
            ),
          );
          const found = key && measureDoc(doc, markdown)[key];
          if (!found || found.n < 50) unlimited.add(`${type}: ${key}`);
        }
      }
    return { all: [...all].sort(), unlimited: [...unlimited] };
  },
  /**
   * The attributes of all nodes and marks of the editor of each page that
   * limits.ts does not know, and whether it counts what is in such a one.
   */
  unlisted: async () => {
    await ready;
    const unknown = new Set<string>();
    let all = 0;
    let counted: unknown;
    for (const page of [readerPage, editPage])
      for (const markdown of [false, true]) {
        const body = { content: 'a', markdown };
        const { schema } = openedIn(editor!, page, body, Infinity);
        for (const types of [schema.nodes, schema.marks])
          for (const [type, { spec }] of Object.entries(types))
            for (const attr of Object.keys(spec.attrs ?? {})) {
              all++;
              if (!isListed(type, attr)) unknown.add(`${type}.${attr}`);
            }
        // as if they had just been added
        const text = 'a'.repeat(1500);
        const leaf = (
          type: string,
          attrs: Record<string, unknown>,
          isInline: boolean,
        ): Parameters<typeof measureDoc>[0] => ({
          type: { name: type },
          attrs,
          marks: [{ type: { name: 'newMark' }, attrs: { note: text } }],
          isTextblock: false,
          isInline,
          isLeaf: true,
          childCount: 0,
          child: () => null as never,
        });
        const block = (
          name: string,
          children: Parameters<typeof measureDoc>[0][],
        ) => ({
          ...leaf(name, {}, false),
          marks: [],
          isTextblock: name === 'paragraph',
          isLeaf: false,
          childCount: children.length,
          child: (i: number) => children[i],
        });
        const found = measureDoc(
          block('doc', [
            block('paragraph', [leaf('newInline', { label: text }, true)]),
            leaf('newBlock', { label: text + text }, false),
          ]),
          markdown,
        );
        counted = found.paragraph?.map(it => it.size);
      }
    return { all, unknown: [...unknown], counted };
  },
  /** the page of a reader */
  read: (samples: Sample[]) => showAll(samples, true),
  /** the page to edit in the console */
  edit: (samples: Sample[]) => showAll(samples, false),
  /**
   * How much of the code on the page of a reader has a color.
   * @param slow count the time it takes; otherwise the clock stands still, and
   *   how fast the computer is makes no difference
   */
  colors: async (samples: Sample[], slow = false) => {
    const out: {
      colored: number;
      blocks: number;
      length: number;
      oneWay: boolean;
      scrolls: boolean;
    }[] = [];
    for (const sample of samples) {
      const place = new Place();
      const at = performance.now();
      if (!slow) performance.now = () => at;
      const text = await place.show(<Reader {...sample} />);
      delete (performance as { now?: unknown }).now; // ours
      out.push({
        colored: text?.querySelectorAll('[class*="hljs-"]').length ?? 0,
        // blocks of code that have some
        blocks: [...(text?.querySelectorAll('pre') ?? [])].filter(it =>
          it.querySelector('[class*="hljs-"]'),
        ).length,
        length: text?.querySelector('code')?.textContent?.length ?? 0,
        // shown from left to right only
        oneWay: !!text?.querySelector('pre [style*="bidi-override"]'),
        // not wrapped
        scrolls: !!text?.querySelector('pre [style*="overflow-x: auto"]'),
      });
      place.remove();
    }
    return out;
  },
  /** what the links of a document are given on the page of a reader and in the editor */
  links: async (html: string) => {
    await ready;
    const sample = { markdown: false, before: '', now: html };
    const seen = () =>
      [...document.querySelectorAll('.ProseMirror .link-wrapper')].map(it => ({
        rel: it.querySelector('a[href]')?.getAttribute('rel'),
        html: it.outerHTML,
      }));
    const page = new Place();
    const text = (await page.show(<Reader {...sample} />))?.textContent;
    const reader = seen();
    page.remove();
    await new Place().show(<Editing {...sample} />);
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
