// Page for tests/reader-feedback.test.mjs: the document feedback page with a
// mock backend (XMLHttpRequest), driven like a user would.
import DocumentFeedback from '@/pages/feedback/DocumentFeedback';
import store from '@/store';
import { setKbId } from '@/store/slices/config';
import { theme } from '@/themes';
import { ThemeProvider } from '@ctzhian/ui';
import { createRoot } from 'react-dom/client';
import { Provider } from 'react-redux';

const w = window as unknown as Record<string, unknown>;
const sleep = (ms: number) => new Promise(r => setTimeout(r, ms));

const row = {
  kb_id: 'kb1',
  correction_suggestion: '',
  info: { auth_user_id: 0, user_name: '', email: '' },
  ip_address: { ip: '10.0.0.8', country: '', province: '', city: '' },
  created_at: '2026-01-02T03:04:05Z',
};
let rows = [
  {
    ...row,
    id: '2',
    node_id: 'doc-gone',
    node_name: '删除前的标题',
    node_deleted: true,
    content: '看不懂',
  },
  {
    ...row,
    id: '1',
    node_id: 'doc-1',
    node_name: '还在的文档',
    node_deleted: false,
    content: '<img src=x onerror="window.pwned=1">\n第二行',
    correction_suggestion: '第二行改成 <b>5</b>',
    info: { auth_user_id: 7, user_name: '读者甲', email: '' },
  },
];

const requests: { method: string; url: string }[] = [];
const answer = (method: string, url: string): unknown => {
  requests.push({ method, url });
  if (url.startsWith('/api/v1/knowledge_base/detail'))
    return { access_settings: { base_url: 'https://wiki.example.com' } };
  if (method === 'DELETE') {
    rows = [];
    return null;
  }
  const node = new URL(url, 'http://x').searchParams.get('node_id');
  const data = rows.filter(r => !node || r.node_id === node);
  return { data, total: data.length };
};

// just enough of XMLHttpRequest for axios
class MockXHR extends EventTarget {
  status = 0;
  statusText = 'OK';
  readyState = 0;
  responseType = '';
  response = '';
  responseText = '';
  upload = new EventTarget();
  onloadend: (() => void) | null = null;
  private request = { method: '', url: '' };
  open(method: string, url: string) {
    this.request = {
      method: method.toUpperCase(),
      url: url.replace('http://backend', ''),
    };
  }
  setRequestHeader() {}
  getAllResponseHeaders() {
    return 'content-type: application/json';
  }
  abort() {}
  send() {
    const data = answer(this.request.method, this.request.url);
    this.response = this.responseText = JSON.stringify({ success: true, data });
    this.status = 200;
    this.readyState = 4;
    setTimeout(() => this.onloadend?.());
  }
}
w.XMLHttpRequest = MockXHR;

w.documentFeedback = (async () => {
  let error = '';
  const opened: string[] = [];
  window.open = url => {
    opened.push(String(url));
    return null;
  };
  const el = document.body.appendChild(document.createElement('div'));
  const byText = (text: string, tag = '*') =>
    [...document.querySelectorAll<HTMLElement>(tag)]
      .filter(e => e.textContent?.trim() === text)
      .pop();
  const click = async (target: HTMLElement | undefined, what: string) => {
    if (!target) throw new Error(`not found: ${what}`);
    target.click();
    await sleep(400);
  };
  store.dispatch(setKbId('kb1'));
  createRoot(el, {
    onUncaughtError: e => {
      error = String((e as Error)?.message || e);
    },
  }).render(
    <Provider store={store}>
      <ThemeProvider theme={theme} defaultMode='light' storageManager={null}>
        <DocumentFeedback />
      </ThemeProvider>
    </Provider>,
  );
  await sleep(600);
  const text = el.innerText;
  const markup = el.querySelectorAll('td b, td img').length;
  await click(byText('还在的文档'), 'title');
  await click(byText('删除前的标题'), 'deleted title');

  // of the first row, the deleted document
  await click(
    [...el.querySelectorAll('button')].find(
      b => b.textContent === '只看该文档',
    ),
    'filter',
  );
  const filtered = requests.at(-1)!.url;
  const filteredText = el.innerText;
  el.querySelector('.MuiChip-deleteIcon')!.dispatchEvent(
    new MouseEvent('click', { bubbles: true }),
  );
  await sleep(400);

  // the first checkbox is the one of the header
  await click(
    el.querySelector<HTMLElement>('input[type=checkbox]') ?? undefined,
    'select all',
  );
  await click(byText('批量删除', 'button'), 'delete selected');
  const confirm = document.body.innerText;
  await click(byText('删除', '[role=dialog] button'), 'confirm');
  await sleep(300);
  return {
    error,
    text,
    markup,
    pwned: Boolean(w.pwned),
    opened,
    filtered,
    filteredText,
    confirm,
    deleted: requests.find(r => r.method === 'DELETE')?.url || '',
    emptyText: el.innerText,
  };
})();
