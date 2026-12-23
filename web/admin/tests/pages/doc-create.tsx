// Page for tests/doc-create.test.mjs: the dialog and the row in the document
// tree that create a document, with a server that answers only when told to.
// The requests go through the real client.
import { ITreeItem } from '@/api';
import DragTree from '@/components/Drag/DragTree';
import DocAddByCustomText from '@/pages/document/component/DocAddByCustomText';
import store from '@/store';
import { setKbId } from '@/store/slices/config';
import { theme } from '@/themes';
import { ThemeProvider } from '@ctzhian/ui';
import dayjs from 'dayjs';
import 'dayjs/locale/zh-cn';
import relativeTime from 'dayjs/plugin/relativeTime';
import { ReactNode, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { Provider } from 'react-redux';

dayjs.extend(relativeTime);

const w = window as unknown as Record<string, unknown>;
const sleep = (ms: number) => new Promise(r => setTimeout(r, ms));

Object.defineProperty(window, 'localStorage', {
  value: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
});
const opened: string[] = [];
window.open = url => {
  opened.push(String(url));
  return null;
};

type Request = { method: string; url: string; name?: string };
let requests: Request[] = [];
let waiting: ((status: number, body: unknown) => void)[] = [];
/** answers all requests on their way */
const answer = async (status: number, body: unknown) => {
  const now = waiting;
  waiting = [];
  now.forEach(reply => reply(status, body));
  await sleep(300);
};
const failed = () => answer(500, { success: false, message: 'server error' });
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
  private request: Request = { method: '', url: '' };
  open(method: string, url: string) {
    this.request = { method: method.toUpperCase(), url };
  }
  setRequestHeader() {}
  getAllResponseHeaders() {
    return 'content-type: application/json';
  }
  abort() {}
  send(body?: string) {
    requests.push({ ...this.request, name: body && JSON.parse(body).name });
    waiting.push((status, reply) => {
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
const use = async (f: Form, name: string, redraw?: () => void) => {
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
  await failed();
  const afterError = look(f);
  // Enter this time, held down
  enter(f.input()!);
  enter(f.input()!);
  await sleep(100);
  enter(f.input()!);
  const again = look(f);
  await created('new-id');
  return { typing, slow, afterError, again, done: look(f) };
};

let redrawTree = () => {};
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
  treeData = data;
  return <DragTree data={data} updateData={d => setData(d as ITreeItem[])} />;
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
    input: () =>
      document.querySelector<HTMLInputElement>(
        'input[placeholder="请输入文档名称"]',
      ),
    submit: () => button('body', '保存'),
    cancel: () => button('body', '取消'),
  };
  close = await draw(<Tree row={{}} />);
  // the tree is drawn again while the server does not answer
  out.row = await use(row, '目录里的文档', () => redrawTree());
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

  out.opened = opened;
  return out;
})();
