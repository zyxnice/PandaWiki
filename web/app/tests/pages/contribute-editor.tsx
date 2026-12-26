// Page for tests/contribute-editor.test.mjs: the real contribution editor
// and the button that opens it, against a fake backend. Reports what the
// menus offer, what was sent, and what the reader is told. Each open page runs
// the cases named in window.cases. The computer may be slow: wait for what is
// to be seen; for a while only where nothing should come.
import type { KBDetail } from '@/assets/type';
import DocFab from '@/components/docFab';
import { StoreContext } from '@/provider';
import { ThemeStoreProvider } from '@/provider/themeStore';
import DocEditor from '@/views/editor';
import {
  EditorMarkdown,
  useTiptap,
  type UseTiptapReturn,
} from '@ctzhian/tiptap';
import { useState, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { captcha, route } from './contribute-editor-stubs';

const kbDetail = {
  base_url: '',
  settings: { contribute_settings: { is_enable: true } },
} as unknown as KBDetail;

const wait = (ms: number) => new Promise(resolve => setTimeout(resolve, ms));
// a blank page has no cookies
Object.defineProperty(document, 'cookie', { get: () => '', set: () => {} });

const errors: string[] = [];
/** the limit only ends a page where it never comes */
const until = async (what: string, done: () => unknown) => {
  for (const end = Date.now() + 60_000; Date.now() < end; await wait(20)) {
    const value = done();
    if (value) return value;
  }
  throw new Error(
    `timeout: ${what}; errors: ${errors}; page: ${document.body.innerText}`,
  );
};

/** what was changed is drawn */
const drawn = () =>
  new Promise(resolve =>
    requestAnimationFrame(() =>
      requestAnimationFrame(() => wait(0).then(resolve)),
    ),
  );
/** every message shown so far: they go away after a few seconds */
const said: string[] = [];
/** those that say why something was not done */
const refusals: string[] = [];
new MutationObserver(changes => {
  for (const node of changes.flatMap(it => [...it.addedNodes])) {
    if (!(node instanceof Element)) continue;
    for (const el of [node, ...node.querySelectorAll('[role="alert"]')]) {
      if (!el.matches('[role="alert"]')) continue;
      said.push(el.textContent!);
      if (el.matches('.MuiAlert-colorError')) refusals.push(el.textContent!);
    }
  }
}).observe(document.body, { childList: true, subtree: true });
const toldThat = (text: string) =>
  until(text, () => said.some(it => it.includes(text)));
/** the text of the page and every message shown */
const pageText = () => [document.body.innerText, ...said].join('\n');

type Editor = NonNullable<UseTiptapReturn['editor']>;
type Reply = { status?: number; body: unknown };
let replies: Record<string, Reply> = {};
let requests: string[] = [];
let submitted: { content?: string; content_type?: string } = {};
/** submissions: their Idempotency-Key and captcha */
const sent: { key: string | null; captcha: string }[] = [];
/** the backend never answers so many submissions */
let lost = 0;
window.fetch = async (input, init) => {
  const url = String(input);
  requests.push(url);
  if (url.includes('submit')) {
    const body = JSON.parse(String(init?.body));
    submitted = body;
    sent.push({
      key: new Headers(init?.headers).get('Idempotency-Key'),
      captcha: body.captcha_token,
    });
    if (lost-- > 0) throw new TypeError('Failed to fetch');
  }
  const reply = Object.entries(replies).find(([path]) => url.includes(path));
  if (!reply) throw new Error(`no reply for ${url}`);
  const { status = 200, body } = reply[1];
  const response = new Response(JSON.stringify(body), {
    status,
    headers: { 'Idempotency-Supported': '1' },
  });
  // relative addresses have no origin in a blank page
  Object.defineProperty(response, 'url', { value: `http://site.test${url}` });
  return response;
};

const show = async (node: ReactNode) => {
  const el = document.createElement('div');
  document.body.prepend(el);
  const root = createRoot(el, {
    onUncaughtError: error => errors.push(String(error)),
  });
  root.render(
    <ThemeStoreProvider themeMode='light'>
      <StoreContext.Provider value={{ kbDetail }}>{node}</StoreContext.Provider>
    </ThemeStoreProvider>,
  );
  return async () => {
    root.unmount();
    el.remove();
  };
};

const editorText = () =>
  document.querySelector<HTMLElement>('.tiptap.ProseMirror');
const click = (el: Element) =>
  el.dispatchEvent(new MouseEvent('click', { bubbles: true }));
const labelled = (text: string) =>
  [...document.querySelectorAll('button, li, div, span, p')].filter(
    el =>
      el.textContent?.trim() === text &&
      (el as HTMLElement).getClientRects().length > 0,
  );
const dialog = () => document.querySelector('[role="dialog"]');
const type = (el: HTMLInputElement | HTMLTextAreaElement, value: string) => {
  const proto = Object.getPrototypeOf(el);
  Object.getOwnPropertyDescriptor(proto, 'value')!.set!.call(el, value);
  el.dispatchEvent(new Event('input', { bubbles: true }));
};
const typeReason = () =>
  type(
    document.querySelector<HTMLTextAreaElement>(
      'textarea[placeholder^="请输入更新说明"]',
    )!,
    '说明',
  );
/** the text box Markdown is written in */
const ace = () =>
  document.querySelector<
    HTMLElement & {
      env: {
        editor: {
          getValue(): string;
          setValue(v: string): void;
          navigateFileEnd(): void;
          insert(text: string): void;
        };
      };
    }
  >('.ace_editor')?.env.editor;
const typeInEditor = (text: string) => {
  const el = editorText()!;
  el.focus();
  document.execCommand('insertText', false, text);
};
/** menus are drawn next to the page (its first child): their text and the names of icon buttons */
const popovers = () =>
  [...document.body.children]
    .slice(1)
    .flatMap(el => [
      (el as HTMLElement).innerText,
      ...[...el.querySelectorAll('[aria-label]')].map(it =>
        it.getAttribute('aria-label'),
      ),
    ])
    .join('\n');

/** hints drawn inside the empty paragraphs of the text */
const hints = () =>
  [...editorText()!.querySelectorAll('p')]
    .map(p => getComputedStyle(p, '::before').content)
    .filter(content => content !== 'none')
    .join('\n');

const LIST_OK = {
  '/share/v1/node/list': { body: { code: 0, success: true, data: [] } },
};

const start = async (over: Record<string, Reply> = {}, id?: string) => {
  route.params = id ? { id: [id] } : {};
  replies = { ...LIST_OK, ...over };
  requests = [];
  return show(<DocEditor />);
};

/**
 * The menu of "插入". Only once the editor is open: while it loads, the page
 * shows a toolbar that looks the same and is replaced.
 */
const insertButtons = () =>
  labelled('插入').filter(el => el.tagName === 'BUTTON');
const openMenu = async () => {
  click(insertButtons()[0]);
  await until('insert menu', () => popovers().includes('表格'));
};

/** a new document: what can be inserted, from every place that offers it */
const menus = async () => {
  const stop = await start();
  await until('editor', () => editorText()?.isContentEditable);
  const buttons = insertButtons();
  await openMenu();
  const insert = popovers();
  click(document.querySelector('.MuiBackdrop-root')!);
  await until('menu closed', () => !popovers().includes('表格'));

  const emptyHint = hints();
  editorText()!.focus();
  document.execCommand('insertParagraph');
  await until('second line', () => editorText()!.childElementCount > 1);
  await drawn();
  const lineHint = hints();

  typeInEditor('/');
  await wait(600); // no menu opens
  const slash = popovers();

  const mac = /Mac/.test(navigator.platform);
  for (const key of ['2', '3', '4', '5', '6', '7']) {
    editorText()!.dispatchEvent(
      new KeyboardEvent('keydown', {
        key,
        code: `Digit${key}`,
        keyCode: 48 + Number(key),
        ctrlKey: !mac,
        metaKey: mac,
        bubbles: true,
        cancelable: true,
      }),
    );
  }
  await toldThat('贡献文档暂不支持上传');
  await toldThat('投稿暂不支持新增或修改公式');
  const report = {
    insertButtons: buttons.length,
    insert,
    slash,
    emptyHint,
    lineHint,
    html: editorText()!.innerHTML,
    page: pageText(),
  };
  await stop();
  return report;
};

/** an existing Markdown document: what its toolbar offers */
const markdown = async () => {
  const stop = await start(
    {
      '/share/v1/node/detail': {
        body: {
          code: 0,
          success: true,
          data: {
            id: 'r1',
            name: '文档',
            type: 2,
            content: '# 原文\n',
            meta: { content_type: 'md' },
          },
        },
      },
    },
    'n1',
  );
  await until('editor', ace);
  const insertButton = insertButtons()[0];
  await openMenu();
  const insert = popovers();
  click(document.querySelector('.MuiBackdrop-root')!);
  await until('menu closed', () => !popovers().includes('表格'));

  const row = insertButton.closest('.MuiStack-root')!.parentElement!;
  // filling the window, the toolbar has more buttons
  const before = row.querySelectorAll('button').length;
  click(
    document.querySelector('[class*="md-display-mode"]')!.parentElement!
      .previousElementSibling!,
  );
  await until(
    'larger toolbar',
    () => row.querySelectorAll('button').length > before + 3,
  );
  // the icon buttons are named by their tooltips only
  row.querySelectorAll('button').forEach(el => {
    el.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
  });
  await until('names', () =>
    ['加粗', '代码块', '链接'].every(name => popovers().includes(name)),
  );
  const report = { insert, tools: popovers() };
  await stop();
  return report;
};

/** writes a new document and opens the dialog that submits it */
const writeNew = async () => {
  const stop = await start();
  await until('editor', () => editorText()?.isContentEditable);
  type(
    document.querySelector<HTMLInputElement>(
      'input[placeholder="请输入文档名称"]',
    )!,
    '新文档',
  );
  typeInEditor('写了很久的内容');
  await until('counted', () => document.body.innerText.includes('7 字'));
  return stop;
};
const openDialog = async () => {
  click(labelled('保存').find(el => el.tagName === 'BUTTON')!);
  await until('dialog', dialog);
  typeReason();
  await drawn();
};
const submitButton = () =>
  labelled('提交').find(el => el.tagName === 'BUTTON') as HTMLButtonElement;

/**
 * writes a new document and submits it; reports what the reader sees once
 * they were told this
 */
const submit = async (reply: Reply, told: string) => {
  const stop = await writeNew();
  // the login ran out for everything, not only for the submission
  if (reply.status === 401) replies['/share/v1/node/list'] = reply;
  await openDialog();
  replies['/share/pro/v1/contribute/submit'] = reply;
  click(submitButton());
  await toldThat(told);
  await drawn();
  const report = {
    page: pageText(),
    content: editorText()?.innerText,
    dialog: !!dialog(),
  };
  await stop();
  return report;
};

const nothing = () => {};
/**
 * changes an existing document, saves it with the button or with the keys
 * and submits it; reports what the reader saw and what was sent
 */
const change = async (
  type: 'md' | 'html',
  original: string,
  edit: () => void,
  save: 'button' | 'keys',
) => {
  const stop = await start(
    {
      '/share/v1/node/detail': {
        body: {
          code: 0,
          success: true,
          data: {
            id: 'r1',
            name: '文档',
            type: 2,
            content: original,
            meta: { content_type: type },
          },
        },
      },
      '/share/pro/v1/contribute/submit': {
        body: { code: -1, message: '先不关闭页面' },
      },
    },
    'n1',
  );
  submitted = {};
  let preview = '';
  const failed = (e: ErrorEvent) => {
    preview = e.message;
    e.preventDefault();
  };
  window.addEventListener('error', failed);
  await until('editor', () =>
    type === 'md' ? ace() : editorText()?.isContentEditable,
  );
  // the preview is replaced last, after the page has the new text
  let previewed = type === 'html' || edit === nothing;
  const { editor } = editorText() as unknown as { editor: Editor };
  editor.on('transaction', ({ transaction }) => {
    if (transaction.getMeta('preventUpdate') !== undefined) previewed = true;
  });
  edit();
  await until('the edit', () => preview || previewed);
  await drawn();
  if (save === 'button') {
    click(labelled('保存').find(el => el.tagName === 'BUTTON')!);
  } else {
    (document.activeElement || document.body).dispatchEvent(
      new KeyboardEvent('keydown', {
        key: 's',
        ctrlKey: true,
        bubbles: true,
        cancelable: true,
      }),
    );
  }
  await until('the question or a refusal', () => dialog() || refusals.length);
  await drawn();
  const asked = !!dialog();
  if (asked) {
    typeReason();
    await drawn();
    click(submitButton());
    await toldThat('先不关闭页面');
  }
  window.removeEventListener('error', failed);
  const report = {
    preview,
    asked,
    sent: submitted.content,
    kept: type === 'md' ? ace()?.getValue() : editorText()?.innerText,
    page: pageText(),
  };
  await stop();
  return report;
};

/** the Markdown editor alone; its user hands the text back late */
const typing = async () => {
  const long = Array.from(
    { length: 100 },
    (_, i) => `## 第 ${i} 节\n\n- 一段 **说明** 文字\n- [链接](/n/${i})\n`,
  ).join('\n');
  const added = '正常速度打字一个都不能丢'.repeat(2);
  let replace: (text: string) => void = () => {};
  const reported: string[] = [];
  const Page = () => {
    const [value, setValue] = useState(long);
    const { editor } = useTiptap({
      editable: false,
      contentType: 'markdown',
      content: long,
    });
    replace = setValue;
    if (!editor) return null;
    return (
      <EditorMarkdown
        editor={editor}
        value={value}
        onAceChange={text => {
          reported.push(text);
          setTimeout(() => setValue(text), 30);
        }}
        height='300px'
        defaultDisplayMode='split'
      />
    );
  };
  const stop = await show(<Page />);
  const last = () => editorText()?.innerText.trim().split('\n').pop();
  // links are drawn after the text around them
  await until('text box and preview', () => ace() && last() === '链接');
  const box = ace()!;
  const before = last();
  box.navigateFileEnd();
  // the preview is worked out 0.3 s after the last key; a slow computer may
  // take that long from one key to the next
  let shown = before;
  let previewWhileTyping = before;
  for (const c of added) {
    const at = performance.now();
    box.insert(c);
    if (last() !== shown) previewWhileTyping = shown = last();
    await wait(20);
    if (last() !== shown) {
      shown = last();
      if (performance.now() - at < 300) previewWhileTyping = shown;
    }
  }
  const typed = box.getValue();
  await until('preview', () => last()?.endsWith(added));
  await drawn();
  const report = {
    expected: long + added,
    typed,
    kept: box.getValue(),
    reported: reported.pop(),
    before,
    previewWhileTyping,
    previewAfter: last(),
    replaced: '',
    asked: false,
  };
  // another document text from outside is taken over, and is not an edit
  reported.length = 0;
  replace('# 换成别的内容\n');
  await until('replaced', () => box.getValue() !== long + added);
  await drawn();
  report.replaced = box.getValue();
  report.asked = reported.length > 0;
  await stop();
  return report;
};

/** opens an existing item of the catalog: the editor, or why there is none */
const open = async (data: Record<string, unknown>) => {
  const stop = await start(
    {
      '/share/v1/node/detail': { body: { code: 0, success: true, data } },
    },
    'n1',
  );
  await until(
    'the editor or a notice',
    () =>
      editorText()?.isContentEditable ||
      document.body.innerText.includes('文件夹'),
  );
  await drawn();
  const report = {
    page: document.body.innerText,
    editor: !!editorText()?.isContentEditable,
  };
  await stop();
  return report;
};

/**
 * The answer to the first submission is lost, and the reader clicks again;
 * then twice at once, where the second captcha takes longer than the whole
 * first submission.
 */
const once = async () => {
  // the page closes itself 3 seconds after a success: not before it was read
  const { setTimeout } = window;
  window.setTimeout = ((run: () => void, ms?: number) =>
    ms === 3000 ? 0 : setTimeout(run, ms)) as typeof window.setTimeout;
  await writeNew();
  await openDialog();
  lost = 1;
  replies['/share/pro/v1/contribute/submit'] = {
    body: { code: 0, success: true, data: { id: 'c1' } },
  };
  click(submitButton());
  await toldThat('网络中断');
  await until('button', () => submitButton() && !submitButton().disabled);
  const afterLoss = { page: pageText(), dialog: !!dialog() };
  captcha.takes = [0, 400];
  const button = submitButton();
  click(button);
  click(button);
  await toldThat('提交成功');
  await wait(800); // no second one follows
  return { afterLoss, sent, solved: captcha.solved };
};

/** what the site shows where nobody can contribute */
const closed = async (settings: object) => {
  const open = kbDetail.settings;
  kbDetail.settings = {
    ...settings,
    contribute_settings: { is_enable: false },
  } as KBDetail['settings'];
  requests = [];
  route.params = { id: ['n1'] };
  let stop = await show(<DocEditor />);
  await until('a notice', () => document.body.innerText.trim());
  const report = {
    page: document.body.innerText,
    editor: !!editorText(),
    requests,
    offered: true,
  };
  await stop();
  stop = await show(<DocFab nodeType={2} />);
  await wait(300); // no button comes
  report.offered = !!document.querySelector(
    '[aria-label="创建文档"], [aria-label="编辑文档"]',
  );
  await stop();
  kbDetail.settings = open;
  return report;
};
const buttons = async (nodeType: number) => {
  route.params = { id: ['n1'] };
  const stop = await show(<DocFab nodeType={nodeType} />);
  await until('button', () =>
    document.querySelector('[aria-label="创建文档"]'),
  );
  const edit = !!document.querySelector('[aria-label="编辑文档"]');
  await stop();
  return edit;
};

// written in ways an export from the preview would change
const ORIGINAL = '标题\n===\n\n* 甲\n* 乙\n';
const WRITTEN = ORIGINAL + '\n__粗__ 和 *斜*  \n\n\n+ 丙\n';
// the preview cannot read this at all (quotes nested too deep)
const UNREADABLE = WRITTEN + '\n' + '> '.repeat(9900) + '甲\n说明\n';
const write = (text: string) => () => ace()!.setValue(text);
// what a contribution can only keep, not add
const CHART = '```mermaid\ngraph TD\nA-->B\n```\n';
const PICTURE = '![图](https://pic.example/x.png)\n';
const FORMULA = '$$\n\\frac{a}{b}\n$$\n';

const chartChange = write(CHART.replace('B', 'C'));
const formulaAdded = write(ORIGINAL + '\n价格 $5 到 $10\n');
const tooWide = write(
  `${ORIGINAL}\n<table><tr><td colspan="99999">x</td></tr></table>\n`,
);
const moved = write(FORMULA + PICTURE + '\n改过\n\n' + CHART);
const REFUSED = { body: { code: -1, message: '提交过于频繁' } };
const EXPIRED = { status: 401, body: { code: 401, message: 'Unauthorized' } };

const cases: Record<string, () => unknown> = {
  'written.original': () => ORIGINAL,
  'written.text': () => WRITTEN,
  'written.unreadable': () => UNREADABLE,
  'written.keys': () => change('md', ORIGINAL, write(WRITTEN), 'keys'),
  'written.button': () => change('md', ORIGINAL, write(WRITTEN), 'button'),
  'written.unreadableKeys': () =>
    change('md', ORIGINAL, write(UNREADABLE), 'keys'),
  'written.untouched': () => change('md', ORIGINAL, nothing, 'keys'),
  'written.cleared': () => change('md', ORIGINAL, write(''), 'keys'),
  'written.html': () =>
    change('html', '<p>原文</p>', () => typeInEditor('改过'), 'keys'),
  'added.chart': () => change('md', ORIGINAL, write(ORIGINAL + CHART), 'keys'),
  'added.chartChanged': () => change('md', CHART, chartChange, 'button'),
  'added.formula': () => change('md', ORIGINAL, formulaAdded, 'keys'),
  'added.picture': () =>
    change('md', ORIGINAL, write(ORIGINAL + PICTURE), 'button'),
  'added.tooMuch': () => change('md', ORIGINAL, tooWide, 'button'),
  'added.kept': () => change('md', CHART + PICTURE + FORMULA, moved, 'keys'),
  typing,
  menus,
  markdown,
  expired: () => submit(EXPIRED, '登录已过期'),
  refused: () => submit(REFUSED, '提交过于频繁'),
  once,
  newPage: async () => {
    const stop = await start();
    await until('editor', () => editorText()?.isContentEditable);
    const seen = [...requests];
    await stop();
    return seen;
  },
  folder: () => open({ id: 'r1', name: '目录', type: 1, list: [] }),
  document: () =>
    open({
      id: 'r1',
      name: '文档',
      type: 2,
      content: '<p>原文</p>',
      meta: { content_type: 'html' },
    }),
  noLogin: () => closed({ contribute_needs_login: true }),
  switchedOff: () => closed({}),
  'editButton.folder': () => buttons(1),
  'editButton.document': () => buttons(2),
};

const page = window as unknown as { cases: string[]; result: unknown };
page.result = (async () => {
  const seen: Record<string, unknown> = {};
  for (const name of page.cases) seen[name] = await cases[name]();
  return seen;
})();
