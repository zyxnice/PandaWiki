// Page for tests/editor-typing.test.mjs: the document editor (layout and edit
// page, as routed in src/router.tsx) with the server replaced
// (editor-fallback-setup.ts). Real keys are pressed (tests/chrome.mjs) while
// the preview of a long document is worked out and while saves are on their
// way.
import { docs, type Request, requests, server } from './editor-fallback-setup';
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

const win = window as unknown as typeof window & {
  toChrome: (payload: string) => void;
  fromChrome?: () => void;
  switchTo: (id: string) => void;
  goTo: (id: string) => void;
  refreshCatalog: () => Promise<unknown>;
  editorTyping: Promise<unknown>;
  cases: string;
};
const sleep = (ms: number) => new Promise(r => setTimeout(r, ms));
/** waits no longer than needed; the limit is only for what never comes */
const until = async <T,>(what: string, find: () => T): Promise<T> => {
  for (const end = Date.now() + 45000; Date.now() < end; await sleep(20)) {
    const found = find();
    if (found) return found;
  }
  throw new Error(`waited for ${what}`);
};

store.dispatch(setUser({ id: 'u1', account: 'tester' } as never));
store.dispatch(setKbId('kb1'));

// the preview of one this long takes much longer than the next key
const LONG = Array.from(
  { length: 200 },
  (_, i) =>
    `## 第 ${i} 节\n\n一段 **说明** 文字，见 [链接](/n/${i}) 和 \`代码 ${i}\`。\n\n- 第一点\n- 第二点 *强调*\n\n| 列 | 值 |\n| --- | --- |\n| ${i} | 内容 |\n`,
).join('\n');
const SUMMARY = '原来的摘要';
const add = (id: string, content: string, content_type: 'md' | 'html') => {
  docs[id] = {
    id,
    name: `name ${id}`,
    content,
    meta: { content_type, emoji: '📄', summary: SUMMARY } as never,
  };
};
add('long', LONG, 'md');
add('md', '# md\n', 'md');
add('html', '<p>rich</p>', 'html');
add('other', '# other\n', 'md');
add(
  'table',
  '<table><tbody><tr><td><p>a</p></td><td><p>b</p></td></tr></tbody></table>',
  'html',
);

// switches documents the way the catalog does: through the leave check
const Switcher = () => {
  const { requestLeave, refreshCatalog } = useOutletContext<WrapContext>();
  const navigate = useNavigate();
  win.switchTo = id => requestLeave(() => navigate(`/doc/editor/${id}`));
  // as the browser's back button does: without the leave check
  win.goTo = id => navigate(`/doc/editor/${id}`);
  win.refreshCatalog = refreshCatalog;
  return null;
};

/** opens a document, runs what is to be done with it, and closes the page */
const open = async <T,>(id: string, run: () => Promise<T>) => {
  const el = document.body.appendChild(document.createElement('div'));
  const root = createRoot(el);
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
  try {
    // or the question whether to restore what was not saved
    await until('the editor', () =>
      document.querySelector('.ProseMirror, [role=dialog]'),
    );
    await sleep(500);
    requests.length = 0;
    return await run();
  } finally {
    server.latency = () => 5;
    server.answer = () => undefined;
    root.unmount();
    el.remove();
    await sleep(100);
  }
};

type Ace = {
  getValue(): string;
  focus(): void;
  navigateFileEnd(): void;
  gotoLine(row: number, column: number): void;
  getCursorPosition(): { row: number; column: number };
};
const ace = () =>
  document.querySelector<HTMLElement & { env: { editor: Ace } }>('.ace_editor')
    ?.env.editor;
const rich = () =>
  document.querySelector<
    HTMLElement & {
      editor: {
        commands: { focus: (at: 'end' | number) => void };
        storage: { characterCount: { characters: () => number } };
      };
    }
  >('.ProseMirror')!;
const body = () => ace()?.getValue() ?? rich()?.innerText;
/** goes on at the end of the text */
const toEnd = async () => {
  ace()?.focus();
  ace()?.navigateFileEnd();
  if (!ace()) rich().editor.commands.focus('end');
  await focused();
};
/** focuses in the next frame, which may come later on a slow computer */
const focused = async () => {
  await until('the focus', () =>
    document.activeElement?.closest('.ace_editor, .ProseMirror'),
  );
  await sleep(50);
};
const title = () =>
  document.querySelector<HTMLInputElement>('.MuiTextField-root input')!;
const summary = () =>
  document.querySelector<HTMLTextAreaElement>(
    'textarea[placeholder="暂无摘要，可在此处输入摘要"]',
  )!;
const focusEnd = (field: HTMLInputElement | HTMLTextAreaElement) => {
  field.focus();
  field.setSelectionRange(field.value.length, field.value.length);
};
const byText = (selector: string, text: string) =>
  [...document.querySelectorAll<HTMLElement>(selector)].find(
    e => e.textContent?.trim() === text,
  );
const press = async (what: string, find: () => HTMLElement | undefined) => {
  (await until(what, find))!.click();
  await sleep(300);
};
/** an entry of one of the menus in the header */
const menu = async (button: '更多' | '保存', text: string) => {
  await press(button, () =>
    button === '更多'
      ? (byText('button', '导出')?.previousElementSibling as HTMLElement)
      : byText('button', button),
  );
  await press(text, () => byText('.cascader-item', text));
};
/** the names in the list beside the editor, each after its icon if it is 📄 */
const tree = () =>
  [...document.querySelectorAll('.MuiDrawer-root *')]
    .filter(e => !e.childElementCount)
    .map(e => e.textContent!)
    .filter(text => /^(name |📄)/u.test(text))
    .join(' ');
/** the server has these documents in the list */
const list = (...ids: string[]) => {
  server.answer = r =>
    r.url === '/api/v1/node/list/group/nav'
      ? {
          success: true,
          data: [
            {
              nav_id: 'n',
              list: ids.map(id => ({
                id,
                name: `name ${id}`,
                type: 2,
                emoji: '📄',
              })),
            },
          ],
        }
      : undefined;
};
const saves = () =>
  requests.filter(
    r => r.method === 'PUT' && r.url === '/api/v1/node/detail' && r.body,
  );
const contents = () => saves().flatMap(r => r.body!.content ?? []);

type Command = [method: string, params: Record<string, unknown>];
/** sends the commands however busy the page is, one every so many ms */
const chrome = (send: Command[], every = 40) =>
  new Promise<void>(done => {
    win.fromChrome = done;
    win.toChrome(JSON.stringify({ every, send }));
  });
const MOD = /Mac/.test(navigator.platform) ? 4 : 2; // command or control
const key = (key: string, modifiers = 0): Command[] => {
  const event = {
    key,
    modifiers,
    windowsVirtualKeyCode:
      key === 'Backspace' ? 8 : key.toUpperCase().charCodeAt(0),
  };
  const text = key.length === 1 && !modifiers ? key : undefined;
  return [
    ['Input.dispatchKeyEvent', { type: 'keyDown', text, ...event }],
    ['Input.dispatchKeyEvent', { type: 'keyUp', ...event }],
  ];
};
/** about 12 characters a second */
const type = (text: string) => chrome([...text].flatMap(c => key(c)));
/** as an input method does: the letters first, then the characters */
const compose = (letters: string, text: string): Command[] => [
  ...[...letters].map((_, i): Command => {
    const text = letters.slice(0, i + 1);
    return [
      'Input.imeSetComposition',
      { text, selectionStart: text.length, selectionEnd: text.length },
    ];
  }),
  ['Input.insertText', { text }],
];
const setHidden = (hidden: boolean) => {
  Object.defineProperty(document, 'hidden', {
    configurable: true,
    get: () => hidden,
  });
  document.dispatchEvent(new Event('visibilitychange'));
};

const LETTERS = 'abcdefghijklmnopqrstuvwxyz'.repeat(2);
/** more than the 50 updates in a row that React takes for an endless loop */
const MANY = 'abcdefghijklmnopqrstuvwxyz0123456789'.repeat(3);
// more in a cell: the menus of its row and column fall behind more slowly
const MANY_IN_CELL = MANY.repeat(3);
const SLOW = 700;
const slowSaves = () => (server.latency = r => (r.method === 'PUT' ? SLOW : 5));
const pickIcon = async () => {
  await press('the icon', () => byText('button', '📄'));
  const icon = await until('the icons', () =>
    document
      .querySelector('em-emoji-picker')
      ?.shadowRoot?.querySelector<HTMLElement>('.category button'),
  );
  icon!.click();
  await sleep(50);
};

/** what the fields show after more was typed while a save was running */
const typeDuring = (id: string, save: () => Promise<unknown>) =>
  open(id, async () => {
    await toEnd();
    await type('one');
    await sleep(400); // the preview
    slowSaves();
    await save();
    const running = saves().length > 0;
    await toEnd();
    await type('two');
    focusEnd(title());
    await type('T');
    await sleep(SLOW * 2 + 700);
    return {
      running,
      body: body().trim(),
      title: title().value,
      summary: summary().value,
      header: !!byText('span', title().value),
    };
  });

/** the ways a save starts */
const SAVES: Record<string, (id: string) => Promise<unknown>> = {
  icon: pickIcon,
  summary: async () => {
    focusEnd(summary());
    await type('sum');
    await until('the save', () => saves().length);
    await type('marytypedon');
  },
  title: async () => {
    focusEnd(title());
    await type('t');
    await until('the save', () => saves().length);
    await type('u');
  },
  button: () => chrome(key('s', MOD)),
  leavingTheTab: async () => {
    setHidden(true);
    setHidden(false);
  },
  publish: async id => {
    list(id);
    // typed while it is saved first: the dialog that opens then takes the keys
    let typed = () => {};
    const untilTyped = new Promise<number>(r => (typed = () => r(0)));
    server.latency = r => (r.method === 'PUT' ? untilTyped : 5);
    await menu('保存', '保存并发布');
    await type('mid');
    typed();
    slowSaves();
    await until('the list', () =>
      document.querySelector('[role=dialog] input[type=checkbox]'),
    );
    await press('确认', () => byText('[role=dialog] button', '确认'));
    await until('published', () =>
      requests.some(r => r.url.endsWith('/release')),
    );
    await until('closed', () => !document.querySelector('[role=dialog]'));
  },
};

const center = (el: Element) => {
  const { x, y, width, height } = el.getBoundingClientRect();
  return { x: x + width / 2, y: y + height / 2 };
};
const releases = () =>
  requests.filter(r => r.url === '/api/v1/knowledge_base/release').length;
const dialog = () => document.querySelector('[role=dialog]');
/** confirms the dialog of "保存并发布" */
const publish = async () => {
  await until('the list', () =>
    document.querySelector('[role=dialog] input[type=checkbox]'),
  );
  await press('确认', () => byText('[role=dialog] button', '确认'));
  await until('closed', () => !dialog());
};

/** the messages shown from now on; splice them for those since the last look */
const listen = () => {
  const messages: string[] = [];
  const watch = new MutationObserver(changes => {
    for (const { addedNodes } of changes)
      for (const node of addedNodes)
        if ((node as Element).closest?.('.MuiSnackbar-root'))
          messages.push(node.textContent!);
        else
          (node as Element)
            .querySelectorAll?.('.MuiSnackbar-root')
            .forEach(e => messages.push(e.textContent!));
  });
  watch.observe(document.body, { subtree: true, childList: true });
  return { messages, stop: () => watch.disconnect() };
};

/**
 * Everything is saved here, then somebody else writes and nothing more is
 * typed: saving and publishing have to show their text first.
 */
const theirs = (id: string) => () => {
  list(id);
  const old = docs[id].content;
  const { messages, stop } = listen();
  const told = async () => {
    await Promise.race([
      until('a message', () => messages.some(Boolean)),
      sleep(3000),
    ]);
    await sleep(200);
    return [...new Set(messages.splice(0).filter(Boolean))].join('|');
  };
  const write = (text: string) => {
    docs[id].content = id === 'md' ? text : `<p>${text}</p>`;
  };
  const loaded = async (text: string) => {
    const shown = () => body()?.trim() === text;
    await Promise.race([until(text, shown), sleep(3000)]);
    await sleep(500); // the editor has the text as it is
    return body()?.trim();
  };
  return open(id, async () => {
    const save = () => chrome(key('s', MOD));
    const sent = () => contents().length;
    try {
      await toEnd();
      await type('mine');
      await save();
      await until('the save', sent);
      const out: Record<string, unknown> = { saved: await told() };
      // nobody else wrote: said again, not written again
      await save();
      out.again = [await told(), sent()];
      // it cannot be told whether somebody did
      const answer = server.answer;
      server.answer = r =>
        r.method === 'GET' && r.params?.format === 'raw'
          ? { success: false, message: '读取失败' }
          : answer(r);
      await save();
      out.unknown = [await told(), sent()];
      server.answer = answer;
      write('theirs 1');
      await save();
      out.key = [await told(), await loaded('theirs 1'), sent()];
      write('theirs 2');
      await menu('保存', '保存');
      out.button = [await told(), await loaded('theirs 2'), sent()];
      write('theirs 3');
      await menu('保存', '保存并发布');
      out.publish = [await told(), await loaded('theirs 3'), !!dialog()];
      // seen now; written once more while the dialog is open
      await menu('保存', '保存并发布');
      await until('the dialog', dialog);
      write('theirs 4');
      await publish();
      out.confirm = [await told(), await loaded('theirs 4'), releases()];
      await menu('保存', '保存并发布');
      await publish();
      const done = /版本发布成功$/.test(await told());
      out.published = [done, releases(), body()?.trim(), sent()];
      await menu('保存', '保存并发布');
      out.nothingNew = [await told(), !!dialog()];
      write('theirs 5');
      await menu('保存', '保存并发布');
      out.publishedBefore = [
        await told(),
        await loaded('theirs 5'),
        !!dialog(),
      ];
      // typed while it looks: that is not replaced, but a conflict
      write('theirs 6');
      server.latency = r =>
        r.method === 'GET' && r.params?.format === 'raw' ? 600 : 5;
      const refuse = server.answer;
      server.answer = r =>
        r.method === 'PUT'
          ? {
              success: false,
              code: 40009,
              data: {
                current_version: 'theirs',
                editor_id: 'u2',
                editor_account: 'somebody',
                updated_at: '',
              },
            }
          : refuse(r);
      await toEnd();
      await save();
      await type('x');
      out.typedOn = [
        !!(await until('the conflict', () =>
          document.body.innerText.includes('你的修改尚未保存'),
        )),
        body()?.trim(),
      ];
      return out;
    } finally {
      stop();
      docs[id].content = old;
    }
  });
};

// for documents whose saves are refused -------------------------------------

const doc = (id: string, content = '<p>rich</p>') => {
  add(id, content, 'html');
  Object.assign(docs[id], { kb_id: 'kb1' });
};
const editor = () => rich().editor as any;
const closing = () =>
  !window.dispatchEvent(new Event('beforeunload', { cancelable: true }));
const save = () => chrome(key('s', MOD));
const answer = (text: string) =>
  press(text, () => byText('[role=dialog] button', text));
const buttons = () =>
  [...document.querySelectorAll('[role=dialog] button')]
    .filter(it => !(it as HTMLButtonElement).disabled)
    .map(it => it.textContent);
const said = () =>
  /。((?:你离开前|这里|你)的.*?。)/.exec(dialog()?.textContent ?? '')?.[1];
/** a text with a Q (or any, while it is broken) cannot be read; undoes it */
const unreadableWithQ = async (broken = () => false) => {
  let proto: any;
  await open('html', async () => {
    proto = editor();
    while (!Object.hasOwn(proto, 'getHTML'))
      proto = Object.getPrototypeOf(proto);
  });
  const { getHTML } = proto;
  proto.getHTML = function () {
    if (broken() || this.state.doc.textContent.includes('Q'))
      throw new RangeError('TECHNICAL_DETAIL');
    return getHTML.call(this);
  };
  return () => {
    proto.getHTML = getHTML;
  };
};

type Put = { name?: string; content?: string; base_version?: string };
/** a server that checks versions, as the real one; without one it writes */
const versioned = () => {
  const state: Record<string, { version: number; stored: string[] }> = {};
  const of = (id: string) => (state[id] ??= { version: 1, stored: [] });
  /** e.g. 'GET x': answered with an error; or not before it is let go */
  const failing = new Set<string>();
  const held = new Map<string, (() => void)[]>();
  const nameOf = (r: Request) => `${r.method} ${r.params?.id ?? r.body?.id}`;
  /** also somebody else who writes */
  const write = (id: string, content: string) => {
    docs[id].content = content;
    of(id).stored.push(content);
    of(id).version++;
  };
  const start = () => {
    server.latency = r => {
      const waiting = held.get(nameOf(r));
      return waiting ? new Promise(go => waiting.push(() => go(0))) : 5;
    };
    server.answer = r => {
      const id = String(r.params?.id ?? r.body?.id);
      if (r.url !== '/api/v1/node/detail' || !docs[id]) return undefined;
      if (failing.has(nameOf(r))) return { success: false, message: '出错了' };
      const now = () => `v${of(id).version}`;
      if (r.method === 'GET')
        return { success: true, data: { ...docs[id], version: now() } };
      const { name, content, base_version = now() } = r.body as Put;
      if (name === undefined && content === undefined)
        return { success: true, data: { version: now(), changed: true } };
      if (base_version !== now())
        return {
          success: false,
          code: 40009,
          data: { current_version: now(), updated_at: '' },
        };
      if (name !== undefined && name !== docs[id].name) {
        docs[id].name = name;
        of(id).version++;
      }
      if (content !== undefined) write(id, content);
      return { success: true, data: { version: now(), changed: true } };
    };
  };
  return {
    start,
    write,
    failing,
    /** what was written, each on top of the one before */
    stored: (id: string) => of(id).stored,
    hold: (name: string) => void held.set(name, []),
    waiting: (name: string) => held.get(name)?.length ?? 0,
    /** answers the first one held, or all of them and those to come */
    next: (name: string) => held.get(name)!.shift()!(),
    letGo: (name: string) => {
      held.get(name)?.forEach(go => go());
      held.delete(name);
    },
    /** titles and bodies sent: what, on which version, whether forced */
    sent: (id: string) =>
      saves()
        .map(({ body }) => body as Put & { id: string; force?: boolean })
        .filter(it => it.id === id && (it.name ?? it.content) !== undefined)
        .map(it => [it.name, it.content, it.base_version, !!it.force]),
  };
};
const kept = async (nodeId: string) =>
  (await getBrowserDraftBackup().read({ userId: 'u1', kbId: 'kb1', nodeId }))
    ?.content ?? null;
/** what is copied from now on */
const clipboard = () => {
  const copied: string[] = [];
  Object.defineProperty(navigator, 'clipboard', {
    configurable: true,
    value: { writeText: async (it: string) => void copied.push(it) },
  });
  return copied;
};
/** looks at both, copies, and overwrites: what the dialog said, and copied */
const compareAndOverwrite = async () => {
  const copied = clipboard();
  const about = said();
  await answer('查看最新内容');
  await until('the latest', () => buttons().includes('复制我的内容'));
  await answer('复制我的内容');
  await answer('用我的内容覆盖');
  await until('closed', () => !dialog());
  await sleep(500);
  return [about, copied.join()];
};

/**
 * One cell of the table in tests/editor-typing.test.mjs. The server checks
 * versions here. "mine" is typed, somebody else writes "theirs", and the save
 * is refused. Then the editor that was refused is still there (open), was
 * left (left), or was left and the document opened once more (again). Where
 * the text can be read "+" is typed after it was refused, else a Q.
 */
const conflictCell =
  (
    where: 'open' | 'left' | 'again',
    readable: boolean,
    kept: boolean,
    later = '',
  ) =>
  async () => {
    const id = `cell-${where}-${readable}-${kept}${later}`;
    doc(id);
    const backup = getBrowserDraftBackup();
    const { write } = backup;
    const { messages, stop } = listen();
    const readAgain = await unreadableWithQ();
    const srv = versioned();
    const stored = srv.stored(id);
    const shows = (text: string) =>
      until(text, () => body()?.trim() === text).then(() => sleep(500));
    const out: Record<string, unknown> = {};
    /** all three are the same text */
    const overwrite = async () => [
      ...(await compareAndOverwrite()),
      stored.at(-1),
    ];
    srv.start();
    try {
      await open(id, async () => {
        if (!kept) backup.write = async () => ({ ok: false, reason: 'quota' });
        await toEnd();
        await type('mine');
        srv.write(id, '<p>theirs</p>');
        if (where === 'open' || !readable) {
          await save();
          await until('the conflict', dialog);
          editor().commands.insertContentAt(9, readable ? '+' : 'Q');
          await sleep(300);
        }
        if (where === 'open') {
          if (!readable) {
            await answer('查看最新内容');
            await until('the latest', () =>
              dialog()!.textContent!.includes('theirs'),
            );
            out.held = [said(), buttons(), closing()];
            await answer('先留下继续编辑');
            await until('closed', () => !dialog());
            await toEnd();
            await chrome(key('Backspace'));
            await save();
            await until('the conflict', dialog);
          }
          out.overwritten = await overwrite();
        } else {
          win.goTo('other');
          await until('the other', () => body()?.startsWith('# other'));
          await sleep(500);
          if (!readable) out.told = messages.filter(it => /离开/.test(it));
          // kept, and nothing else to decide
          const ended = !readable && kept;
          if (ended) out.ended = [!dialog(), closing()];
          if (where === 'again' || ended) {
            win.goTo(id);
            if (kept) {
              await answer('恢复');
              await until('restored', () => body()?.includes('mine'));
              await sleep(500);
              out.restored = [body()?.trim(), !dialog()];
              if (!readable) {
                await toEnd();
                await chrome(key('Backspace'));
              }
              await save();
              await until('the conflict', dialog);
            } else await shows('theirs');
          }
          if (later) {
            editor().commands.insertContentAt(7, later);
            await sleep(300);
          }
          out.overwritten = await overwrite();
          if (where === 'again' && !kept) out.shown = body()?.trim();
          if (later === 'new') {
            // the editor opened again has another text, on the version it was
            // opened with
            await save();
            await until('its conflict', dialog);
            out.ofItsOwn = await overwrite();
          }
        }
        out.left = [
          stored.slice(1),
          closing(),
          !!(await backup.read({ userId: 'u1', kbId: 'kb1', nodeId: id })),
        ];
      });
      return out;
    } finally {
      stop();
      readAgain();
      backup.write = write;
    }
  };

/**
 * The document "x" is left for others that are not loaded yet. saved:
 * everything was saved before. refused: somebody else wrote, and what is typed
 * can be kept nowhere. givenUp: the same, given up in the dialog.
 */
const LEFT = {
  saved: 'md',
  'saved, rich text': 'html',
  refused: 'html',
  givenUp: 'md',
} as const;
type Left = keyof typeof LEFT;
/** what is asked for one after another before anything of it was loaded */
const WAYS = {
  two: ['y', 'z'],
  three: ['y', 'z', 'w'],
  slow: ['y'],
  fails: ['y'],
  back: ['y', 'x'],
};
type Way = keyof typeof WAYS;
const leaving = async (way: Way, left: Left) => {
  const named = (it: string) => `${way}-${left}-${it}`;
  const x = named('x');
  for (const it of ['x', 'y', 'z', 'w']) doc(named(it), `<p>text of ${it}</p>`);
  const [mine, theirs] =
    LEFT[left] === 'md'
      ? ['# x\nmine', '# theirs']
      : ['<p>text of xmine</p>', '<p>theirs</p>'];
  if (LEFT[left] === 'md') {
    add(x, '# x\n', 'md');
    Object.assign(docs[x], { kb_id: 'kb1' });
  }
  const backup = getBrowserDraftBackup();
  const { write } = backup;
  const srv = versioned();
  srv.start();
  try {
    return await open(x, async () => {
      await toEnd();
      await type('mine');
      if (left.startsWith('saved')) {
        focusEnd(title());
        await type('T');
        await save();
        await until('saved', () => docs[x].name.endsWith('T'));
        await sleep(700); // nothing else is on its way
      } else {
        backup.write = async () => ({ ok: false, reason: 'quota' });
        srv.write(x, theirs);
      }
      const before = srv.sent(x).length;
      const targets = WAYS[way].map(named);
      const out: Record<string, unknown> = {};
      // no editor is there before the last one is loaded. With one there it
      // is typed in, as a user would
      const seen: unknown[] = [];
      const look = async () => {
        await sleep(400);
        seen.push(body()?.trim() ?? null);
        if (body() === undefined || dialog()) return;
        await toEnd();
        await type('k');
      };
      const asked = (id: string) =>
        until(`the request of ${id}`, () => srv.waiting(`GET ${id}`));

      for (const [i, id] of targets.entries()) {
        if (way === 'fails') srv.failing.add(`GET ${id}`);
        else srv.hold(`GET ${id}`);
        if (left === 'refused') win.goTo(id);
        else win.switchTo(id);
        if (left === 'givenUp' && !i) {
          await answer('查看最新内容');
          await answer('放弃我的修改并离开');
          await answer('确认放弃（你的修改将丢失）');
        }
        if (way !== 'fails') await asked(id);
      }
      const last = targets.at(-1)!;
      if (way === 'fails') {
        const retry = () => byText('button', '重试');
        await until('the failure', retry);
        out.told = document.body.innerText.includes('文档加载失败');
        await look();
        // again in vain, then not
        const loads = () => requests.filter(r => r.params?.id === last).length;
        retry()!.click();
        await until('the next one', () => loads() === 2);
        await sleep(200);
        srv.failing.clear();
        retry()!.click();
      } else {
        // the answers come in another order: the last but one first
        for (const it of targets.slice(0, -1).reverse()) {
          srv.letGo(`GET ${it}`);
          await look();
        }
        if (targets.length === 1) await look();
        srv.letGo(`GET ${last}`);
      }
      out.seen = seen;
      const shown = {
        saved: '# x\nmine',
        'saved, rich text': 'text of xmine',
        refused: 'theirs',
        givenUp: '# theirs',
      }[left];
      await until('the last one', () =>
        body()?.includes(last === x ? shown : `text of ${last.at(-1)}`),
      );
      await sleep(700);
      out.title = title().value;
      if (left === 'refused') {
        out.asks = closing();
        out.overwritten = await compareAndOverwrite();
      }
      out.shown = body()?.trim();
      out.sent = srv.sent(x).slice(before);
      out.stored = [docs[x].name, docs[x].content.trim()];
      out.after = [!!dialog(), closing()];
      return out;
    });
  } finally {
    backup.write = write;
  }
};

const cases: Record<string, () => Promise<unknown>> = {
  typing: () =>
    open('long', async () => {
      await toEnd();
      const before = rich().innerText;
      let previewed = 0;
      const watch = new MutationObserver(() => {
        if (rich().innerText !== before) previewed++;
      });
      watch.observe(rich(), {
        subtree: true,
        childList: true,
        characterData: true,
      });
      await type(LETTERS);
      const whileTyping = previewed;
      await chrome(key('s', MOD));
      await until('the save', () => contents().length);
      await until('the preview', () =>
        rich().innerText.trim().endsWith(body().slice(-9)),
      );
      watch.disconnect();
      // shown by the page after the preview has changed
      const counted = () => /(\d+) 字/.exec(document.body.innerText)?.[1];
      const { characterCount } = rich().editor.storage;
      await until(
        'the count',
        () => counted() === `${characterCount.characters()}`,
      );
      return {
        added: body().slice(LONG.length),
        saved: contents().map(c => String(c).slice(LONG.length)),
        whileTyping,
        counted: counted(),
      };
    }),
  // the keys come faster than the page takes them, as on a slow computer;
  // each one may take longer than a second there: another updated_at
  behind: () => {
    list('md');
    return open('md', async () => {
      const RealDate = Date;
      let seconds = 0;
      const tick = () => void seconds++;
      window.Date = class extends RealDate {
        constructor(...args: []) {
          super(...args);
          if (!args.length) this.setTime(super.getTime() + seconds * 1000);
        }
      } as DateConstructor;
      window.addEventListener('keydown', tick, true);
      const typeAtOnce = () =>
        chrome(
          [...MANY].flatMap(c => key(c)),
          0,
        );
      try {
        await toEnd();
        await typeAtOnce();
        await chrome(key('s', MOD));
        await until('the save', () => contents().length);
        const saved = contents().at(-1);
        focusEnd(title());
        await typeAtOnce();
        await chrome(key('s', MOD));
        const named = () => saves().at(-1)?.body!.name;
        await until('the title', () => named() === title().value);
        return { body: body(), saved, title: title().value, tree: tree() };
      } finally {
        window.removeEventListener('keydown', tick, true);
        window.Date = RealDate;
      }
    });
  },
  // the same in a table: the cell grows with every key, and what lies over it
  table: () =>
    open('table', async () => {
      const cell = () => rich().querySelector('td')!;
      // the mouse stays over the cell: the handles of its row and column show
      const mouse = { ...center(cell()), button: 'left', clickCount: 1 };
      await chrome([
        ['Input.dispatchMouseEvent', { ...mouse, type: 'mouseMoved' }],
        ['Input.dispatchMouseEvent', { ...mouse, type: 'mousePressed' }],
        ['Input.dispatchMouseEvent', { ...mouse, type: 'mouseReleased' }],
      ]);
      await focused();
      rich().editor.commands.focus(5);
      const frame = () =>
        document.querySelector('.tiptap-table-selection-overlay > div');
      await until('the frame', frame);
      const width = cell().offsetWidth;
      await chrome(
        [...MANY_IN_CELL].flatMap(c => key(c)),
        0,
      );
      await sleep(500);
      const at = cell().getBoundingClientRect();
      const over = frame()!.getBoundingClientRect();
      return {
        text: cell().innerText.trim(),
        grown: cell().offsetWidth > width || cell().offsetHeight > 60,
        handles: !!document.querySelector('[style*="--table-handle-ref"]'),
        // the frame is where the cell is now
        off: (['left', 'top', 'width', 'height'] as const).filter(
          side => Math.abs(at[side] - over[side]) > 1,
        ),
      };
    }),
  // the list beside the editor shows the title and icon as they are now
  catalog: () => {
    list('md', 'other');
    return open('md', async () => {
      const shown = [await until('the list', tree)];
      focusEnd(title());
      await type('new');
      shown.push(tree());
      // loaded again with the title of before: not the one in the editor
      await win.refreshCatalog();
      shown.push(await until('the list', tree));
      await pickIcon();
      await until('the icon', () => !tree().startsWith('📄'));
      win.switchTo('other');
      await until('the other one', () => body()?.startsWith('# other'));
      focusEnd(title());
      await type('s');
      shown.push(tree());
      return shown;
    });
  },
  // words written with an input method in the middle of a long document
  composing: () =>
    open('long', async () => {
      ace()!.focus();
      ace()!.gotoLine(1, 3);
      const words: [string, string][] = [
        ['nihao', '你好'],
        ['shijie', '世界'],
        ['yigezi', '一个字'],
        ['dou', '都'],
        ['buneng', '不能'],
        ['diu', '丢'],
      ];
      // without a break, and with one after which the preview is worked out
      // while the next word is composed
      for (const pause of [0, 6])
        await chrome(
          words.flatMap(([letters, text], i) => [
            ...compose(letters, text),
            ...(i % 2 ? key('x') : []),
            ...Array<Command>(pause).fill([
              'Runtime.evaluate',
              { expression: '0' },
            ]),
          ]),
          60,
        );
      const typed = body().split('\n')[0];
      // given up: the letters are not kept
      await chrome([
        ...compose('zi', '').slice(0, 2),
        [
          'Input.imeSetComposition',
          { text: '', selectionStart: 0, selectionEnd: 0 },
        ],
        ...key('y'),
      ]);
      await sleep(3000);
      return {
        typed,
        line: body().split('\n')[0],
        rest:
          body().split('\n').slice(1).join('\n') ===
          LONG.split('\n').slice(1).join('\n'),
        cursor: ace()!.getCursorPosition(),
      };
    }),
  undo: () =>
    open('long', async () => {
      const row = 100;
      ace()!.focus();
      ace()!.gotoLine(row + 1, 0);
      const column = ace()!.getCursorPosition().column;
      await type('one two three');
      const typed = body();
      const cursor = ace()!.getCursorPosition();
      const again = async (letter: string, modifiers: number, to: string) => {
        for (let i = 0; i < 20 && body() !== to; i++)
          await chrome(key(letter, modifiers));
        return body() === to;
      };
      const undone = await again('z', MOD, LONG);
      const redone = await again('z', MOD | 8, typed);
      const back = ace()!.getCursorPosition();
      await sleep(3000);
      const kept = body() === typed;
      // everything replaced: nothing of the old text comes back
      await chrome([...key('a', MOD), ...key('Backspace')]);
      const empty = body();
      await type('new');
      await sleep(1500);
      return {
        moved: cursor.column - column,
        stays: [cursor.row === row, back.column === cursor.column],
        undone,
        redone,
        kept,
        empty,
        replaced: body(),
      };
    }),
  ...Object.fromEntries(
    ['md', 'html'].flatMap(id =>
      Object.entries(SAVES).map(([how, save]) => [
        `${how} ${id}`,
        () => typeDuring(id, () => save(id)),
      ]),
    ),
  ),
  // a save comes back while a dialog is filled in
  dialogs: () =>
    open('md', async () => {
      const start = async () => {
        await toEnd();
        await type('x');
        slowSaves();
        await chrome(key('s', MOD));
      };
      const field = () =>
        document.querySelector<HTMLInputElement>(
          '[role=dialog] input[name=name], [role=dialog] textarea:not([readonly])',
        )!;
      await start();
      await menu('更多', '重命名');
      focusEnd(await until('the name', field));
      await type('new');
      await sleep(SLOW);
      const name = field().value;
      await press('取消', () => byText('[role=dialog] button', '取消'));
      await start();
      await press('文档摘要', () => byText('.MuiStack-root', '文档摘要'));
      focusEnd(await until('the summary', field));
      await type('new');
      await sleep(SLOW);
      return { name, summary: field().value };
    }),
  // another document is opened while the icon is being saved
  switching: () =>
    open('md', async () => {
      slowSaves();
      await pickIcon();
      win.switchTo('other');
      await until('the other one', () => body()?.startsWith('# other'));
      await toEnd();
      await type('mine');
      await sleep(SLOW * 2);
      await chrome(key('s', MOD));
      return {
        body: body(),
        title: title().value,
        saved: saves().map(r => [r.body!.id, r.body!.name, r.body!.content]),
      };
    }),
  // written by somebody else meanwhile
  elsewhere: () =>
    open('md', async () => {
      const old = docs.md.content;
      await toEnd();
      await type('mine');
      docs.md.content = '# theirs\n';
      const told = () =>
        document.body.innerText.includes('这篇文档已在其他地方更新');
      server.latency = r => (r.method === 'PUT' ? 5 : 100);
      // not saved yet: their text does not replace it
      server.answer = r =>
        r.method === 'PUT'
          ? {
              success: false,
              code: 40009,
              data: {
                current_version: 'theirs',
                editor_id: 'u2',
                editor_account: 'somebody',
                updated_at: '',
              },
            }
          : undefined;
      setHidden(true);
      await sleep(200);
      setHidden(false);
      await sleep(500);
      const refused = {
        body: body(),
        told: told(),
        asked: document.body.innerText.includes('你的修改尚未保存'),
      };
      server.answer = () => undefined;
      await press('用我的内容覆盖', () =>
        byText('[role=dialog] button', '用我的内容覆盖'),
      );
      await sleep(300);
      const saved = contents().at(-1);
      // nothing unsaved: their text is shown, and said so
      setHidden(true);
      setHidden(false);
      await until('the latest', () => body()?.startsWith('# theirs'));
      const latest = { body: body(), told: told() };
      await toEnd();
      await type('more');
      await sleep(500);
      docs.md.content = old;
      return { refused, saved, latest, goesOn: body() };
    }),
  // saved, then the summary is changed and the document published
  summaryLater: () => {
    list('md');
    return open('md', async () => {
      await toEnd();
      await type('new');
      await chrome(key('s', MOD));
      await until('the save', () => contents().length);
      await sleep(500);
      focusEnd(summary());
      await type('more');
      await sleep(2000);
      const kept = body();
      await menu('保存', '保存并发布');
      await publish();
      return {
        kept,
        body: body(),
        // nothing but the text and the summary, once each
        saved: saves().map(r => r.body!.content ?? r.body!.summary),
        published: releases(),
      };
    });
  },
  // an Excalidraw drawing is an empty box until it is drawn, then a picture
  drawing: async () => {
    list('html');
    const listed = server.answer;
    const old = docs.html.content;
    const saved = () => contents().at(-1) as string;
    const box = () =>
      document.querySelector<HTMLElement>('.excalidraw-wrapper > *');
    const asksBeforeClosing = () =>
      !window.dispatchEvent(new Event('beforeunload', { cancelable: true }));
    // the styles are not in the bundle: these give the canvas its size, and
    // put it above the buttons, which are not in their places either
    const style = document.head.appendChild(document.createElement('style'));
    style.textContent =
      '.excalidraw { position: relative; height: 100%; overflow: hidden } .excalidraw canvas { position: absolute; top: 0; left: 0; z-index: 9 }';
    try {
      const empty = await open('html', async () => {
        await toEnd();
        await type('one');
        await press('插入', () => byText('button', '插入'));
        await press('绘图', () => byText(':not(:has(*))', 'Excalidraw 绘图'));
        await until('the box', box);
        rich().editor.commands.focus(1);
        await type('two');
        const asks = asksBeforeClosing();
        await chrome(key('s', MOD));
        await until('the save', saved);
        await sleep(300);
        await menu('保存', '保存并发布');
        await publish();
        return { asks, saved: saved(), published: releases() };
      });
      docs.html.content = empty.saved;
      const drawn = await open('html', async () => {
        server.answer = r =>
          r.url === '/api/v1/file/upload'
            ? { success: true, data: { key: 'kb1/drawing.svg' } }
            : listed(r);
        (await until('the box', box))!.click();
        await press(
          'the tool',
          () =>
            document.querySelector<HTMLElement>(
              '[data-testid="toolbar-rectangle"]',
            )!,
        );
        const { x, y } = center(
          document.querySelector('.excalidraw canvas.interactive')!,
        );
        const mouse = (type: string, by: number): Command => [
          'Input.dispatchMouseEvent',
          { type, x: x + by, y: y + by, button: 'left', clickCount: 1 },
        ];
        await chrome([
          mouse('mousePressed', 0),
          mouse('mouseMoved', 30),
          mouse('mouseMoved', 60),
          mouse('mouseReleased', 60),
        ]);
        await press('保存为图片导入', () =>
          byText('[role=dialog] button', '保存为图片导入'),
        );
        await until('the picture', () => rich().querySelector('img'));
        await chrome(key('s', MOD));
        await until('the save', saved);
        await sleep(300);
        return saved();
      });
      docs.html.content = drawn;
      const reopened = await open('html', async () => ({
        text: body().trim(),
        picture: rich().querySelector('img')?.getAttribute('src'),
        box: !!box(),
      }));
      return { empty, drawn: drawn.replace(/ width="\d+"/, ''), reopened };
    } finally {
      docs.html.content = old;
      style.remove();
    }
  },
  // the editor cannot turn its body into text any more, as when a node of an
  // extension fails to render: every way to save, keep or leave it
  unreadable: async () => {
    const { messages, stop } = listen();
    const out: Record<string, unknown> = {};
    /** what the user is told by it, and what is sent */
    const said = async (name: string, run: () => unknown) => {
      messages.length = 0;
      requests.length = 0;
      await run();
      await sleep(1500);
      out[name] = [messages.filter(Boolean), contents(), releases()];
    };
    const editor = () => rich().editor as unknown as Record<string, unknown>;
    const fail = () => {
      throw new RangeError('TECHNICAL_DETAIL');
    };
    const breakIt = () => (editor().getHTML = fail);
    const status = () => /未保存：.*/.exec(document.body.innerText)?.[0];
    const closing = () =>
      !window.dispatchEvent(new Event('beforeunload', { cancelable: true }));
    const save = () => chrome(key('s', MOD));
    const hide = () => (setHidden(true), setHidden(false));
    const answer = (text: string) =>
      press(text, () => byText('[role=dialog] button', text));
    const restore = async (text: string) => {
      await answer('恢复');
      await until(text, () => body()?.includes(text));
      await sleep(500);
    };
    const downloads: string[] = [];
    const click = HTMLAnchorElement.prototype.click;
    HTMLAnchorElement.prototype.click = function () {
      downloads.push(this.download);
    };
    // the backup is found again by the knowledge base as well
    add('broken', '<p>rich</p>', 'html');
    Object.assign(docs.broken, { kb_id: 'kb1' });
    try {
      // nothing was edited: nothing to ask about, but not "saved" either
      await open('broken', async () => {
        breakIt();
        await said('untouched', save);
        out.untouchedAsks = closing();
      });
      await open('broken', async () => {
        list('broken', 'other');
        breakIt();
        await toEnd();
        await said('typed', () => type('lost'));
        await said('typedOn', () => type('more'));
        out.status = status();
        await said('hidden', hide);
        await said('key', save);
        await said('button', () => menu('保存', '保存'));
        await said('publish', () => menu('保存', '保存并发布'));
        out.publishing = !!dialog();
        await said('export', async () => {
          await press('导出', () => byText('button', '导出'));
          await press('导出 HTML', () =>
            byText('.MuiStack-root, .cascader-item, li, div', '导出 HTML'),
          );
        });
        out.downloads = downloads.length;
        out.asks = closing();
        await said('switch', () => win.switchTo('other'));
        out.blocked = dialog()?.textContent;
        await answer('留下');
        out.stayed = body()?.trim();
        // the browser's back button: the page goes without a question
        messages.length = 0;
        requests.length = 0;
      });
      await sleep(500);
      out.left = [messages.filter(Boolean), contents()];
      await open('broken', async () => {
        out.found = dialog()?.textContent?.includes('不能在这里对比');
        await restore('lostmore');
        // it still cannot be read, and not even be kept
        breakIt();
        editor().getJSON = fail;
        await toEnd();
        await said('notKept', () => type('x'));
        out.notKeptStatus = status();
        win.switchTo('other');
        await until('the dialog', dialog);
        out.notKeptBlocked =
          dialog()?.textContent?.includes('离开后修改将无法找回');
        await answer('留下');
      });
      // the last backup is still there
      await open('broken', async () => {
        await restore('lostmore');
        await said('repaired', save);
        out.repairedStatus = status() ?? '';
        // broken and undone at once: nothing is unsaved
        breakIt();
        await toEnd();
        await type('y');
        await sleep(1500);
        const broken = !!status();
        delete editor().getHTML;
        await chrome(key('Backspace'));
        await sleep(1500);
        out.undone = [broken, status() ?? '', closing()];
        // given up: it leaves
        breakIt();
        await type('z');
        win.switchTo('other');
        await answer('放弃修改并离开');
        await answer('确认放弃（修改将丢失）');
        out.gaveUp = await until('the other', () =>
          body()?.startsWith('# other'),
        );
      });
      await open('broken', async () => {
        out.nothingKept = !dialog();
        // refused, then it cannot be read: the older text is not sent instead
        server.answer = r =>
          r.method === 'PUT'
            ? {
                success: false,
                code: 40009,
                data: { current_version: 'theirs', updated_at: '' },
              }
            : undefined;
        await toEnd();
        await type('one');
        await save();
        await until('the conflict', dialog);
        breakIt();
        await said('overwrite', () => answer('用我的内容覆盖'));
      });
      // kept by an editor that knew more nodes: not opened as an empty text
      docs.gone = { ...docs.broken, id: 'gone' };
      const where = { userId: 'u1', kbId: 'kb1', nodeId: 'gone' };
      const doc = '{"type":"doc","content":[{"type":"gone"}]}';
      const backup = getBrowserDraftBackup();
      await backup.write({
        ...where,
        name: 'name',
        content: '',
        doc,
        contentType: 'html',
        baseVersion: '',
      });
      out.unknown = await open('gone', async () => {
        await answer('恢复');
        await until('the text', () => document.body.innerText.includes(doc));
        return [!!rich(), contents()];
      });
      out.unknownKept = (await backup.read(where))?.doc === doc;
      return out;
    } finally {
      HTMLAnchorElement.prototype.click = click;
      stop();
    }
  },
  // the same, for a save that is refused or comes back meanwhile. As in a
  // review: a text with a Q cannot be read, without it it can be again
  unreadableRefused: async () => {
    const out: Record<string, unknown> = {};
    const backup = getBrowserDraftBackup();
    const { write } = backup;
    const keptOf = async (id: string) =>
      (await backup.read({ userId: 'u1', kbId: 'kb1', nodeId: id }))?.doc;
    const status = () => /未保存：.*/.exec(document.body.innerText)?.[0] ?? '';
    const refuse = (which: (body: Record<string, unknown>) => unknown) => {
      server.answer = r =>
        r.method === 'PUT' && r.body && which(r.body)
          ? {
              success: false,
              code: 40009,
              data: { current_version: 'theirs', updated_at: '' },
            }
          : undefined;
    };
    /** a save on its way that is answered by the function returned */
    const hold = async () => {
      let answered = () => {};
      const wait = new Promise<number>(done => (answered = () => done(0)));
      server.latency = r => (r.method === 'PUT' ? wait : 5);
      const before = saves().length;
      await save();
      await until('the save', () => saves().length > before);
      return () => answered();
    };
    let broken = false;
    const readAgain = await unreadableWithQ(() => broken);
    /** the title is refused while the text cannot be read */
    const titleRefused = async () => {
      refuse(body => body.name !== undefined && body.content === undefined);
      await toEnd();
      await type('mineQ');
      focusEnd(title());
      await type('T');
      await until('the conflict', dialog);
    };
    try {
      // A: staying to repair the text, then deciding
      doc('q1');
      await open('q1', async () => {
        await titleRefused();
        out.asked = [
          buttons(),
          dialog()!.textContent!.includes('你的这份内容暂时取不出来'),
        ];
        await answer('先留下继续编辑');
        await until('closed', () => !dialog());
        out.stayed = [body()?.trim(), closing()];
        await toEnd();
        await chrome(key('Backspace'));
        await save();
        await until('the conflict', dialog);
        out.askedAgain = buttons();
        refuse(() => false);
        await answer('用我的内容覆盖');
        await until('closed', () => !dialog());
        const { name, content } = saves().at(-1)!.body!;
        out.overwritten = [name, content];
      });
      // giving up what cannot be shown: the backup stays until it is seen
      doc('q2');
      await open('q2', async () => {
        await titleRefused();
        await answer('查看最新内容');
        await until('the latest', () =>
          dialog()!.textContent!.includes('rich'),
        );
        out.compared = buttons();
        await answer('放弃我的修改，使用最新内容');
        out.givingUp = [
          /放弃的是.*?。.*?。/.exec(dialog()!.textContent!)?.[0],
          buttons(),
        ];
        await answer('确认放弃（本机暂存保留）');
        await answer('恢复');
        await until('the text', () => body()?.trim() === 'richmineQ');
        await sleep(500);
        out.restored = [title().value, status()];
        // saved over theirs: not "restored, unsaved" any more
        await toEnd();
        await chrome(key('Backspace'));
        refuse(it => !it.force);
        await save();
        await answer('用我的内容覆盖');
        await until('closed', () => !dialog());
        out.restoredSaved = [contents().at(-1), status()];
      });
      // B: typed on while the save is refused
      doc('q3');
      await open('q3', async () => {
        list('q3', 'other');
        const listed = server.answer;
        refuse(() => true);
        const refused = server.answer;
        server.answer = it => refused(it) ?? listed(it);
        await toEnd();
        await type('a');
        const answered = await hold();
        await type('morelostQ');
        answered();
        await answer('查看最新内容');
        await sleep(500);
        out.typedOn = [buttons(), dialog()!.textContent!.includes('richa')];
        await answer('先留下继续编辑');
        win.switchTo('other');
        await answer('查看最新内容');
        await answer('放弃我的修改并离开');
        await answer('确认放弃（本机暂存保留）');
        await until('the other', () => body()?.startsWith('# other'));
        out.leftKept = (await keptOf('q3'))?.includes('richamorelostQ');
      });
      // left while the save is on its way: overwriting with what was sent
      // does not drop the newer text
      doc('q4');
      await open('q4', async () => {
        refuse(it => !it.force);
        await toEnd();
        await type('a');
        const answered = await hold();
        await type('moreQ');
        win.goTo('other');
        await until('the other', () => body()?.startsWith('# other'));
        answered();
        await answer('用我的内容覆盖');
        await until('closed', () => !dialog());
        await sleep(300);
        out.leftOverwritten = [
          contents().at(-1),
          (await keptOf('q4'))?.includes('richamoreQ'),
        ];
      });
      // typed on while it is saved, and only then it cannot be read
      doc('q5');
      await open('q5', async () => {
        await toEnd();
        await type('a');
        const answered = await hold();
        await type('b');
        answered();
        await sleep(300);
        broken = true;
        out.savedThenBroken = closing();
        broken = false;
      });
      doc('q6');
      await open('q6', async () => {
        refuse(it => !it.force);
        await toEnd();
        await type('a');
        await save();
        await until('the conflict', dialog);
        server.latency = r => (r.method === 'PUT' ? 500 : 5);
        byText('[role=dialog] button', '用我的内容覆盖')!.click();
        await sleep(100);
        editor().commands.insertContentAt(1, 'b');
        await until('closed', () => !dialog());
        broken = true;
        out.overwrittenThenBroken = closing();
        broken = false;
      });
      // it cannot be read from the start: what is changed then, also without
      // a key, is an edit
      doc('q7', '<p>richQ</p>');
      await open('q7', async () => {
        const before = closing();
        editor().commands.insertContentAt(1, 'x');
        out.openedBroken = [before, closing()];
      });
      // the browser's back button, after staying or with the question still
      // open: it is not asked about any more, and nothing of it comes back
      out.wentBack = {};
      for (const [id, stay] of [
        ['q8', true],
        ['q9', false],
      ] as const) {
        doc(id);
        await open(id, async () => {
          await titleRefused();
          if (stay) {
            await answer('先留下继续编辑');
            await until('closed', () => !dialog());
          }
          win.goTo('other');
          await until('the other', () => body()?.startsWith('# other'));
          await until('closed', () => !dialog());
          await until('nothing waits', () => !closing());
          const kept = (await keptOf(id))?.includes('richmineQ');
          refuse(() => false);
          win.goTo(id);
          await answer('丢弃');
          await answer('确认丢弃（无法找回）');
          await until('the text', () => body()?.trim() === 'rich');
          await sleep(500);
          const before = saves().length;
          await toEnd();
          await type('new');
          await save();
          await until('the save', () => saves().length > before);
          await sleep(300);
          (out.wentBack as Record<string, unknown>)[id] = [
            kept,
            contents().at(-1),
            !!dialog(),
            closing(),
          ];
        });
      }
      // The only copy of "mine" is in the question: it stays while the
      // document is opened again and left, whatever is done there
      const says = () =>
        /。((?:你离开前|这里)的.*?。)/.exec(dialog()?.textContent ?? '')?.[1];
      const other = () =>
        until('the other', () => body()?.startsWith('# other'));
      const goBack = async () => {
        win.goTo('other');
        await other();
        await sleep(500);
      };
      doc('q10');
      await open('q10', async () => {
        backup.write = async () => ({ ok: false, reason: 'quota' });
        refuse(it => !it.force);
        await toEnd();
        await type('mine');
        await goBack();
        const only = [[says(), closing()]];
        win.goTo('q10');
        await until('the text', () => body()?.trim() === 'rich');
        await sleep(500);
        await goBack();
        only.push([says(), closing()]);
        backup.write = write;
        win.goTo('q10');
        await until('the text', () => body()?.trim() === 'rich');
        await sleep(500);
        editor().commands.insertContentAt(1, 'Q');
        await goBack();
        only.push([says(), closing()]);
        await answer('用我的内容覆盖');
        await until('closed', () => !dialog());
        out.onlyCopy = [only, contents().at(-1), closing()];
      });
      // left with a refused save: its own backup goes with the decision, the
      // one of another tab does not
      out.backups = {};
      for (const [id, theirs] of [
        ['q11', false],
        ['q12', true],
      ] as const) {
        doc(id);
        await open(id, async () => {
          const where = { userId: 'u1', kbId: 'kb1', nodeId: id };
          if (theirs)
            await backup.write({
              ...where,
              name: 'name',
              content: 'of another tab',
              contentType: 'html',
              baseVersion: '',
              writer: 'another tab',
            });
          refuse(it => !it.force);
          await toEnd();
          await type('mine');
          await goBack();
          const said = says();
          await answer('用我的内容覆盖');
          await until('closed', () => !dialog());
          await sleep(300);
          (out.backups as Record<string, unknown>)[id] = [
            said,
            (await backup.read(where))?.content ?? null,
          ];
        });
      }
      // its backup is given up on opening it again, the question stays
      doc('q15');
      await open('q15', async () => {
        refuse(it => !it.force);
        await toEnd();
        await type('mine');
        await goBack();
        const kept = says();
        win.goTo('q15');
        await answer('丢弃');
        await answer('确认丢弃（无法找回）');
        await until('the text', () => body()?.trim() === 'rich');
        await goBack();
        out.backupGivenUp = [kept, says()];
      });
      // a conflict that ends late does not touch the question about leaving
      // the next document
      doc('q13');
      doc('q14');
      await open('q13', async () => {
        await titleRefused();
        await answer('先留下继续编辑');
        await until('closed', () => !dialog());
        let written = () => {};
        const slow = new Promise<void>(done => (written = done));
        backup.write = async (input, writers) => {
          if (input.nodeId === 'q13') await slow;
          return write(input, writers);
        };
        win.goTo('q14');
        await until('the next one', () => body()?.trim() === 'rich');
        await sleep(500);
        refuse(() => true);
        await toEnd();
        await type('b');
        win.switchTo('other');
        await until('the question', () => buttons().includes('留下'));
        const before = buttons();
        written();
        await until('it is kept', () => keptOf('q13'));
        await sleep(500);
        out.nextLeave = [before, buttons()];
      });
      return out;
    } finally {
      readAgain();
      backup.write = write;
    }
  },
  ...Object.fromEntries(['md', 'html'].map(id => [`theirs-${id}`, theirs(id)])),
  ...Object.fromEntries(
    (['open', 'left', 'again'] as const).flatMap(where =>
      [true, false].flatMap(readable =>
        [true, false].map(kept => [
          `cell ${where} ${readable} ${kept}`,
          conflictCell(where, readable, kept),
        ]),
      ),
    ),
  ),
  // what the editor opened again has meanwhile
  ...Object.fromEntries(
    (Object.keys(WAYS) as Way[]).flatMap(way =>
      (Object.keys(LEFT) as Left[]).map(left => [
        `leaving ${way}: ${left}`,
        () => leaving(way, left),
      ]),
    ),
  ),
  // Refused, typed on, and left while a summary is still being saved: the last
  // text is behind that in the queue when "用我的内容覆盖" is clicked.
  overwriteAtOnce: async () => {
    doc('at-once');
    const srv = versioned();
    srv.start();
    return open('at-once', async () => {
      await toEnd();
      await type('mine');
      srv.write('at-once', '<p>theirs</p>');
      srv.hold('PUT at-once');
      await save();
      await until('the save', () => srv.waiting('PUT at-once'));
      await type('more');
      focusEnd(summary());
      await type('s');
      await sleep(700); // it is saved a moment after the last key
      srv.next('PUT at-once');
      await until('the conflict', dialog);
      await until('the summary', () => srv.waiting('PUT at-once'));
      win.goTo('other');
      await until('left', () => said()?.startsWith('你离开前'));
      await answer('用我的内容覆盖');
      const before = srv.sent('at-once').length;
      srv.letGo('PUT at-once');
      await until('closed', () => !dialog());
      await sleep(700);
      return {
        sent: srv.sent('at-once').slice(before),
        stored: docs['at-once'].content,
        kept: await kept('at-once'),
        asks: closing(),
      };
    });
  },
  // The text could not be read when the latest one was shown. Once the editor
  // is gone the one that was refused is what there is.
  unreadableThenLeft: async () => {
    doc('read-later');
    const srv = versioned();
    const backup = getBrowserDraftBackup();
    const { write } = backup;
    const readAgain = await unreadableWithQ();
    srv.start();
    try {
      return await open('read-later', async () => {
        backup.write = async () => ({ ok: false, reason: 'quota' });
        await toEnd();
        await type('mine');
        srv.write('read-later', '<p>theirs</p>');
        await save();
        await until('the conflict', dialog);
        editor().commands.insertContentAt(9, 'Q');
        await sleep(300);
        await answer('查看最新内容');
        await until('the latest', () =>
          dialog()!.textContent!.includes('theirs'),
        );
        const before = buttons();
        win.goTo('other');
        await until('left', () => said()?.startsWith('这里'));
        const out = {
          before,
          after: buttons(),
          stay: dialog()!.textContent!.includes('先留下'),
        };
        const copied = clipboard();
        await answer('复制我的内容');
        await answer('用我的内容覆盖');
        await until('closed', () => !dialog());
        return { ...out, copied, stored: docs['read-later'].content };
      });
    } finally {
      readAgain();
      backup.write = write;
    }
  },
  // Restored from the backup of an edit before, typed on, and refused when it
  // was left, with no room for a backup of its own.
  restoredThenSettled: async () => {
    const out: Record<string, unknown> = {};
    const backup = getBrowserDraftBackup();
    const { write } = backup;
    for (const [way, settle] of [
      ['overwritten', ['用我的内容覆盖']],
      [
        'givenUp',
        [
          '查看最新内容',
          '放弃我的修改，使用最新内容',
          '确认放弃（你的修改将丢失）',
        ],
      ],
      ['ofAnotherTab', ['用我的内容覆盖']],
    ] as const) {
      const id = `restored-${way}`;
      doc(id);
      const srv = versioned();
      srv.start();
      await open(id, async () => {
        await toEnd();
        await type('mine');
        srv.failing.add(`PUT ${id}`);
        win.goTo('other');
        await until('the other', () => body()?.startsWith('# other'));
        await sleep(500);
        srv.failing.clear();
        win.goTo(id);
        await answer('恢复');
        await until('restored', () => body()?.includes('mine'));
        await sleep(500);
        backup.write = async () => ({ ok: false, reason: 'quota' });
        srv.write(id, '<p>theirs</p>');
        await toEnd();
        await type('more');
        win.goTo('other');
        await until('the conflict', dialog);
        await sleep(300);
        backup.write = write;
        if (way === 'ofAnotherTab')
          await write({
            ...{ userId: 'u1', kbId: 'kb1', nodeId: id, name: 'n' },
            ...{ content: '<p>tab</p>', contentType: 'html' },
            ...{ baseVersion: 'v1', writer: 'tab' },
          });
        for (const it of settle) await answer(it);
        await until('closed', () => !dialog());
        await sleep(500);
        out[way] = [docs[id].content, await kept(id)];
        win.goTo(id);
        await sleep(1000);
        (out[way] as unknown[]).push(!!dialog());
      });
    }
    return out;
  },
  // A leave waits for the decision about a conflict, when that of a document
  // left before comes up and is decided first.
  leaveWaits: async () => {
    doc('first');
    doc('second');
    const srv = versioned();
    srv.start();
    return open('first', async () => {
      await toEnd();
      await type('mine');
      srv.write('first', '<p>theirs</p>');
      srv.hold('PUT first');
      win.goTo('second');
      await until('the second', () => title()?.value === 'name second');
      await sleep(500);
      await toEnd();
      await type('mine');
      srv.write('second', '<p>theirs</p>');
      win.switchTo('other');
      await until('the conflict', () => buttons().includes('留下'));
      const before = buttons();
      srv.letGo('PUT first');
      await until('the first one', () => said()?.startsWith('你离开前'));
      await answer('用我的内容覆盖');
      await until('the second one', () => said()?.startsWith('你的修改仍在'));
      const after = buttons();
      await answer('用我的内容覆盖并离开');
      await until('the other', () => body()?.startsWith('# other'));
      return {
        before,
        after,
        stored: [docs.first.content, docs.second.content],
        left: [!!dialog(), closing()],
      };
    });
  },
  // The document that is open is chosen in the list, and its changes are given
  // up: nothing is left, but that edit has ended.
  givenUpForItself: async () => {
    doc('itself');
    const srv = versioned();
    srv.start();
    return open('itself', async () => {
      await toEnd();
      await type('mine');
      srv.write('itself', '<p>theirs</p>');
      win.switchTo('itself');
      await answer('查看最新内容');
      await answer('放弃我的修改并离开');
      await answer('确认放弃（你的修改将丢失）');
      await sleep(1000);
      const shown = body()?.trim();
      await toEnd();
      await type('more');
      await save();
      await sleep(500);
      return {
        shown,
        stored: docs.itself.content,
        sent: srv.sent('itself').map(it => it.slice(1)),
        after: [!!dialog(), closing()],
      };
    });
  },
  // Left at once, while the first of two saves is still on its way: the title
  // and icon of "重命名", and the text with a summary typed just before.
  leftAtOnce: async () => {
    const out: Record<string, unknown> = {};
    const saved = () =>
      saves().map(({ body }) =>
        Object.entries(body!)
          .filter(([it]) => !/^(id|kb_id)$/.test(it))
          .map(([it, value]) => (it === 'emoji' ? it : `${it}: ${value}`)),
      );
    const leave = async (id: string) => {
      await until('the save', () => srv.waiting(`PUT ${id}`));
      win.goTo('other');
      await until('the other', () => body()?.startsWith('# other'));
      await sleep(700); // longer than what is saved a moment after typing
      srv.letGo(`PUT ${id}`);
      await sleep(500);
    };
    const srv = versioned();
    srv.start();
    doc('renamed');
    await open('renamed', async () => {
      await menu('更多', '重命名');
      await until('the dialog', dialog);
      await press('the icon', () => byText('[role=dialog] button', '📄'));
      const icon = await until('the icons', () =>
        document
          .querySelector('em-emoji-picker')
          ?.shadowRoot?.querySelector<HTMLElement>('.category button'),
      );
      icon!.click();
      await sleep(300);
      focusEnd(dialog()!.querySelector<HTMLInputElement>('input')!);
      await type('T');
      srv.hold('PUT renamed');
      void press('保存', () => byText('[role=dialog] button', '保存'));
      await leave('renamed');
      out.renamed = saved();
    });
    srv.start();
    doc('summed');
    await open('summed', async () => {
      await toEnd();
      await type('mine');
      focusEnd(summary());
      srv.hold('PUT summed');
      await type('s');
      win.goTo('other');
      await leave('summed');
      out.summed = saved();
    });
    return out;
  },
  // "重命名" whose icon is not saved: the dialog stays and says the title is
  // saved; saved again, the icon is saved as well.
  renameIcon: async () => {
    const srv = versioned();
    srv.start();
    doc('iconed');
    let iconFails = true;
    const answerOf = server.answer;
    server.answer = r =>
      iconFails &&
      r.method === 'PUT' &&
      (r.body as { emoji?: string })?.emoji !== undefined
        ? { success: false, message: '出错了' }
        : answerOf(r);
    const sent = () =>
      saves().map(({ body }) =>
        Object.keys(body!).filter(it => /^(name|emoji)$/.test(it)),
      );
    return open('iconed', async () => {
      await menu('更多', '重命名');
      await until('the dialog', dialog);
      await press('the icon', () => byText('[role=dialog] button', '📄'));
      const icon = await until('the icons', () =>
        document
          .querySelector('em-emoji-picker')
          ?.shadowRoot?.querySelector<HTMLElement>('.category button'),
      );
      icon!.click();
      await sleep(300);
      focusEnd(dialog()!.querySelector<HTMLInputElement>('input')!);
      await type('T');
      const { messages, stop } = listen();
      await answer('保存');
      await sleep(500);
      const failed = {
        open: !!dialog(),
        messages: messages.splice(0),
        sent: sent(),
        name: docs.iconed.name,
      };
      requests.length = 0;
      iconFails = false;
      await answer('保存');
      await until('closed', () => !dialog());
      await sleep(300);
      stop();
      return { failed, again: { messages, sent: sent() } };
    });
  },
  // Neither saved nor kept when it is left: there is nothing to decide, but
  // the user is told.
  leftAndLost: async () => {
    const out: Record<string, unknown> = {};
    const backup = getBrowserDraftBackup();
    const { write } = backup;
    for (const hasRoom of [false, true]) {
      const id = `lost-${hasRoom}`;
      doc(id);
      const srv = versioned();
      srv.start();
      await open(id, async () => {
        if (!hasRoom)
          backup.write = async () => ({ ok: false, reason: 'quota' });
        await toEnd();
        await type('mine');
        await sleep(1300); // the backup
        srv.failing.add(`PUT ${id}`);
        const { messages, stop } = listen();
        win.goTo('other');
        await until('the other', () => body()?.startsWith('# other'));
        await sleep(700);
        stop();
        backup.write = write;
        out[hasRoom ? 'kept' : 'lost'] = [
          messages.filter(it => /离开/.test(it)),
          await kept(id),
        ];
      });
    }
    return out;
  },
  'cell again true false, typed': conflictCell('again', true, false, 'new'),
  'cell again true false, unreadable': conflictCell('again', true, false, 'Q'),
};

win.editorTyping = (async () => {
  const errors: string[] = [];
  window.addEventListener('error', e => errors.push(e.message));
  const out: Record<string, unknown> = {};
  for (const [name, run] of Object.entries(cases))
    if (new RegExp(win.cases).test(name)) out[name] = await run();
  return { ...out, errors };
})();
