// Page for tests/editor-fallback.test.mjs: the document editor (layout and
// edit page, as routed in src/router.tsx) on documents it cannot open and on
// ordinary ones, with the server replaced (editor-fallback-setup.ts). Reports
// what is shown and every save request after each way a save can start:
// Ctrl+S, switching tabs, closing the page, switching documents.
import { FAIL_MARK, docs, requests } from './editor-fallback-setup';
import DocEditor, { WrapContext } from '@/pages/document/editor';
import Edit from '@/pages/document/editor/edit';
import store from '@/store';
import { setKbId, setUser } from '@/store/slices/config';
import { theme } from '@/themes';
import { getBrowserDraftBackup } from '@/utils/draftBackup';
import { ThemeProvider } from '@ctzhian/ui';
import { createRoot } from 'react-dom/client';
import { Provider } from 'react-redux';
import {
  MemoryRouter,
  Route,
  Routes,
  useNavigate,
  useOutletContext,
} from 'react-router-dom';

type Win = typeof window & { switchTo?: (id: string) => void };
const win = window as Win;

docs['broken-md'] = {
  id: 'broken-md',
  name: 'MD 文档',
  // quotes nested too deep for the Markdown reader
  content: '> '.repeat(10000) + '1\nBROKEN_MD_TEXT',
  meta: { content_type: 'md' },
};
docs['broken-html'] = {
  id: 'broken-html',
  name: 'HTML 文档',
  content: `<p>${FAIL_MARK} BROKEN_HTML_TEXT</p>`,
  meta: { content_type: 'html' },
};
docs.good = {
  id: 'good',
  name: '正常文档',
  content: '<p>GOOD_TEXT</p>',
  meta: { content_type: 'html' },
};
// opens, but displaying it for the first time fails (failingImage)
docs.view = {
  id: 'view',
  name: '显示不出来的文档',
  content: '<p>VIEW_TEXT <a href="https://a.test/">x</a></p>',
  meta: { content_type: 'html' },
};
// opened with unsaved changes of this user kept in this browser
docs.restored = {
  id: 'restored',
  name: '有暂存的文档',
  content: '<p>SERVER_TEXT</p>',
  meta: { content_type: 'html' },
};
docs.other = {
  id: 'other',
  name: '另一篇',
  content: '<p>OTHER_TEXT</p>',
  meta: { content_type: 'html' },
};

store.dispatch(setUser({ id: 'u1', account: 'tester' } as never));
store.dispatch(setKbId('kb1'));

// switches documents the way the catalog does: through the leave check
const Switcher = () => {
  const { requestLeave } = useOutletContext<WrapContext>();
  const navigate = useNavigate();
  win.switchTo = id => requestLeave(() => navigate(`/doc/editor/${id}`));
  return null;
};

const sleep = (ms: number) => new Promise(r => setTimeout(r, ms));

/** waits for something to happen, much longer than it takes even on a slow computer */
async function until(done: () => boolean) {
  const end = performance.now() + 30_000;
  while (!done() && performance.now() < end) await sleep(50);
}

const saves = () =>
  requests
    .filter(r => r.method === 'PUT' && r.url === '/api/v1/node/detail')
    .map(r => ({ id: String(r.body?.id), content: String(r.body?.content) }));

const editor = (el: Element) =>
  (
    el.querySelector('.ProseMirror') as
      | (HTMLElement & {
          editor?: { commands: { insertContent: (value: string) => boolean } };
        })
      | null
  )?.editor;

function setHidden(hidden: boolean) {
  Object.defineProperty(document, 'hidden', {
    configurable: true,
    get: () => hidden,
  });
  Object.defineProperty(document, 'visibilityState', {
    configurable: true,
    get: () => (hidden ? 'hidden' : 'visible'),
  });
  document.dispatchEvent(new Event('visibilitychange'));
}

/** every way a save starts; returns whether closing the page asked to confirm */
async function everyTrigger(el: Element, switchTo?: string) {
  const target = el.querySelector('pre') || document.body;
  for (const init of [{ ctrlKey: true }, { metaKey: true }])
    target.dispatchEvent(
      new KeyboardEvent('keydown', { key: 's', bubbles: true, ...init }),
    );
  await sleep(300);
  setHidden(true);
  await sleep(300);
  setHidden(false);
  const unload = new Event('beforeunload', { cancelable: true });
  window.dispatchEvent(unload);
  window.dispatchEvent(new Event('pagehide'));
  await sleep(300);
  if (switchTo) {
    win.switchTo!(switchTo);
    await sleep(1500);
  }
  return { confirmClose: unload.defaultPrevented };
}

/** Displaying a link (its icon) fails until the returned function is called. */
function failingImage() {
  const Image = window.Image;
  window.Image = function () {
    throw new Error('TECHNICAL_DETAIL late failure');
  } as unknown as typeof window.Image;
  return () => {
    window.Image = Image;
  };
}

const view = (el: Element) => ({
  text: (el as HTMLElement).innerText,
  source: el.querySelector('pre')?.textContent ?? null,
  editor: !!el.querySelector('.ProseMirror'),
  markdownEditor: !!el.querySelector('.ace_editor'),
  links: [...el.querySelectorAll('a')].map(a => a.getAttribute('href')),
});

async function open(id: string) {
  const el = document.body.appendChild(document.createElement('div'));
  const state = { error: '' };
  const root = createRoot(el, {
    onUncaughtError: e => {
      state.error = String((e as Error)?.message || e);
    },
  });
  root.render(
    <Provider store={store}>
      <ThemeProvider theme={theme} defaultMode='light' storageManager={null}>
        <MemoryRouter initialEntries={[`/doc/editor/${id}`]}>
          <Routes>
            <Route path='/doc/editor' element={<DocEditor />}>
              <Route
                path=':id'
                element={
                  <>
                    <Switcher />
                    <Edit />
                  </>
                }
              />
            </Route>
          </Routes>
        </MemoryRouter>
      </ThemeProvider>
    </Provider>,
  );
  // the text to compare with is taken 300 ms after the editor is there: what is
  // inserted before, not typed, would count as part of it
  await until(
    () =>
      !!state.error ||
      !!el.querySelector('.ProseMirror, pre') ||
      !!document.querySelector('[role="dialog"]'),
  );
  await sleep(1500);
  return { el, state, close: () => (root.unmount(), el.remove()) };
}

(window as unknown as { editorFallback: Promise<unknown> }).editorFallback =
  (async () => {
    const out: Record<string, unknown> = {};

    // documents the editor cannot open: their text, and nothing is saved
    for (const id of ['broken-md', 'broken-html']) {
      const before = saves().length;
      const { el, state, close } = await open(id);
      const shown = view(el);
      const { confirmClose } = await everyTrigger(el, 'other');
      out[id] = {
        shown,
        confirmClose,
        saves: saves().slice(before),
        // the other document opens after switching
        switched: view(el),
        error: state.error,
      };
      close();
    }

    // an ordinary document: each trigger saves the change made before it
    {
      const before = saves().length;
      const { el, state, close } = await open('good');
      const shown = view(el);
      const ed = editor(el)!;
      const steps: Record<string, unknown> = {};
      ed.commands.insertContent(' EDIT_KEY');
      document.body.dispatchEvent(
        new KeyboardEvent('keydown', {
          key: 's',
          ctrlKey: true,
          bubbles: true,
        }),
      );
      await until(() => saves().length > before);
      await sleep(500); // no second one
      steps.key = saves().slice(before);
      ed.commands.insertContent(' EDIT_HIDDEN');
      setHidden(true);
      await until(() => saves().length > before + 1);
      await sleep(500);
      setHidden(false);
      steps.hidden = saves().slice(before);
      ed.commands.insertContent(' EDIT_CLOSE');
      const unload = new Event('beforeunload', { cancelable: true });
      window.dispatchEvent(unload);
      steps.confirmClose = unload.defaultPrevented;
      steps.closeSaves = saves().slice(before);
      win.switchTo!('other');
      await until(() => saves().length > before + 2);
      await sleep(1500);
      steps.switched = saves().slice(before);
      out.good = { shown, steps, after: view(el), error: state.error };
      close();
    }

    // the editor fails while it is first displayed: it never opened for the
    // user, and nothing is saved
    {
      const before = saves().length;
      const restore = failingImage();
      const { el, state, close } = await open('view');
      const shown = view(el);
      restore();
      const { confirmClose } = await everyTrigger(el);
      out.view = {
        shown,
        confirmClose,
        saves: saves().slice(before),
        error: state.error,
      };
      close();
    }

    // unsaved changes kept in this browser and restored, then the editor
    // fails: while it is first displayed (leaving saves the restored text),
    // or without opening at all (nothing is saved, the backup stays)
    for (const [name, content] of [
      ['restored', '<p>BACKUP_TEXT <a href="https://a.test/">x</a></p>'],
      ['restoredBroken', `<p>${FAIL_MARK} BACKUP_TEXT</p>`],
    ]) {
      const before = saves().length;
      const backup = getBrowserDraftBackup();
      const key = { userId: 'u1', kbId: 'kb1', nodeId: 'restored' };
      await backup.write({
        ...key,
        name: '有暂存的文档',
        content,
        contentType: 'html',
        baseVersion: '',
      });
      const restore = failingImage();
      const { el, state, close } = await open('restored');
      const button = [...document.querySelectorAll('button')].find(
        b => b.textContent === '恢复',
      );
      button?.click();
      await sleep(1500);
      const shown = view(el);
      restore();
      const { confirmClose } = await everyTrigger(el);
      out[name] = {
        asked: !!button,
        shown,
        confirmClose,
        saves: saves().slice(before),
        kept: (await backup.read(key))?.content ?? null,
        error: state.error,
      };
      await backup.remove(key);
      close();
    }

    // the editor fails after it opened: the change made is saved as on
    // leaving, and the page says so
    {
      const before = saves().length;
      const { el, state, close } = await open('good');
      const ed = editor(el)!;
      await sleep(500);
      ed.commands.insertContent(' LATE_EDIT');
      const restore = failingImage();
      try {
        ed.commands.insertContent('<a href="https://a.test/">x</a>');
      } catch {
        // the failure is in the editor's own update
      }
      await sleep(1500);
      restore();
      out.late = {
        shown: view(el),
        saves: saves().slice(before),
        error: state.error,
      };
      close();
    }
    return out;
  })();
