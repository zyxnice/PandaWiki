// Page for tests/version-diff.test.mjs: renders VersionDiff the way the
// history and draft pages do, one React root per case, and reports what each
// root shows and whether it was emptied by an error.
import VersionDiff from '@/components/VersionDiff';
import { createRoot } from 'react-dom/client';
import { CASES, FAIL_MARK, SEQUENCES } from './version-diff-cases';

type Result = Record<
  string,
  { text: string; error: string; html?: string; logged?: string }
>;

const app = document.body.appendChild(document.createElement('div'));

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
// what the fallback writes to the console
const logged: string[] = [];
const consoleError = console.error;
console.error = (...args: unknown[]) => {
  logged.push(args.map(a => String((a as Error)?.message || a)).join(' '));
  consoleError.apply(console, args);
};

(window as unknown as { versionDiff: Promise<Result> }).versionDiff =
  (async () => {
    const out: Result = {};
    for (const c of CASES) {
      const el = app.appendChild(document.createElement('section'));
      let error = '';
      const root = createRoot(el, {
        onUncaughtError: e => {
          error = String((e as Error)?.message || e);
        },
      });
      logged.length = 0;
      root.render(<VersionDiff {...c.props} />);
      await new Promise(r => setTimeout(r, 300));
      out[c.name] = { text: el.innerText, error, logged: logged.join('\n') };
    }
    for (const c of SEQUENCES) {
      const el = app.appendChild(document.createElement('section'));
      let error = '';
      const root = createRoot(el, {
        onUncaughtError: e => {
          error = String((e as Error)?.message || e);
        },
      });
      // one root: the second render updates the same VersionDiff
      root.render(<VersionDiff {...c.first} />);
      await new Promise(r => setTimeout(r, 300));
      root.render(<VersionDiff {...c.second} />);
      await new Promise(r => setTimeout(r, 300));
      // what the editors hold (a diff also shows removed text, as marks)
      const docs = [...el.querySelectorAll('.ProseMirror')].map(
        d =>
          (
            d as HTMLElement & { editor?: { getText(): string } }
          ).editor?.getText() ?? '',
      );
      out[c.name] = {
        text: el.innerText,
        error,
        html: el.innerHTML,
        docs: docs.join('\n'),
      };
    }
    return out;
  })();
