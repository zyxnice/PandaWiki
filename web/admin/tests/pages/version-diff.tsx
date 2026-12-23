// Page for tests/version-diff.test.mjs: renders VersionDiff the way the
// history and draft pages do, one React root per case, and reports what each
// root shows and whether it was emptied by an error.
import VersionDiff from '@/components/VersionDiff';
import { createRoot } from 'react-dom/client';
import { CASES } from './version-diff-cases';

type Result = Record<string, { text: string; error: string }>;

const app = document.body.appendChild(document.createElement('div'));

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
      root.render(<VersionDiff {...c.props} />);
      await new Promise(r => setTimeout(r, 300));
      out[c.name] = { text: el.innerText, error };
    }
    return out;
  })();
