// Page for tests/submit-once.test.mjs: the document editor (layout and edit
// page, as routed in src/router.tsx) with the server replaced. The entries of
// the "保存" menu are clicked twice, the second time while the menu fades out
// and the first save is still on its way.
import { docs, requests } from './editor-fallback-setup';
import { answers, SAVE_TIME } from './editor-save-once-server';
import DocEditor from '@/pages/document/editor';
import Edit from '@/pages/document/editor/edit';
import store from '@/store';
import { setKbId, setUser } from '@/store/slices/config';
import { theme } from '@/themes';
import { ThemeProvider } from '@ctzhian/ui';
import { createRoot } from 'react-dom/client';
import { Provider } from 'react-redux';
import { MemoryRouter, Route, Routes } from 'react-router-dom';

store.dispatch(setUser({ id: 'u1', account: 'tester' } as never));
store.dispatch(setKbId('kb1'));

const sleep = (ms: number) => new Promise(r => setTimeout(r, ms));
const until = async <T,>(what: string, find: () => T): Promise<T> => {
  for (const end = Date.now() + 10000; Date.now() < end; await sleep(20)) {
    const found = find();
    if (found) return found;
  }
  throw new Error(`waited for ${what}`);
};
const byText = (selector: string, text: string) =>
  [...document.querySelectorAll<HTMLElement>(selector)].find(
    e => e.textContent?.trim() === text,
  );
const has = (text: string) => document.body.innerText.includes(text);

/** adds a text at the end of the body */
const write = (text: string) =>
  document
    .querySelector<
      HTMLElement & {
        editor: {
          commands: { insertContentAt: (at: number, text: string) => void };
          state: { doc: { content: { size: number } } };
        };
      }
    >('.ProseMirror')!
    .editor.commands.insertContentAt(3, text);

/** clicks an entry of the "保存" menu twice, `between` in the middle */
const twice = async (entry: string, between?: () => void) => {
  byText('button', '保存')!.click();
  const item = await until(entry, () => byText('.cascader-item', entry));
  item!.click();
  await sleep(150);
  between?.();
  if (!item!.isConnected) throw new Error('the menu closed at once');
  item!.click();
};

const saves = () =>
  requests
    .filter(r => r.method === 'PUT' && r.url === '/api/v1/node/detail')
    .map(r => ({
      content: r.body?.content,
      base: r.body?.base_version,
      force: r.body?.force,
    }));

let n = 0;
/** opens a new document, runs `act`, and tells what was saved */
const open = async <T,>(act: () => Promise<T>) => {
  const id = `doc${++n}`;
  docs[id] = {
    id,
    name: id,
    content: '<p>ab</p>',
    meta: { content_type: 'html' },
  };
  const el = document.body.appendChild(document.createElement('div'));
  const root = createRoot(el);
  root.render(
    <Provider store={store}>
      <ThemeProvider theme={theme} defaultMode='light' storageManager={null}>
        <MemoryRouter initialEntries={[`/doc/editor/${id}`]}>
          <Routes>
            <Route path='/doc/editor' element={<DocEditor />}>
              <Route path=':id' element={<Edit />} />
            </Route>
          </Routes>
        </MemoryRouter>
      </ThemeProvider>
    </Provider>,
  );
  await until('the editor', () => document.querySelector('.ProseMirror'));
  await sleep(500); // the body as the editor normalised it
  requests.length = 0;
  const more = await act();
  const sent = saves();
  root.unmount();
  el.remove();
  answers.length = 0;
  // messages of this one are gone
  await until('no message', () => !has('保存成功'));
  return { contents: sent.map(s => s.content), sent, more };
};
const settled = () => sleep(SAVE_TIME * 3);

(window as unknown as { editorSaveOnce: Promise<unknown> }).editorSaveOnce =
  (async () => ({
    save: await open(async () => {
      write('1');
      await twice('保存');
      await settled();
      return { told: has('保存成功') };
    }),
    publish: await open(async () => {
      write('1');
      await twice('保存并发布');
      await settled();
      return { dialog: has('发布新版本') };
    }),
    // typed on before the second click
    typed: await open(async () => {
      write('1');
      await twice('保存', () => write('2'));
      await settled();
      return { told: has('保存成功') };
    }),
    // changed again after both were done
    later: await open(async () => {
      write('1');
      await twice('保存');
      await settled();
      write('2');
      await twice('保存');
      await settled();
    }),
    // the first one did not get through: the second one is the retry
    failed: await open(async () => {
      answers.push('unavailable');
      write('1');
      await twice('保存');
      await settled();
      return { told: has('保存成功'), unsaved: has('未保存') };
    }),
    // refused: nothing more is sent until the user overwrites, which is
    conflict: await open(async () => {
      answers.push('conflict');
      write('1');
      await twice('保存');
      await settled();
      const refused = { sent: saves().length, told: has('保存成功') };
      (await until('the conflict', () =>
        byText('button', '用我的内容覆盖'),
      ))!.click();
      await settled();
      return refused;
    }),
  }))();
