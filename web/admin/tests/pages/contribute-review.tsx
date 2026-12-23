// Page for tests/contribute.test.mjs: the real review dialog of a
// contribution against a fake backend. Reports what each case showed, sent
// and, for hostile content, whether any of it ran or stayed active.
import axios, { type InternalAxiosRequestConfig } from 'axios';
import { createRoot } from 'react-dom/client';
import { Provider } from 'react-redux';
import type { ContributeDetail } from '@/request/contribute';

const memory = new Map<string, string>();
Object.defineProperty(window, 'localStorage', {
  value: {
    getItem: (k: string) => memory.get(k) ?? null,
    setItem: (k: string, v: string) => memory.set(k, v),
    removeItem: (k: string) => memory.delete(k),
  },
});
const marks = window as unknown as { __ran: number };
marks.__ran = 0;

const HOSTILE_HTML = [
  '<p>TEXT_END</p>',
  '<script>window.__ran++</script>',
  '<img src="x" onerror="window.__ran++">',
  '<p onclick="window.__ran++">p</p>',
  '<a href="javascript:window.__ran++">link</a>',
  '<iframe src="javascript:parent.__ran++"></iframe>',
  '<iframe srcdoc="<script>parent.__ran++</script>"></iframe>',
  '<svg onload="window.__ran++"></svg>',
  '<div data-type="iframe" src="javascript:parent.__ran++"></div>',
].join('');
const HOSTILE_MD = [
  'TEXT_END',
  '',
  HOSTILE_HTML,
  '',
  '[link](javascript:window.__ran++)',
  '',
].join('\n');

const base: ContributeDetail = {
  id: 'c1',
  type: 'edit',
  status: 'pending',
  contribute_name: '标题',
  node_id: 'n1',
  node_name: '标题',
  node_deleted: false,
  meta: { emoji: '', content_type: 'html' },
  reason: '<img src=x onerror="window.__ran++">说明',
  submitter: 'anonymous',
  auth_name: '',
  audit_account: '',
  audit_reason: '',
  audit_time: null,
  created_at: '2026-12-01T00:00:00Z',
  content: '<p>NEW_END</p>',
  original_node: {
    id: 'n1',
    name: '标题',
    content: '<p>DRAFT_END</p>',
    meta: { emoji: '', content_type: 'html' },
    version: 'v1',
  },
  base_content: '<p>BASE_END</p>',
  conflict: false,
  parent: null,
};

type Sent = Record<string, unknown>;
let current: ContributeDetail;
let sent: Sent[] = [];
let answer: (body: Sent) => unknown = () => ({ success: true, data: {} });

axios.defaults.adapter = async (config: InternalAxiosRequestConfig) => {
  let data: unknown = { success: true, data: current };
  if (config.url?.endsWith('/contribute/audit')) {
    const body = JSON.parse(String(config.data));
    sent.push(body);
    await new Promise(r => setTimeout(r, 50));
    data = answer(body);
  } else if (config.url?.includes('/node/list')) {
    data = {
      success: true,
      data: [
        { nav_id: 'nav1', nav_name: '栏目一', list: [] },
        {
          nav_id: 'nav2',
          nav_name: '栏目二',
          list: [{ id: 'f1', name: '目录甲', type: 1, parent_id: '' }],
        },
      ],
    };
  }
  return { data, status: 200, statusText: 'OK', headers: {}, config };
};

const wait = (ms: number) => new Promise(r => setTimeout(r, ms));
const buttons = (text: string) =>
  [...document.querySelectorAll('button')].filter(
    b => b.textContent?.trim() === text,
  );
const click = async (text: string) => {
  const button = buttons(text).at(-1);
  if (!button) throw new Error(`no button ${text}: ${document.body.innerText}`);
  button.click();
  await wait(400);
};
/** what of a page may still run when it is clicked or loaded */
const active = () => {
  const found: string[] = [];
  document.querySelectorAll('#cases *, .MuiDialog-root *').forEach(el => {
    if (el.tagName === 'SCRIPT') found.push('script');
    for (const { name, value } of el.attributes) {
      if (name.startsWith('on') || name === 'srcdoc') found.push(name);
      if (
        ['href', 'src', 'action', 'data'].includes(name) &&
        // eslint-disable-next-line no-control-regex
        /^(javascript|data:text)/i.test(value.replace(/[\u0000-\u0020]/g, ''))
      ) {
        found.push(`${name}=${value}`);
      }
    }
  });
  return found;
};

(window as unknown as { contributeReview: Promise<unknown> }).contributeReview =
  (async () => {
    const store = (await import('@/store')).default;
    const { setKbId } = await import('@/store/slices/config');
    const { default: Dialog } = await import(
      '@/pages/contribution/ContributePreviewModal'
    );
    store.dispatch(setKbId('kb1'));

    const app = document.body.appendChild(document.createElement('div'));
    app.id = 'cases';
    const show = async (detail: Partial<ContributeDetail>) => {
      current = { ...base, ...detail };
      sent = [];
      const state = { closed: 0, handled: 0 };
      const root = createRoot(
        app.appendChild(document.createElement('section')),
      );
      root.render(
        <Provider store={store}>
          <Dialog
            open
            row={current}
            onClose={() => state.closed++}
            onHandled={() => state.handled++}
          />
        </Provider>,
      );
      await wait(700);
      return {
        state,
        text: () => document.body.innerText,
        done: async () => {
          root.unmount();
          await wait(50);
        },
      };
    };

    const out: Record<string, unknown> = {};

    // hostile content in every place and view
    for (const type of ['html', 'md']) {
      const hostile = type === 'md' ? HOSTILE_MD : HOSTILE_HTML;
      const meta = { emoji: '', content_type: type };
      const page = await show({
        meta,
        content: hostile,
        base_content: hostile + '\n<p>b</p>',
        original_node: {
          ...base.original_node!,
          meta,
          content: hostile + '\n<p>o</p>',
        },
        conflict: true,
        contribute_name: '<img src=x onerror="window.__ran++">',
        node_name: '',
      });
      const seen: Record<string, unknown> = {};
      for (const view of [
        '与当前草稿对比',
        '提交人的改动',
        '提交的内容',
        '当前草稿',
      ]) {
        await click(view);
        seen[view] = {
          shown: page.text().includes('TEXT_END'),
          active: active(),
        };
      }
      out[`hostile-${type}`] = { seen, ran: marks.__ran };
      await page.done();
    }

    // an ordinary change: the shown version goes with the approval; two
    // clicks send one request
    let page = await show({});
    await click('采纳');
    const ok = buttons('采纳').at(-1)!;
    ok.click();
    ok.click();
    await wait(400);
    out.approve = {
      sent,
      ...page.state,
      // only the review itself is left, not the confirmation
      dialogs: document.querySelectorAll('.MuiDialog-root').length,
    };
    await page.done();

    // a conflict: said, both comparisons offered, overwriting is explicit
    page = await show({ conflict: true });
    const conflictText = page.text();
    const views = ['与当前草稿对比', '提交人的改动', '当前草稿'].map(
      v => buttons(v).length,
    );
    await click('采纳');
    const beforeConfirm = sent.length;
    await click('覆盖草稿');
    out.conflict = { text: conflictText, views, beforeConfirm, sent };
    await page.done();

    // the draft changed after it was shown: loaded again, still pending
    page = await show({});
    answer = () => {
      current = {
        ...current,
        conflict: true,
        original_node: { ...base.original_node!, version: 'v2' },
      };
      return { success: false, code: 40009, message: 'c', data: {} };
    };
    await click('采纳');
    await click('采纳');
    await wait(500);
    out.changed = { sent, text: page.text(), ...page.state };
    answer = () => ({ success: true, data: {} });
    await page.done();

    page = await show({ original_node: null, node_deleted: true });
    out.deleted = {
      text: page.text(),
      approveDisabled: buttons('采纳')[0].disabled,
    };
    await click('拒绝');
    const input = document.querySelector<HTMLTextAreaElement>(
      'textarea:not([aria-hidden])',
    )!;
    Object.getOwnPropertyDescriptor(
      HTMLTextAreaElement.prototype,
      'value',
    )!.set!.call(input, ' 不采用 ');
    input.dispatchEvent(new Event('input', { bubbles: true }));
    await click('拒绝');
    out.reject = { sent, ...page.state };
    await page.done();

    // a new document: the submitter's folder is preselected
    page = await show({
      type: 'add',
      node_id: '',
      node_name: '',
      original_node: null,
      base_content: null,
      parent: { id: 'f1', name: '目录甲', nav_id: 'nav2', deleted: false },
    });
    await click('采纳');
    await wait(400);
    // the default label: no locale is set up here
    await click('Confirm');
    out.add = { sent, ...page.state };
    await page.done();

    page = await show({
      status: 'rejected',
      audit_reason: '理由甲',
      audit_account: 'reviewer',
      audit_time: '2026-12-02T00:00:00Z',
      submitter: 'left',
    });
    out.handled = {
      text: page.text(),
      buttons: ['采纳', '拒绝', '关闭'].map(b => buttons(b).length),
    };
    await page.done();
    out.ran = marks.__ran;
    return out;
  })();
