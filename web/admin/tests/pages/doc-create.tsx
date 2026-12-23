// Page for tests/doc-create.test.mjs: the dialog and the row in the document
// tree that create a document, with a server that answers only when told to.
// The requests go through the real client.
import { ITreeItem } from '@/api';
import DragTree from '@/components/Drag/DragTree';
import DocAddByCustomText from '@/pages/document/component/DocAddByCustomText';
import DocPageList from '@/pages/document/layout/DocPageList';
import request from '@/request/httpClient';
import { DomainNodeListItemResp } from '@/request/types';
import store from '@/store';
import { setKbId, setNavId } from '@/store/slices/config';
import { theme } from '@/themes';
import { ThemeProvider } from '@ctzhian/ui';
import dayjs from 'dayjs';
import 'dayjs/locale/zh-cn';
import relativeTime from 'dayjs/plugin/relativeTime';
import { ReactNode, useEffect, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { Provider } from 'react-redux';

dayjs.extend(relativeTime);

const w = window as unknown as Record<string, unknown>;
const sleep = (ms: number) => new Promise(r => setTimeout(r, ms));
// the 30 seconds a new row waits for an answer pass faster here
const setTimer = window.setTimeout.bind(window);
w.setTimeout = (run: () => void, ms?: number) =>
  setTimer(run, ms === 30000 ? 1500 : ms);

Object.defineProperty(window, 'localStorage', {
  value: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
});
const opened: string[] = [];
window.open = url => {
  opened.push(String(url));
  return null;
};

type Request = {
  method: string;
  url: string;
  name?: string;
  key?: string;
  /** says that it is another try, not a new submission */
  retry?: string;
  body?: string;
};
let requests: Request[] = [];
/** of the answers: none of an api that does not recognise a second try */
let replyHeaders = '';
let waiting: ((status: number, body: unknown) => void)[] = [];
/** answers all requests on their way */
const answer = async (status: number, body: unknown) => {
  const now = waiting;
  waiting = [];
  now.forEach(reply => reply(status, body));
  await sleep(300);
};
const failed = () => answer(500, { success: false, message: 'server error' });
/** the backend says no: nothing was created */
const refused = () => answer(200, { success: false, message: '栏目无效' });
/** the connection is lost before an answer */
const lost = () => answer(0, null);
const created = (id: string) => answer(200, { success: true, data: { id } });

// just enough of XMLHttpRequest for axios
class MockXHR extends EventTarget {
  status = 0;
  statusText = '';
  readyState = 0;
  responseType = '';
  response = '';
  responseText = '';
  upload = new EventTarget();
  onloadend: (() => void) | null = null;
  onerror: (() => void) | null = null;
  private request: Request = { method: '', url: '' };
  open(method: string, url: string) {
    this.request = { method: method.toUpperCase(), url };
  }
  setRequestHeader(name: string, value: string) {
    if (name === 'Idempotency-Key') this.request.key = value;
    if (name === 'Idempotency-Retry') this.request.retry = value;
  }
  getAllResponseHeaders() {
    return `content-type: application/json${replyHeaders}`;
  }
  abort() {}
  send(body?: string) {
    const name = body && JSON.parse(body).name;
    requests.push({ ...this.request, name, body });
    waiting.push((status, reply) => {
      if (!status) return this.onerror?.();
      this.response = this.responseText = JSON.stringify(reply);
      this.status = status;
      this.readyState = 4;
      this.onloadend?.();
    });
  }
}
w.XMLHttpRequest = MockXHR;

const type = async (input: HTMLInputElement, text: string) => {
  // past React's own value property, so that it sees the change
  Object.getOwnPropertyDescriptor(
    HTMLInputElement.prototype,
    'value',
  )!.set!.call(input, text);
  input.dispatchEvent(new Event('input', { bubbles: true }));
  await sleep(50);
};
const enter = (input: HTMLInputElement, isComposing = false) =>
  input.dispatchEvent(
    new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, isComposing }),
  );

const draw = async (page: ReactNode) => {
  const el = document.body.appendChild(document.createElement('div'));
  const root = createRoot(el);
  root.render(
    <Provider store={store}>
      <ThemeProvider theme={theme} defaultMode='light' storageManager={null}>
        {page}
      </ThemeProvider>
    </Provider>,
  );
  await sleep(300);
  return () => {
    root.unmount();
    el.remove();
  };
};

/** what a form shows: the parts are looked up again each time */
type Form = {
  input: () => HTMLInputElement | null | undefined;
  submit: () => HTMLButtonElement | undefined;
  cancel: () => HTMLButtonElement | undefined;
};
const button = (scope: string, text: string) =>
  [...document.querySelectorAll<HTMLButtonElement>(`${scope} button`)].find(
    b => b.textContent === text,
  );
const look = (f: Form) => ({
  open: !!f.input(),
  value: f.input()?.value,
  submitDisabled: f.submit()?.disabled,
  loading: !!f.submit()?.querySelector('[role=progressbar]'),
  cancelDisabled: f.cancel()?.disabled,
  requests: requests.map(r => `${r.method} ${r.name}`),
});

/**
 * Submits over and over while the server does not answer, gets an error,
 * and submits again.
 */
const use = async (
  f: Form,
  name: string,
  redraw?: () => void,
  fail = failed,
) => {
  requests = [];
  await type(f.input()!, name);
  const composing = async () => {
    enter(f.input()!, true);
    await sleep(100);
    return look(f);
  };
  const typing = await composing();
  // in the same tick, before anything is drawn again
  f.submit()!.click();
  f.submit()!.click();
  enter(f.input()!);
  await sleep(100);
  f.submit()!.click();
  enter(f.input()!);
  f.cancel()!.click();
  document.querySelector<HTMLElement>('[role=dialog] h2 button')?.click(); // the X of the dialog
  redraw?.();
  await sleep(300);
  const slow = look(f);
  await fail();
  const afterError = look(f);
  const hint = document.querySelector('.MuiFormHelperText-root')?.textContent;
  // Enter this time, held down
  enter(f.input()!);
  enter(f.input()!);
  await sleep(100);
  enter(f.input()!);
  const again = look(f);
  await created('new-id');
  return { typing, slow, afterError, hint, again, done: look(f) };
};

let redrawTree = () => {};
let setTree: (data: ITreeItem[]) => void = () => {};
let refreshed = 0;
let treeData: ITreeItem[] = [];
const Tree = ({ row }: { row: Partial<ITreeItem> }) => {
  const [data, setData] = useState<ITreeItem[]>([
    {
      id: 'folder',
      name: '目录',
      level: 0,
      type: 1,
      children: [
        {
          id: 'temp',
          name: '',
          level: 1,
          type: 2,
          emoji: '',
          status: 1,
          isEditting: true,
          parentId: 'folder',
          ...row,
        } as ITreeItem,
      ],
    } as ITreeItem,
  ]);
  const [, setVersion] = useState(0);
  redrawTree = () => setVersion(v => v + 1);
  setTree = setData;
  treeData = data;
  return (
    <DragTree
      data={data}
      updateData={d => setData(d as ITreeItem[])}
      refresh={() => refreshed++}
    />
  );
};

const rowInputs = () => [
  ...document.querySelectorAll<HTMLInputElement>(
    'input[placeholder="请输入文档名称"]',
  ),
];
const rowInput = () => rowInputs()[0] ?? null;
/** what the new row shows */
const lookRow = () => {
  const input = rowInput();
  const save = button('body', '保存');
  return {
    value: input?.value,
    readOnly: input?.readOnly,
    // whether it can be saved: null when there is no such button
    save: save ? !save.disabled : null,
    refresh: !!button('body', '刷新列表'),
    retry: !!button('body', '再试一次'),
    hint: document.querySelector('.MuiFormHelperText-root')?.textContent || '',
    requests: requests.length,
  };
};
/** the text of the messages on the page (they are drawn outside of the row) */
const toasts = () =>
  [...document.querySelectorAll('[role=alert], .MuiAlert-message')]
    .map(e => e.textContent)
    .join('|') || document.body.innerText;
/** the messages that were shown since the last time, each once per message */
const newToasts = () =>
  [...document.querySelectorAll<HTMLElement>('.MuiAlert-message')]
    .filter(e => !e.dataset.seen && (e.dataset.seen = 'yes'))
    .map(e => e.textContent);
/** saves name in a new row, with a second click and Enter right after */
const send = async (name: string) => {
  requests = [];
  await type(rowInput()!, name);
  await tryAgain();
};
const tryAgain = async (text = '保存') => {
  button('body', text)?.click();
  button('body', text)?.click();
  const input = rowInput();
  if (input) enter(input);
  await sleep(100);
};

w.docCreate = (async () => {
  store.dispatch(setKbId('kb'));
  const out: Record<string, unknown> = {};

  const dialog: Form = {
    input: () =>
      document.querySelector<HTMLInputElement>(
        '[role=dialog] input[name=name]',
      ),
    submit: () => button('[role=dialog]', '创建'),
    cancel: () =>
      button('[role=dialog]', '取消') || button('[role=dialog]', 'Cancel'),
  };
  const Dialog = ({ type }: { type: 1 | 2 }) => {
    const [open, setOpen] = useState(true);
    return (
      <DocAddByCustomText
        open={open}
        type={type}
        onClose={() => setOpen(false)}
        onCreated={n => ((out.createdNodes ||= []) as unknown[]).push(n)}
      />
    );
  };
  let close = await draw(<Dialog type={2} />);
  out.document = await use(dialog, '同名文档');
  close();
  close = await draw(<Dialog type={1} />);
  out.folder = await use(dialog, '同名文件夹');
  close();
  await sleep(300);

  const row: Form = {
    input: rowInput,
    submit: () => button('body', '保存'),
    cancel: () => button('body', '取消'),
  };
  close = await draw(<Tree row={{}} />);
  // the tree is drawn again while the server does not answer
  out.row = await use(row, '目录里的文档', () => redrawTree(), refused);
  out.rowSaved = treeData[0].children?.map(c => [c.id, c.name, c.isEditting]);
  close();

  // another name of an existing document; cancelled, the old one is back
  close = await draw(<Tree row={{ id: 'doc', name: '旧名字' }} />);
  await type(row.input()!, '写了一半');
  row.cancel()!.click();
  await sleep(100);
  out.cancelled = document.body.innerText.includes('旧名字');
  close();
  close = await draw(<Tree row={{ id: 'doc', name: '旧名字' }} />);
  out.rename = await use(row, '新名字');
  close();

  // no answer: it may have been created
  const noAnswer: Record<string, unknown> = {};
  for (const [how, end] of Object.entries({
    lost,
    gateway: () => answer(504, '<html>504 Gateway Time-out</html>'),
    timeout: () => sleep(1500),
  })) {
    close = await draw(<Tree row={{}} />);
    newToasts();
    await send('没有回应的文档');
    const sending = lookRow();
    await end();
    const after = lookRow();
    const told = newToasts();
    await tryAgain();
    const cancel = !!button('body', '取消');
    refreshed = 0;
    button('body', '刷新列表')?.click();
    noAnswer[how] = {
      sending,
      after,
      told,
      again: requests.length,
      cancel,
      refreshed,
    };
    close();
    waiting = [];
  }
  out.noAnswer = noAnswer;

  // the folder is closed and opened again while the server does not answer:
  // the row is another one, the request is the same
  close = await draw(<Tree row={{}} />);
  await send('慢慢建的文档');
  setTree(treeData.map(f => ({ ...f, collapsed: true })));
  await sleep(100);
  const closed = lookRow();
  setTree(treeData.map(f => ({ ...f, collapsed: false })));
  await sleep(100);
  await tryAgain();
  const reopened = lookRow();
  await created('slow-id');
  out.reopened = {
    closed: closed.value,
    reopened,
    saved: treeData[0].children?.map(c => [c.id, c.name, !!c.creating]),
  };
  close();

  // the list is loaded again meanwhile (coming back to the browser tab does
  // that): the row stays until it was created, cancelled or, without an
  // answer, until the list that was asked for with its button is there
  let load: (names: string[]) => void = () => {};
  let go: (nav: string) => void = () => {};
  const node = (id: string, name: string, type: 1 | 2) =>
    ({
      id,
      name,
      type,
      parent_id: type === 2 ? 'folder' : '',
      position: 1,
    }) as DomainNodeListItemResp;
  const Page = () => {
    const [names, setNames] = useState(['已有的文档']);
    load = setNames;
    const [nav, setNav] = useState('nav');
    go = setNav;
    // the list of a page that was left cannot be loaded any more
    const shown = useRef(true);
    useEffect(() => () => void (shown.current = false), []);
    const [groups, setGroups] = useState<
      { nav_id: string; list: DomainNodeListItemResp[] }[]
    >([]);
    useEffect(() => {
      setGroups([
        {
          nav_id: 'nav',
          list: [
            node('folder', '目录', 1),
            ...names.map(name => node(name, name, 2)),
          ],
        },
        {
          nav_id: 'other',
          list: [{ ...node('else', '另一栏的文档', 2), parent_id: '' }],
        },
        { nav_id: 'empty', list: [] },
      ]);
    }, [names]);
    return (
      <DocPageList
        groups={groups}
        nav_id={nav}
        refresh={() => shown.current && refreshed++}
        wikiUrl=''
        onPublishOpen={() => {}}
        onRagOpen={() => {}}
      />
    );
  };
  close = await draw(<Page />);
  const menuItem = (text: string) =>
    [...document.querySelectorAll<HTMLElement>('#cascader *')].find(
      e => e.children.length === 0 && e.textContent === text,
    );
  const press = async (e?: HTMLElement | null) => {
    e?.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
    e?.click();
    await sleep(300);
  };
  /** a new folder in the folder of the list, saved */
  const sendNew = async (name: string) => {
    const buttons = document.querySelector('li')!.querySelectorAll('button');
    await press([...buttons].at(-1));
    await press(menuItem('创建文件夹'));
    await send(name);
  };
  await sendNew('没有回应的目录');
  load(['已有的文档', '别人刚建的文档']);
  await sleep(300);
  await tryAgain();
  out.reloaded = {
    row: lookRow(),
    text: document.body.innerText.includes('别人刚建的文档'),
  };
  await lost();
  const reload = async () => {
    load(['已有的文档']);
    await sleep(300);
    return lookRow();
  };
  const unasked = await reload();
  button('body', '刷新列表')?.click();
  await sleep(100);
  const asked = lookRow(); // the list is not there yet
  out.reloadedAfter = {
    unasked,
    asked,
    loaded: (await reload()).value ?? null,
  };
  await sendNew('不能用的名字');
  await refused();
  await type(rowInput()!, '正在改的名字');
  out.reloadedRefused = await reload();
  button('body', '取消')?.click();
  await sleep(100);
  out.reloadedCancelled = (await reload()).value ?? null;
  // "删除" in the menu of the row
  await sendNew('不要的目录');
  await refused();
  await press(
    [...rowInput()!.closest('li')!.querySelectorAll('button')].at(-1),
  );
  await press(menuItem('删除'));
  await press(button('[role=dialog]', '删除'));
  await answer(200, { success: true });
  out.reloadedDeleted = [
    requests.at(-1)!.url.split('/').at(-1),
    (await reload()).value ?? null,
  ];
  close();

  // another 栏目 is opened and then the first one again, from the list that is
  // on the page already: the row is there, as is what became of it meanwhile
  const visit = async (nav: string) => {
    go(nav);
    await sleep(300);
  };
  const switched: Record<string, unknown> = {};
  close = await draw(<Page />);
  for (const away of ['other', 'empty']) {
    await sendNew('报销流程');
    await visit(away);
    const gone = lookRow().value === undefined;
    await visit('nav');
    await tryAgain();
    const back = lookRow();
    await visit(away);
    await lost();
    const told = toasts().includes('“报销流程”可能已经建成');
    await visit('nav');
    await tryAgain();
    const unknown = lookRow();
    // the list that is loaded now says whether it exists; when that failed, or
    // is not there yet, the row is still needed
    button('body', '刷新列表')?.click();
    await visit(away);
    await visit('nav');
    const notLoaded = lookRow();
    await visit(away);
    load(['已有的文档', '报销流程']);
    await sleep(300);
    await visit('nav');
    const fresh = lookRow().value ?? null;

    await sendNew('写错的名字');
    await visit(away);
    await refused();
    await visit('nav');
    const no = lookRow();
    button('body', '取消')?.click();
    await visit(away);
    await visit('nav');
    const cancelled = lookRow().value ?? null;

    await sendNew('建成的目录');
    await visit(away);
    refreshed = 0;
    await created('created-id');
    await visit('nav');
    switched[away] = {
      gone,
      back,
      told,
      unknown,
      notLoaded,
      fresh,
      no,
      cancelled,
      created: [refreshed, lookRow().value ?? null],
    };
  }
  close();
  out.switched = switched;

  // the same with another page of the console: the list is loaded again
  close = await draw(<Page />);
  await sendNew('离开页面时在建的目录');
  close();
  close = await draw(<Page />);
  await tryAgain();
  const returned = lookRow();
  await refused();
  out.returned = [returned, lookRow()];
  // created while another 栏目 is open on the page that was drawn anew
  await tryAgain();
  close();
  close = await draw(<Page />);
  await visit('other');
  refreshed = 0;
  await created('created-id');
  out.returnedCreated = refreshed;
  // the connection is lost while another page is open
  await visit('nav');
  await sendNew('离开后断开的目录');
  close();
  await lost();
  close = await draw(<Page />);
  out.returnedUnknown = lookRow();
  button('body', '刷新列表')?.click();
  await reload();
  close();

  // an api that recognises a second try by its key: it can be sent again
  const SUPPORTED = '\r\nidempotency-supported: 1';
  /** the page loads something, which tells what the api can do */
  const hello = async (headers: string) => {
    replyHeaders = headers;
    void request({ path: '/api/v1/user', method: 'GET' });
    await sleep(50);
    await answer(200, { success: true, data: {} });
  };
  const gateway = () => answer(504, '<html>504 Gateway Time-out</html>');
  const timeout = async () => {
    await sleep(1500);
    waiting = []; // the browser gave these up
  };
  /** whether all tries were the same request, to be recognised */
  const allSame = () =>
    !!requests[0].key &&
    requests.every(
      (r, i) =>
        r.key === requests[0].key &&
        r.body === requests[0].body &&
        r.retry === (i ? '1' : undefined),
    );
  /** the backend answers with what it created before */
  const replayed = async (id: string) => {
    replyHeaders = `${SUPPORTED}\r\nidempotency-replayed: true`;
    await created(id);
    replyHeaders = SUPPORTED;
  };
  await hello(SUPPORTED);
  const again: Record<string, unknown> = {};
  for (const [how, end] of Object.entries({ lost, gateway, timeout })) {
    close = await draw(<Tree row={{}} />);
    newToasts();
    await send('再试一次的文档');
    await end();
    const after = lookRow();
    const told = newToasts();
    const cancel = !!button('body', '取消');
    await tryAgain('再试一次');
    const sending = lookRow();
    // no answer again, and then the one that was given before
    await end();
    const twice = lookRow();
    const toldTwice = newToasts();
    await tryAgain('再试一次');
    await replayed('again-id');
    again[how] = {
      after,
      told,
      cancel,
      sending,
      twice,
      toldTwice,
      done: newToasts(),
      requests: requests.length,
      same: allSame(),
      saved: treeData[0].children?.map(c => [c.id, c.name, !!c.creating]),
    };
    close();
  }
  out.again = again;

  // the api was set back to an older one meanwhile: no second try
  close = await draw(<Tree row={{}} />);
  await send('退回旧版时的文档');
  await lost();
  const offered = lookRow();
  await hello('');
  requests.pop();
  newToasts();
  await tryAgain('再试一次');
  const setBack = lookRow();
  await hello(SUPPORTED);
  requests.pop();
  await tryAgain('再试一次');
  out.setBack = { offered, setBack, still: lookRow(), told: newToasts() };
  close();

  // what the server says itself is not said a second time in other words
  close = await draw(<Tree row={{}} />);
  await send('服务器说明原因的文档');
  await answer(503, { success: false, message: '还在处理' });
  const busy = [newToasts(), lookRow()];
  // turned away before it was looked at: still nothing known about the first
  await tryAgain('再试一次');
  await answer(429, { success: false, message: '请求太频繁' });
  const turnedAway = [newToasts(), lookRow()];
  // the server looked and says no: nothing was created
  await tryAgain('再试一次');
  await refused();
  const no = [newToasts(), lookRow()];
  const sameUntilNo = allSame();
  await type(rowInput()!, '改过的名字');
  await tryAgain();
  await created('changed-id');
  out.againRefused = {
    busy,
    turnedAway,
    no,
    sameUntilNo,
    changed: [
      requests.at(-1)!.name,
      requests.at(-1)!.key !== requests[0].key,
      newToasts(),
    ],
  };
  close();

  // away and back again: another 栏目, whose id would make it another request
  close = await draw(<Page />);
  await sendNew('换栏目再试的目录');
  await visit('other');
  await lost();
  const toldAway = newToasts();
  await visit('nav');
  store.dispatch(setNavId('other-nav'));
  await sleep(100);
  const back = lookRow();
  await tryAgain('再试一次');
  refreshed = 0;
  await created('moved-id');
  // the first one had not arrived: it was created only now
  const recreated = [
    allSame(),
    refreshed,
    lookRow().value ?? null,
    newToasts(),
  ];
  // the other way out is still there
  await sendNew('刷新列表看的目录');
  await lost();
  refreshed = 0;
  button('body', '刷新列表')?.click();
  await sleep(100);
  const asking = [refreshed, lookRow()];
  out.againAway = {
    toldAway,
    back,
    recreated,
    asking,
    loaded: (await reload()).value ?? null,
    requests: requests.length,
  };
  close();

  // the same name is saved in a second row, which ends the first submission
  // for that row, but not for the one that still offers another try
  close = await draw(<Page />);
  await sendNew('同名的两行');
  await lost();
  const firstTry = requests[0];
  await press(
    [...document.querySelector('li')!.querySelectorAll('button')].at(-1),
  );
  await press(menuItem('创建文件夹'));
  await type(rowInputs().at(-1)!, '同名的两行');
  button('body', '保存')?.click();
  await sleep(100);
  newToasts();
  await replayed('same-id');
  const toldSecond = newToasts();
  const secondRow = requests.at(-1)!;
  const oldRow = lookRow();
  await tryAgain('再试一次');
  const lastTry = requests.at(-1)!;
  await replayed('same-id');
  out.twoRows = {
    oldRow,
    requests: requests.length,
    keys: [secondRow, lastTry].map(r => r.key === firstTry.key),
    retry: [firstTry, secondRow, lastTry].map(r => r.retry ?? null),
    toldSecond,
    told: newToasts(),
    left: lookRow().value ?? null,
  };
  close();

  // the list was loaded again and the same name is meant to be created once
  // more: whether the backend did so is for it to say
  close = await draw(<Page />);
  const anotherRow = [];
  for (const end of [replayed, created]) {
    await sendNew('刷新后再建的目录');
    await lost();
    button('body', '刷新列表')?.click();
    await reload();
    newToasts();
    await sendNew('刷新后再建的目录');
    await end('another-id');
    anotherRow.push([requests[0].retry ?? null, newToasts()]);
  }
  out.anotherRow = anotherRow;
  close();

  out.opened = opened;
  return out;
})();
