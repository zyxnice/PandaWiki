// Page for tests/contribute.test.mjs: the real review dialog of a
// contribution against a fake backend. Reports what each case showed, sent
// and, for hostile content, whether any of it ran or stayed active.
import axios, { type InternalAxiosRequestConfig } from 'axios';
import { createRoot } from 'react-dom/client';
import { Provider } from 'react-redux';
import type { ContributeDetail } from '@/request/contribute';
import { newAddresses } from '@/utils/contributeSource';
import { Editor as EditorContent, useTiptap } from '@ctzhian/tiptap';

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
  content_version: 'c-v1',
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
const notDrawn = () =>
  document.querySelector<HTMLElement>('.not-drawn')?.innerText;
/** opens the preview and waits for what comes out of it */
const draw = async () => {
  const button = buttons('渲染预览').at(-1)!;
  if (button.disabled) return;
  button.click();
  const until = Date.now() + 15_000;
  do await wait(20);
  while (/正在渲染/.test(notDrawn() ?? '') && Date.now() < until);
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
      for (const view of ['', '和提交时的原文对照', '渲染预览']) {
        if (view) await click(view);
        seen[view] = {
          shown:
            page.text().includes('TEXT_END') &&
            !!document.querySelector('.ProseMirror') === (view === '渲染预览'),
          active: active(),
        };
      }
      out[`hostile-${type}`] = { seen, ran: marks.__ran };
      await page.done();
    }

    // the source, letter for letter: what a rendered page does not show
    const hidden = {
      html:
        '<!-- COMMENT --><p title="TITLE" data-x="ATTR">a<b>b</b></p><details><summary>s</summary><p>FOLDED</p></details>' +
        '<p><span data-tooltip="TOOLTIP">t</span> z\u200bw\u202ecod.exe\u00a0 \u3000end  </p>\r\n<p>' +
        'LONG'.repeat(5000) +
        'EOL</p><pre><code class="language-js NOTE">x</code></pre>',
      md:
        '[//]: # (COMMENT)\n\n[unused]: https://unused.example/x "DEFINITION"\n\n```js NOTE\nx\ty\n```\n' +
        '[a](https://a.example "TITLE")\n<!-- c -->\n:::details\n:::detailsContent\nFOLDED\n:::\n:::\n' +
        '\u2066x\u2069 \u{e0041}\u0007\ufeff\u00ad  \n\n\n' +
        'LONG'.repeat(5000) +
        'EOL\n',
    };
    const marked = (text: string) =>
      [...text]
        .map(c =>
          '\u200b\u202e\u00a0\u3000\r\u2066\u2069\u{e0041}\u0007\ufeff\u00ad'.includes(
            c,
          )
            ? `⟦U+${c.codePointAt(0)!.toString(16).toUpperCase().padStart(4, '0')}⟧`
            : c,
        )
        .join('');
    /** the text of one side, put together from its lines */
    const column = (side: 'first' | 'last') =>
      [...document.querySelectorAll('.source .row:not(.title)')]
        .map(row => row[`${side}ElementChild`] as HTMLElement)
        .filter(line => line.dataset.no)
        .map(
          (line, i) =>
            (i && line.dataset.no !== '↳' ? '\n' : '') + line.textContent,
        )
        .join('');
    const clipped = () =>
      [...document.querySelectorAll('.source, .source .line')].filter(
        el => el.scrollWidth > el.clientWidth || !el.clientHeight,
      ).length;
    out.source = {};
    for (const [type, content] of Object.entries(hidden)) {
      const old = content.replace('COMMENT', 'OLD');
      for (const kind of ['edit', 'add']) {
        const page = await show({
          meta: { emoji: '', content_type: type },
          content,
          ...(kind === 'add'
            ? { type: 'add', original_node: null, base_content: null }
            : { original_node: { ...base.original_node!, content: old } }),
        });
        (out.source as Record<string, unknown>)[`${kind} ${type}`] = {
          now: column('last') === marked(content),
          old: kind === 'add' || column('first') === marked(old),
          changed: [...document.querySelectorAll('.source mark')].map(
            el => el.textContent,
          ),
          clipped: clipped(),
          rows: document.querySelectorAll('.source .row').length,
        };
        await page.done();
      }
    }
    // too long to compare: still all there, and in a reasonable time
    let page: Awaited<ReturnType<typeof show>>;
    const huge = 'line\n'.repeat(150_000) + 'HUGE_END';
    let started = performance.now();
    const long = await show({
      meta: { emoji: '', content_type: 'md' },
      content: huge,
    });
    const folds = () => [
      ...document.querySelectorAll<HTMLElement>('.source .fold'),
    ];
    const notice = () =>
      document.querySelector<HTMLElement>('.hidden-notice')?.innerText;
    const unread = () => !!document.querySelector('.unread');
    const hugeMs = performance.now() - started;
    const first = {
      folds: folds().length,
      rows: document.querySelectorAll('.source .row').length,
      notice: notice(),
      unread: unread(),
      end: long.text().includes('HUGE_END'),
    };
    folds().at(-1)!.querySelector('button')!.click();
    await wait(300);
    out.huge = {
      ...first,
      ms: hugeMs,
      left: folds().length,
      endShown: long.text().includes('HUGE_END'),
    };
    await long.done();

    // what is hidden to make the dialog open quickly is never passed over in
    // silence: said, counted, with its changes and addresses
    const lines = Array.from({ length: 3000 }, (_, i) => `第 ${i} 行`);
    const edited = [...lines];
    for (const i of [10, 1200, 2900]) edited[i] += ' CHANGED';
    edited[2500] += ' https://hidden.example/x';
    const shownAll = await show({
      meta: { emoji: '', content_type: 'md' },
      content: edited.join('\n'),
      original_node: { ...base.original_node!, content: lines.join('\n') },
    });
    const paged = {
      first: shownAll.text().includes('第 10 行 CHANGED'),
      second: shownAll.text().includes('第 1200 行 CHANGED'),
      third: shownAll.text().includes('第 2900 行 CHANGED'),
      notice: notice(),
      folds: folds().map(it => it.innerText.replace(/\s+/g, ' ')),
      addresses: document.querySelector<HTMLElement>('.addresses')?.innerText,
      unread: unread(),
      complete: false,
      stillUnread: true,
    };
    while (folds().length) {
      folds()[0].querySelector('button')!.click();
      await wait(100);
    }
    paged.complete = column('last') === edited.join('\n');
    paged.stillUnread = unread() || !!notice();
    out.paged = paged;
    await shownAll.done();

    // whatever is sent, the review opens and can be rejected at once
    const filled = (unit: string, bytes = 1 << 20) =>
      unit.repeat(bytes / new TextEncoder().encode(unit).length);
    const heavy: Record<string, [md: boolean, content: string]> = {
      'one unseen character': [false, `<p>${filled('\u200b')}</p>`],
      'control characters': [false, `<p>${filled('\x7f', 300_000)}</p>`],
      'unseen characters': [false, `<p>${filled('\u200b\u200c\u2060')}</p>`],
      'unseen and seen ones': [false, `<p>${filled('a\u200b')}</p>`],
      'marks as text': [false, `<p>${filled('⟦a')}</p>`],
      'two scripts': [false, `<p>${filled('中a')}</p>`],
      'cells over many columns': [
        false,
        `<table><tbody><tr>${'<td colspan="99999"><p>x</p></td>'.repeat(150)}</tr></tbody></table>`,
      ],
      'cells over many rows': [
        false,
        `<table><tbody>${'<tr><td colspan="100" rowspan="100"><p>x</p></td></tr>'.repeat(300)}</tbody></table>`,
      ],
      addresses: [true, filled('a@a.')],
      'different addresses': [
        true,
        Array.from({ length: 60_000 }, (_, i) => `//a${i}.cn\n`).join(''),
      ],
      backslashes: [true, filled('\\')],
      backticks: [true, filled('`a ')],
      'lines of tables': [true, filled('|a|\n')],
      tags: [true, filled('<b>x</b>')],
      'empty lines': [true, filled('\n')],
    };
    out.heavy = {};
    for (const [name, [md, content]] of Object.entries(heavy)) {
      let blocked = 0;
      const start = performance.now();
      let last = start;
      const tick = setInterval(() => {
        const now = performance.now();
        blocked = Math.max(blocked, now - last);
        last = now;
      }, 10);
      page = await show({
        meta: { emoji: '', content_type: md ? 'md' : 'html' },
        content,
      });
      const opened = performance.now() - start;
      await click('拒绝');
      (out.heavy as Record<string, unknown>)[name] = {
        opened,
        blocked,
        rejecting: document.querySelectorAll('.MuiDialog-root').length === 2,
        approve: !buttons('采纳')[0].disabled,
        preview: !buttons('渲染预览')[0].disabled,
      };
      clearInterval(tick);
      await page.done();
    }
    started = performance.now();
    newAddresses('', 'https://a.example/&amp;x '.repeat(40_000));
    newAddresses('', 'https://a.example/'.repeat(55_000));
    newAddresses('', '%2525&amp;'.repeat(100_000));
    out.addressesMs = performance.now() - started;
    // one long word: read once, not again from each of its characters
    const words = ['a', 'a.', 'a+b', '%25', '&#', '="', '//a', '\\u{'].map(
      unit => unit.repeat(200_000 / unit.length),
    );
    words.push('\\'.repeat(100_000) + '"'.repeat(100_000));
    out.words = [];
    for (const word of words) {
      started = performance.now();
      newAddresses('', word);
      (out.words as unknown[]).push({
        word: word.slice(0, 4),
        ms: performance.now() - started,
      });
    }
    started = performance.now();
    const word = await show({ content: `<p>${'a'.repeat(1 << 20)}</p>` });
    out.wordMs = performance.now() - started;
    // cut into lines and pages, nothing left out
    while (folds().length) {
      folds()[0].querySelector('button')!.click();
      await wait(20);
    }
    out.wordShown = column('last').replace(/<\/?p>/g, '').length;
    await word.done();

    // addresses of other sites, however they are written
    const written: Record<string, string> = {
      plain: '见 https://new.example/a 和 [x](http://two.example/b)。',
      attribute: '<a href="https://new.example/a">x</a>',
      entities: '<a href="&#104;ttps&colon;//new.example/a">x</a>',
      'entities twice': '&amp;#104;ttps&amp;#58;//new.example/a',
      percent: '[x](%68ttps%3A%2F%2Fnew.example/a)',
      nested: 'https://old.example/?u=https%3A%2F%2Fnew.example%2Fa',
      escapes: '[x](https\\://new\\.example/a)',
      'no protocol': '<img src="//new.example/a">',
      backslashes: '<a href="/\\new.example/a">x</a>',
      'no slashes': '<a href="https:new.example/a">x</a>',
      'encoded line break': '<a href=ht&#10;tps://new.exa&Tab;mple/a>x</a>',
      www: '看 www.new.example/a',
      comment: '<!-- https://new.example/a -->',
      definition: '[unused]: <https://new.example/a>',
      code: '```\nhttps://new.example/a\n```',
      quoted: 'https://old.example".new.example/a',
      turned: 'https://new.example/a\u202egpj.x',
      looks: 'https://оld.example/a',
      known: 'https://old.example/known 和 //old.example/known',
      other: 'a/b, 12:30, color:red, C:\\x, <b class="x">1 // 2</b>',
    };
    out.addresses = Object.fromEntries(
      Object.entries(written).map(([name, now]) => [
        name,
        newAddresses(
          '<p>https://old.example/known //old.example/known</p>',
          now,
        ),
      ]),
    );
    // in the dialog, also those a browser puts together from several parts
    out.listed = [];
    for (const [type, content] of [
      ['html', '<p>x</p><!-- https://listed.example/x -->'],
      [
        'html',
        '<p>a="b</p><p><a href="https:\n/\n/listed.example/x">y</a></p>',
      ],
      ['md', '[y](<https:\t/\t/listed.example/x>)'],
    ]) {
      page = await show({ meta: { emoji: '', content_type: type }, content });
      (out.listed as unknown[]).push(
        document.querySelector<HTMLElement>('.addresses')?.innerText,
      );
      await page.done();
    }

    // an ordinary change: the shown version goes with the approval; two
    // clicks send one request
    page = await show({});
    out.first = {
      approve: !buttons('采纳')[0].disabled,
      said: notDrawn(),
    };
    await draw();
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
    const compared: string[] = [];
    for (const view of ['和当前草稿对照', '和提交时的原文对照']) {
      await click(view);
      compared.push(column('first') + column('last'));
    }
    await draw();
    await click('采纳');
    const beforeConfirm = sent.length;
    await click('覆盖草稿');
    out.conflict = { text: conflictText, compared, beforeConfirm, sent };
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
    await draw();
    await click('采纳');
    await click('采纳');
    await wait(500);
    const loadedAgain = {
      text: page.text(),
      preview: !buttons('渲染预览')[0].disabled,
      approve: !buttons('采纳')[0].disabled,
      said: notDrawn(),
    };
    await draw();
    out.changed = {
      sent,
      ...loadedAgain,
      drawnAgain: !buttons('采纳')[0].disabled,
      ...page.state,
    };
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
    await draw();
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

    // what the original does not have cannot be approved, nor what is not
    // checked yet or cannot be read
    const picture = '<p>P <img src="https://pic.example/x.png"></p>';
    const chart = '```mermaid\ngraph TD\nA-->B\n```\n';
    const md = { emoji: '', content_type: 'md' };
    const checks: Record<string, Partial<ContributeDetail>> = {
      text: {},
      picture: { content: picture },
      'picture of the original': { content: picture, base_content: picture },
      // (the draft is not what the submitter saw)
      'picture of the draft': {
        content: picture,
        original_node: { ...base.original_node!, content: picture },
      },
      'picture of the draft, original unknown': {
        content: picture,
        base_content: null,
        original_node: { ...base.original_node!, content: picture },
      },
      'picture, original unknown': { content: picture, base_content: null },
      'picture in a new document': {
        type: 'add',
        original_node: null,
        base_content: null,
        content: picture,
      },
      'new document': { type: 'add', original_node: null, base_content: null },
      flowchart: { meta: md, content: chart, base_content: 'graph TD' },
      'flowchart changed': {
        meta: md,
        content: chart.replace('B', 'C'),
        base_content: chart,
      },
      formula: { meta: md, content: 'a $x$', base_content: 'a' },
      'formula kept': { meta: md, content: '改 $x$', base_content: 'a $x$' },
      'flowchart as text': { meta: md, content: chart.replace(/`/g, '') },
      unreadable: { meta: md, content: '> '.repeat(9_900) + 'x' },
    };
    out.checks = {};
    for (const [name, detail] of Object.entries(checks)) {
      const waiting: boolean[] = [];
      const seen = new MutationObserver(() => {
        if (document.body.textContent?.includes('正在检查有没有新增'))
          waiting.push(buttons('采纳')[0].disabled);
      });
      seen.observe(document.body, { childList: true, subtree: true });
      page = await show(detail);
      seen.disconnect();
      const button = buttons('采纳')[0];
      const early = !button.disabled;
      await draw();
      button.click();
      await wait(100);
      (out.checks as Record<string, unknown>)[name] = {
        waited: waiting.length > 0 && !waiting.includes(false),
        early,
        approve: !button.disabled,
        preview: !buttons('渲染预览')[0].disabled,
        dialogs: document.querySelectorAll('.MuiDialog-root').length,
        said: page.text().match(/^.*(?:新增的，|用时太长).*$(?:\n.*)?/m)?.[0],
      };
      await page.done();
    }

    // not checked to the end: never taken for clean, the reviewer decides
    // whether to go on (the clock runs 40 s ahead at every look)
    const clock = performance.now.bind(performance);
    let ahead = 0;
    const slowly = () => {
      performance.now = () => clock() + (ahead += 40_000);
    };
    const normally = () => {
      performance.now = clock;
    };
    const state = () => ({
      approve: !buttons('采纳')[0].disabled,
      preview: !buttons('渲染预览')[0].disabled,
      reject: !buttons('拒绝')[0].disabled,
      goOn: buttons('接着检查').length,
      said: page.text().match(/^.*(?:还没检查完|用时太长).*$/m)?.[0],
    });
    out.slow = [];
    for (const goOn of [slowly, normally]) {
      slowly();
      page = await show({});
      const first = state();
      goOn();
      await click('接着检查');
      (out.slow as unknown[]).push({ first, then: state() });
      normally();
      await page.done();
    }

    // how long the preview takes decides: whether it is slow, does not work
    // or was in the background, where the browser draws nothing
    const outcome = () => ({
      approve: !buttons('采纳')[0].disabled,
      reject: !buttons('拒绝')[0].disabled,
      said: notDrawn(),
    });
    const between = async (change: () => void) => {
      buttons('渲染预览').at(-1)!.click();
      await wait(100);
      change();
    };
    const drawn: Record<string, unknown> = {};
    out.drawn = drawn;
    const jump = (ms: number) => {
      const now = performance.now;
      performance.now = () => now.call(performance) + ms;
    };
    page = await show({});
    await between(() => jump(5100));
    drawn.meanwhile = outcome();
    await draw();
    drawn.slow = outcome();
    // the second time it would be faster, for a reader it is the first
    await click('原文对照');
    await draw();
    await wait(900);
    drawn['slow, again'] = outcome();
    normally();
    await click('拒绝');
    await click('拒绝');
    drawn['slow, rejected'] = sent;
    await page.done();

    page = await show({});
    await between(() => jump(4000));
    await draw();
    drawn['not as slow'] = outcome();
    normally();
    await page.done();

    page = await show({});
    await between(() => void 0);
    await click('原文对照');
    drawn['left before the end'] = outcome();
    await page.done();

    // a flowchart that comes later than everything else
    const chartOnly = '<div data-type="flow" data-code="graph TD;A-->B"></div>';
    const { requestAnimationFrame: nextFrame } = window;
    page = await show({ content: chartOnly, base_content: chartOnly });
    window.requestAnimationFrame = callback =>
      /renderMermaid\(/.test(String(callback))
        ? (setTimeout(callback, 1500) as unknown as number)
        : nextFrame(callback);
    const hasChart = () => !!document.querySelector('.flow svg');
    await between(() => void 0);
    await wait(900);
    drawn['chart missing'] = { ...outcome(), chart: hasChart() };
    await draw();
    drawn['chart there'] = { ...outcome(), chart: hasChart() };
    window.requestAnimationFrame = nextFrame;
    await page.done();

    const { MutationObserver: Observer } = window;
    page = await show({});
    window.MutationObserver = class {
      constructor() {
        throw new Error('broken');
      }
    } as unknown as typeof MutationObserver;
    await draw();
    window.MutationObserver = Observer;
    drawn.failed = { ...outcome(), text: page.text().includes('NEW_END') };
    await page.done();

    let isAway = false;
    Object.defineProperty(document, 'hidden', {
      configurable: true,
      get: () => isAway,
    });
    const hide = (value: boolean) => {
      isAway = value;
      document.dispatchEvent(new Event('visibilitychange'));
    };
    page = await show({});
    await between(() => {
      hide(true);
      jump(60_000);
    });
    await wait(700);
    drawn.hidden = outcome();
    hide(false);
    await wait(50);
    await draw();
    drawn['shown again'] = outcome();
    // and once it is drawn it stays
    const place = document.querySelector('.ProseMirror');
    hide(true);
    hide(false);
    await wait(50);
    drawn['hidden later'] = {
      ...outcome(),
      same: !!place && place === document.querySelector('.ProseMirror'),
    };
    delete (document as { hidden?: unknown }).hidden;
    normally();
    await page.done();

    // what cannot be approved (any more) is checked before a preview as well
    const others: Record<string, Partial<ContributeDetail>> = {
      rejected: { status: 'rejected' },
      'rejected picture': { status: 'rejected', content: picture },
      'picture, original deleted': { original_node: null, content: picture },
    };
    out.others = {};
    for (const [name, detail] of Object.entries(others)) {
      page = await show(detail);
      (out.others as Record<string, unknown>)[name] = {
        preview: !buttons('渲染预览')[0].disabled,
        said: page.text().match(/^.*新增的，.*$/m)?.[0],
      };
      await page.done();
    }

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
      // in the original as well, or it could not be approved
      page = await show({ content, base_content: content });
      await click('渲染预览');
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
      (out.covered as Record<string, unknown>)[name] = {
        rendered: !!document.querySelector('.ProseMirror')?.textContent,
        corner: at(5, 5) || at(innerWidth - 5, innerHeight - 5),
        reachable: ['拒绝', '采纳', '原文对照'].every(reachable),
      };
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
    // flowcharts and embedded pages are text, folded blocks are open
    const flow = 'graph TD\nA["<img src=\'https://chart.example/x.png\'>"]-->B';
    const shown = {
      html:
        '<p>TEXT_END <a href="https://site.example/a">LINK_A</a></p><a type="block" href="https://site.example/b">LINK_B</a><p><a href="javascript:window.__ran++">LINK_C</a></p>' +
        `<div data-type="flow" data-code="${flow.replace(/"/g, '&quot;').replace(/</g, '&lt;')}"></div>` +
        '<iframe src="https://frame.example/x"></iframe><details><summary>S</summary><div data-type="detailsContent"><p>FOLDED</p></div></details>',
      md:
        'TEXT_END [LINK_A](https://site.example/a) <https://site.example/LINK_B>\n\n<a href="https://site.example/c">LINK_C</a>\n\n' +
        `\`\`\`mermaid\n${flow}\n\`\`\`\n\n<iframe src="https://frame.example/x"></iframe>\n\n` +
        ':::youtube {src="https://www.youtube.com/watch?v=abcdefghijk"} :::\n\n<details><summary>S</summary><div data-type="detailsContent"><p>FOLDED</p></div></details>\n',
    };
    out.preview = {};
    for (const [type, content] of Object.entries(shown)) {
      page = await show({
        meta: { emoji: '', content_type: type },
        content,
        base_content: content,
      });
      const inSource = loads.splice(0);
      await draw();
      // at once: approving waits until the flowchart is there
      const charts = document.querySelectorAll('.flow svg g').length;
      await wait(300);
      const text = page.text();
      const folded = [...document.querySelectorAll('.ProseMirror p')].find(
        el => el.textContent === 'FOLDED',
      ) as HTMLElement | undefined;
      (out.preview as Record<string, unknown>)[type] = {
        links: ['LINK_A', 'LINK_B', 'LINK_C'].every(t => text.includes(t)),
        hrefs: [...document.querySelectorAll('.ProseMirror a[href]')].map(a =>
          a.getAttribute('href'),
        ),
        flow: text.includes(flow) && text.includes('流程图源代码'),
        frames: text.split('内嵌页面（预览时不加载）').length - 1,
        framed: text.includes('https://frame.example/x'),
        chart: charts > 0,
        drawn: document.querySelectorAll(
          '.ProseMirror img[src], .ProseMirror iframe',
        ).length,
        unfolded: !!folded && folded.getBoundingClientRect().height > 10,
        // as on the page of a reader
        breaks: !!folded && getComputedStyle(folded).wordBreak,
        inSource,
        loads: [...new Set(loads.splice(0))],
      };
      // looking at the preview does not take the approval away
      (out.preview as Record<string, Record<string, unknown>>)[type].approve =
        !buttons('采纳')[0].disabled;
      await page.done();
    }

    // an editor for rich text knows more syntax (:::excalidraw): one opened
    // before does not change what the preview shows
    const editing = createRoot(
      app.appendChild(document.createElement('section')),
    );
    const Editing = () => (
      <EditorContent editor={useTiptap({ editable: true }).editor!} />
    );
    editing.render(<Editing />);
    await wait(500);
    page = await show({
      meta: { emoji: '', content_type: 'md' },
      content:
        'TEXT_END\n\n:::excalidraw\n```\n:::\n\n![x](https://code.example/a.png)\n\n```\n',
    });
    loads.splice(0);
    await click('渲染预览');
    await wait(500);
    out.edited = { shown: page.text().includes('TEXT_END'), loads };
    await page.done();
    editing.unmount();

    out.ran = marks.__ran;
    return out;
  })();
