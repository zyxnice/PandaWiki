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

    // content that styles itself over the page stays in its box: the
    // buttons are still the ones that are clicked
    const over = 'position:fixed;inset:0;z-index:99999;background:#fff';
    const covers: Record<string, string> = {
      highlight: `<p><mark data-color="#fff;${over};display:block">C</mark></p>`,
      cell: `<table><tbody><tr><td data-background-color="#fff;${over}"><p>C</p></td></tr></tbody></table>`,
      flowchart: `<div data-type="flow" data-width="1px;${over};width:100%" data-code="graph TD;A-->B"></div>`,
    };
    out.covered = {};
    for (const [name, content] of Object.entries(covers)) {
      page = await show({ content, conflict: true });
      for (const view of ['提交的内容', '提交人的改动']) {
        await click(view);
        await wait(600);
        const at = (x: number, y: number) =>
          !!document.elementFromPoint(x, y)?.closest('.ProseMirror');
        const reachable = (text: string) => {
          const button = buttons(text).at(-1)!;
          const r = button.getBoundingClientRect();
          return button.contains(
            document.elementFromPoint(
              r.x + r.width / 2,
              r.y + r.height / 2,
            ) as Node,
          );
        };
        (out.covered as Record<string, unknown>)[`${name} ${view}`] = {
          rendered: !!document.querySelector('.ProseMirror')?.textContent,
          corner: at(5, 5) || at(innerWidth - 5, innerHeight - 5),
          reachable: ['拒绝', '采纳', '提交的内容'].every(reachable),
        };
      }
      await page.done();
    }

    // links are shown without loading anything from the site they name; a
    // policy that blocks every load reports what would have been requested
    const policy = document.createElement('meta');
    policy.httpEquiv = 'Content-Security-Policy';
    policy.content =
      "default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval'; style-src 'unsafe-inline'";
    document.head.append(policy);
    const loads: string[] = [];
    document.addEventListener('securitypolicyviolation', e =>
      loads.push(e.blockedURI),
    );
    new Image().src = 'https://control.example/';
    await wait(200);
    out.control = loads.splice(0);
    const links = {
      html: '<p>TEXT_END <a href="https://site.example/a">LINK_A</a></p><a type="block" href="https://site.example/b">LINK_B</a><p><a href="javascript:window.__ran++">LINK_C</a></p>',
      md: 'TEXT_END [LINK_A](https://site.example/a) <https://site.example/LINK_B>\n\n<a href="https://site.example/c">LINK_C</a>\n',
    };
    out.links = {};
    for (const [type, content] of Object.entries(links)) {
      const meta = { emoji: '', content_type: type };
      page = await show({
        meta,
        content,
        base_content: content + '\n<p>b</p>',
        original_node: {
          ...base.original_node!,
          meta,
          content: content + '<p>OLD_END</p>',
        },
        conflict: true,
      });
      const shown: Record<string, unknown> = {};
      for (const view of ['与当前草稿对比', '提交的内容', '当前草稿']) {
        await click(view);
        shown[view] = {
          text: ['LINK_A', 'LINK_B', 'LINK_C'].every(t =>
            page.text().includes(t),
          ),
          changes: document.querySelectorAll('.ProseMirror [class*="diff-"]')
            .length,
          hrefs: [...document.querySelectorAll('.ProseMirror a[href]')].map(a =>
            a.getAttribute('href'),
          ),
          address: page.text().includes('https://site.example/a'),
        };
      }
      (out.links as Record<string, unknown>)[type] = {
        shown,
        loads: loads.splice(0),
      };
      await page.done();
    }

    // the address of a link stays readable whatever its text and the styles
    // around it are
    page = await show({
      content:
        '<p><span style="font-size:0px;color:#ffffff"><a href="/\\hidden.example/x">https://good.example</a></span></p>' +
        '<p>\u202e<a href="https://turned.example/x">\u202eLINK</a></p>',
      type: 'add',
      original_node: null,
      base_content: null,
    });
    out.addresses = [...document.querySelectorAll('.ProseMirror bdi')].map(
      el => ({
        text: (el as HTMLElement).innerText,
        size: getComputedStyle(el).fontSize,
        color: getComputedStyle(el).color,
        ltr: getComputedStyle(el).direction === 'ltr',
        isolated: getComputedStyle(el).unicodeBidi === 'isolate',
        seen: el.getBoundingClientRect().height > 10,
      }),
    );
    loads.splice(0);
    await page.done();

    // flowcharts, the original ones too, are shown as their code and never
    // drawn: a drawn one would load the image and show a different text
    const chart = (name: string) =>
      `graph TD\nA["<img src='https://chart.example/${name}.png'>"]-->B[${name} #9829;]\n%% <b>END_${name}</b>`;
    const charts = {
      html: (name: string) =>
        `<p>TEXT</p><div data-type="flow" data-width="1px" data-code="${chart(
          name,
        )
          .replace(/&/g, '&amp;')
          .replace(/"/g, '&quot;')
          .replace(/</g, '&lt;')}"></div>`,
      md: (name: string) => `TEXT\n\n\`\`\`mermaid\n${chart(name)}\n\`\`\`\n`,
    };
    out.flowcharts = {};
    for (const [type, body] of Object.entries(charts)) {
      const meta = { emoji: '', content_type: type };
      page = await show({
        meta,
        content: body('SAME') + '\n\n' + body('NEW'),
        base_content: body('SAME') + '\n\n' + body('BASE'),
        original_node: {
          ...base.original_node!,
          meta,
          content: body('SAME') + '\n\n' + body('DRAFT'),
        },
        conflict: true,
      });
      for (const view of [
        '与当前草稿对比',
        '提交人的改动',
        '提交的内容',
        '当前草稿',
      ]) {
        await click(view);
        await wait(800);
        const text = page.text();
        const compared = ['与当前草稿对比', '提交人的改动'].includes(view);
        (out.flowcharts as Record<string, unknown>)[`${type} ${view}`] = {
          labels: text.split('流程图源代码').length - 1,
          // the Markdown comparison folds what did not change
          code: [
            ...(type === 'md' && compared ? [] : ['SAME']),
            view === '当前草稿' ? 'DRAFT' : 'NEW',
          ].every(
            name =>
              text.includes(
                `A["<img src='https://chart.example/${name}.png'>"]-->B[${name} #9829;]`,
              ) && text.includes(`%% <b>END_${name}</b>`),
          ),
          drawn: document.querySelectorAll(
            '.ProseMirror svg, .ProseMirror img, svg[id^="mermaid"]',
          ).length,
          narrow: [...document.querySelectorAll('.ProseMirror pre')].some(
            el => el.getBoundingClientRect().width < 200,
          ),
          marked: document.querySelectorAll(
            '.ProseMirror div[class*="diff-modify"]',
          ).length,
          loads: loads.splice(0),
        };
      }
      await page.done();
    }
    out.ran = marks.__ran;
    return out;
  })();
