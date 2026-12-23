// Page for tests/source-fallback.test.mjs: renders the document page
// (views/node) and the contribution editor (views/editor/edit) with documents
// the editor cannot read, and with ordinary ones, one React root per case.
// Their data and the surrounding page come from stubs (see the test file);
// SourceFallback, CopyProtection and the editor are the real ones.
import CopyProtection from '@/components/copyProtection';
import Doc from '@/views/node';
import Edit from '@/views/editor/edit';
import { createRoot } from 'react-dom/client';
import { FAIL_MARK, setDetail } from './source-fallback-stubs';

type Result = {
  text: string;
  source: string | null;
  error: string;
  pre: { protected: boolean; userSelect: string } | null;
  copyBlocked: boolean | null;
  editor: boolean;
  wrapShown: boolean;
};

// HTML the editor parses (with DOMParser) fails on FAIL_MARK
const parseFromString = DOMParser.prototype.parseFromString;
DOMParser.prototype.parseFromString = function (
  this: DOMParser,
  ...args: Parameters<DOMParser['parseFromString']>
) {
  if (String(args[0]).includes(FAIL_MARK))
    throw new Error('TECHNICAL_DETAIL parse failed');
  return parseFromString.apply(this, args);
} as typeof DOMParser.prototype.parseFromString;

// what the page writes to the console and errors nothing caught
const logged: string[] = [];
const consoleError = console.error;
console.error = (...args: unknown[]) => {
  logged.push(args.map(a => String((a as Error)?.message || a)).join(' '));
  consoleError.apply(console, args);
};
const uncaught: string[] = [];
window.addEventListener('error', e => uncaught.push(String(e.message)));
window.addEventListener('unhandledrejection', e =>
  uncaught.push(String(e.reason?.message || e.reason)),
);

// markers of anything in a document that would run: none may
(window as unknown as { marker: number }).marker = 0;

// a document whose Markdown the editor cannot read (the lazy continuation of
// a list in a quote), with an image that must stay text
const BROKEN_MD = '> 1. \nSECRET_TEXT <img src=x onerror="window.marker=1">';
const BROKEN_HTML = `<p>${FAIL_MARK} SECRET_TEXT</p><img src=x onerror="window.marker=2">`;

// an emoji in the text after a block in a list item, and an image paragraph
const EMOJI_MD =
  '- 一\n\n  ```js\n  a\n  ```\n  后文 😀 GOOD_TEXT\n\n![图](/a.png)\n';

const CASES: {
  name: string;
  page: 'doc' | 'edit';
  content: string;
  type: 'md' | 'html';
  /** the editor opens and fails after a change was made in it */
  late?: boolean;
}[] = [
  { name: 'doc-md', page: 'doc', content: BROKEN_MD, type: 'md' },
  { name: 'doc-html', page: 'doc', content: BROKEN_HTML, type: 'html' },
  { name: 'doc-ok', page: 'doc', content: '# 标题\n\nGOOD_TEXT', type: 'md' },
  // displayed when the editor is created, but setting the same content again
  // (as the page does) fails: the body stays as displayed
  { name: 'doc-emoji', page: 'doc', content: EMOJI_MD, type: 'md' },
  { name: 'edit-md', page: 'edit', content: BROKEN_MD, type: 'md' },
  { name: 'edit-html', page: 'edit', content: BROKEN_HTML, type: 'html' },
  { name: 'edit-ok', page: 'edit', content: '<p>GOOD_TEXT</p>', type: 'html' },
  {
    name: 'edit-late',
    page: 'edit',
    content: '<p>GOOD_TEXT</p>',
    type: 'html',
    late: true,
  },
  // a new contribution has no stored text to show
  {
    name: 'edit-new-late',
    page: 'edit',
    content: '',
    type: 'html',
    late: true,
  },
];

const settle = async () => {
  for (let i = 0; i < 6; i++) {
    await new Promise(r => requestAnimationFrame(() => r(null)));
    await new Promise(r => setTimeout(r, 50));
  }
};

/** Changes the document in the open editor, then makes the editor fail. */
async function failLater(el: Element) {
  const { editor } = el.querySelector('.ProseMirror') as HTMLElement & {
    editor: { commands: { insertContent: (value: string) => boolean } };
  };
  // well after the first display
  await new Promise(r => setTimeout(r, 1000));
  editor.commands.insertContent('LATE_EDIT');
  await settle();
  // displaying a link loads its icon
  const Image = window.Image;
  window.Image = function () {
    throw new Error('TECHNICAL_DETAIL late failure');
  } as unknown as typeof window.Image;
  try {
    editor.commands.insertContent('<a href="https://a.test/">x</a>');
  } catch {
    // the failure is in the editor's own update
  }
  await settle();
  window.Image = Image;
}

/** Selects the text of the element and reports whether copying it was stopped. */
function copyBlocked(el: Element) {
  const range = document.createRange();
  range.selectNodeContents(el);
  const sel = window.getSelection()!;
  sel.removeAllRanges();
  sel.addRange(range);
  const event = new ClipboardEvent('copy', {
    bubbles: true,
    cancelable: true,
    clipboardData: new DataTransfer(),
  });
  el.dispatchEvent(event);
  sel.removeAllRanges();
  return event.defaultPrevented;
}

const app = document.body.appendChild(document.createElement('div'));

(window as unknown as { sourceFallback: Promise<unknown> }).sourceFallback =
  (async () => {
    const out: Record<string, Result> = {};
    for (const c of CASES) {
      setDetail({
        id: c.name,
        content: c.content,
        meta: { content_type: c.type },
      });
      const el = app.appendChild(document.createElement('section'));
      let error = '';
      const root = createRoot(el, {
        onUncaughtError: e => {
          error = String((e as Error)?.message || e);
        },
      });
      root.render(
        <>
          <CopyProtection />
          {c.page === 'doc' ? (
            <Doc
              node={{
                id: c.name,
                content: c.content,
                meta: { content_type: c.type },
              }}
            />
          ) : (
            <Edit />
          )}
        </>,
      );
      await settle();
      if (c.late) await failLater(el);
      const pre = el.querySelector('pre');
      out[c.name] = {
        text: el.textContent || '',
        source: pre && pre.textContent,
        error,
        pre: pre && {
          protected: pre.hasAttribute('data-copy-protected'),
          userSelect: getComputedStyle(pre).userSelect,
        },
        copyBlocked: pre && copyBlocked(pre),
        editor: !!el.querySelector('.ProseMirror'),
        wrapShown: !!el.querySelector('[data-testid="wrap"]'),
      };
      root.unmount();
      el.remove();
    }
    return {
      results: out,
      logged,
      uncaught,
      marker: (window as unknown as { marker: number }).marker,
    };
  })();
