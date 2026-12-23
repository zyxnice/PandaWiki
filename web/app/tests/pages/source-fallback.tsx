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

const CASES: {
  name: string;
  page: 'doc' | 'edit';
  content: string;
  type: 'md' | 'html';
}[] = [
  { name: 'doc-md', page: 'doc', content: BROKEN_MD, type: 'md' },
  { name: 'doc-html', page: 'doc', content: BROKEN_HTML, type: 'html' },
  { name: 'doc-ok', page: 'doc', content: '# 标题\n\nGOOD_TEXT', type: 'md' },
  { name: 'edit-md', page: 'edit', content: BROKEN_MD, type: 'md' },
  { name: 'edit-html', page: 'edit', content: BROKEN_HTML, type: 'html' },
  { name: 'edit-ok', page: 'edit', content: '<p>GOOD_TEXT</p>', type: 'html' },
];

const settle = async () => {
  for (let i = 0; i < 6; i++) {
    await new Promise(r => requestAnimationFrame(() => r(null)));
    await new Promise(r => setTimeout(r, 50));
  }
};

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
      const pre = el.querySelector('pre');
      out[c.name] = {
        text: el.textContent || '',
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
