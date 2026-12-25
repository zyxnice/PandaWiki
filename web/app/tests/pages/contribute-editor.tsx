// Page for tests/contribute-editor.test.mjs: the real contribution editor
// and the button that opens it, against a fake backend. Reports what the
// menus offer, what was sent, and what the reader is told.
import type { KBDetail } from '@/assets/type';
import DocFab from '@/components/docFab';
import { StoreContext } from '@/provider';
import { ThemeStoreProvider } from '@/provider/themeStore';
import DocEditor from '@/views/editor';
import { EditorMarkdown, useTiptap } from '@ctzhian/tiptap';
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
const until = async (what: string, done: () => unknown) => {
  for (let i = 0; i < 200; i++) {
    const value = done();
    if (value) return value;
    await wait(50);
  }
  throw new Error(
    `timeout: ${what}; errors: ${errors}; page: ${document.body.innerText}`,
  );
};

type Reply = { status?: number; body: unknown };
let replies: Record<string, Reply> = {};
let requests: string[] = [];
let submitted: { content?: string; content_type?: string } = {};
/** submissions in this case: their Idempotency-Key and captcha */
let sent: { key: string | null; captcha: string }[] = [];
/** the backend of this case never answers so many submissions */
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
    // messages stay for a few seconds: not into the next case
    await until('messages gone', () => !document.body.innerText.trim());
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
  sent = [];
  captcha.solved = 0;
  return show(<DocEditor />);
};

/** a click right after the page appears may come too early on a slow computer */
const openMenu = async (button: Element) => {
  for (let i = 0; i < 5 && !popovers().includes('表格'); i++) {
    click(button);
    for (let j = 0; j < 60 && !popovers().includes('表格'); j++) await wait(50);
  }
  await until('insert menu', () => popovers().includes('表格'));
};

/** a new document: what can be inserted, from every place that offers it */
const menus = async () => {
  const stop = await start();
  await until('editor', () => editorText()?.isContentEditable);
  const buttons = labelled('插入').filter(el => el.tagName === 'BUTTON');
  await openMenu(buttons[0]);
  const insert = popovers();
  click(document.querySelector('.MuiBackdrop-root')!);
  await until('menu closed', () => !popovers().includes('表格'));

  const emptyHint = hints();
  editorText()!.focus();
  document.execCommand('insertParagraph');
  await wait(200);
  const lineHint = hints();

  typeInEditor('/');
  await wait(600);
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
  await wait(300);
  const report = {
    insertButtons: buttons.length,
    insert,
    slash,
    emptyHint,
    lineHint,
    html: editorText()!.innerHTML,
    page: document.body.innerText,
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
  const insertButton = (await until('toolbar', () =>
    labelled('插入').find(el => el.tagName === 'BUTTON'),
  )) as Element;
  await openMenu(insertButton);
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
  await until('names', () => popovers().includes('链接'));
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
  await wait(200);
  return stop;
};
const openDialog = async () => {
  click(labelled('保存').find(el => el.tagName === 'BUTTON')!);
  await until('dialog', dialog);
  typeReason();
  await wait(200);
};
const submitButton = () =>
  labelled('提交').find(el => el.tagName === 'BUTTON') as HTMLButtonElement;

/** writes a new document and submits it; reports what the reader sees */
const submit = async (reply: Reply) => {
  const stop = await writeNew();
  // the login ran out for everything, not only for the submission
  if (reply.status === 401) replies['/share/v1/node/list'] = reply;
  await openDialog();
  replies['/share/pro/v1/contribute/submit'] = reply;
  click(submitButton());
  await until('request', () => requests.some(r => r.includes('submit')));
  await wait(500);
  const report = {
    page: document.body.innerText,
    content: editorText()?.innerText,
    dialog: !!dialog(),
  };
  await stop();
  return report;
};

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
  await wait(300);
  edit();
  await wait(300);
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
  await wait(300);
  const asked = !!dialog();
  if (asked) {
    typeReason();
    await wait(200);
    click(labelled('提交').find(el => el.tagName === 'BUTTON')!);
    await until('request', () => requests.some(r => r.includes('submit')));
    await wait(300);
  }
  window.removeEventListener('error', failed);
  const report = {
    preview,
    asked,
    sent: submitted.content,
    kept: type === 'md' ? ace()?.getValue() : editorText()?.innerText,
    page: document.body.innerText,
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
  await until('text box', ace);
  await wait(300);
  const box = ace()!;
  const last = () => editorText()!.innerText.trim().split('\n').pop();
  const before = last();
  box.navigateFileEnd();
  let previewWhileTyping = before;
  for (const c of added) {
    box.insert(c);
    await wait(20);
    if (last() !== before) previewWhileTyping = last();
  }
  const typed = box.getValue();
  await until('preview', () => last() !== before);
  await wait(200);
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
  await wait(200);
  report.replaced = box.getValue();
  report.asked = reported.length > 0;
  await stop();
  return report;
};

/** opens the editor for an existing item of the catalog */
const open = async (data: Record<string, unknown>) => {
  const stop = await start(
    {
      '/share/v1/node/detail': { body: { code: 0, success: true, data } },
    },
    'n1',
  );
  await until('detail', () => requests.some(r => r.includes('detail')));
  await wait(600);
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
 * first submission. The last case: the page closes itself 3 seconds after a
 * success.
 */
const once = async () => {
  await writeNew();
  await openDialog();
  lost = 1;
  replies['/share/pro/v1/contribute/submit'] = {
    body: { code: 0, success: true, data: { id: 'c1' } },
  };
  click(submitButton());
  await until('lost', () => document.body.innerText.includes('网络中断'));
  await until('button', () => submitButton() && !submitButton().disabled);
  const afterLoss = { page: document.body.innerText, dialog: !!dialog() };
  captcha.takes = [0, 400];
  const button = submitButton();
  click(button);
  click(button);
  await until('done', () => document.body.innerText.includes('提交成功'));
  await wait(800);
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
  await wait(300);
  const report = {
    page: document.body.innerText,
    editor: !!editorText(),
    requests,
    offered: true,
  };
  await stop();
  stop = await show(<DocFab nodeType={2} />);
  await wait(300);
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
const UNREADABLE = WRITTEN + '\n' + '> '.repeat(10000) + '甲\n说明\n';
const write = (text: string) => () => ace()!.setValue(text);
// what a contribution can only keep, not add
const CHART = '```mermaid\ngraph TD\nA-->B\n```\n';
const PICTURE = '![图](https://pic.example/x.png)\n';
const FORMULA = '$$\n\\frac{a}{b}\n$$\n';

(window as unknown as { result: unknown }).result = (async () => ({
  written: {
    original: ORIGINAL,
    text: WRITTEN,
    unreadable: UNREADABLE,
    keys: await change('md', ORIGINAL, write(WRITTEN), 'keys'),
    button: await change('md', ORIGINAL, write(WRITTEN), 'button'),
    unreadableKeys: await change('md', ORIGINAL, write(UNREADABLE), 'keys'),
    untouched: await change('md', ORIGINAL, () => {}, 'keys'),
    cleared: await change('md', ORIGINAL, write(''), 'keys'),
    html: await change(
      'html',
      '<p>原文</p>',
      () => typeInEditor('改过'),
      'keys',
    ),
  },
  added: {
    chart: await change('md', ORIGINAL, write(ORIGINAL + CHART), 'keys'),
    chartChanged: await change(
      'md',
      CHART,
      write(CHART.replace('B', 'C')),
      'button',
    ),
    formula: await change(
      'md',
      ORIGINAL,
      write(ORIGINAL + '\n价格 $5 到 $10\n'),
      'keys',
    ),
    picture: await change('md', ORIGINAL, write(ORIGINAL + PICTURE), 'button'),
    tooMuch: await change(
      'md',
      ORIGINAL,
      write(
        `${ORIGINAL}\n<table><tr><td colspan="99999">x</td></tr></table>\n`,
      ),
      'button',
    ),
    kept: await change(
      'md',
      CHART + PICTURE + FORMULA,
      write(FORMULA + PICTURE + '\n改过\n\n' + CHART),
      'keys',
    ),
  },
  typing: await typing(),
  menus: await menus(),
  markdown: await markdown(),
  expired: await submit({
    status: 401,
    body: { code: 401, message: 'Unauthorized' },
  }),
  refused: await submit({ body: { code: -1, message: '提交过于频繁' } }),
  newPage: await (async () => {
    const stop = await start();
    await until('editor', () => editorText()?.isContentEditable);
    const seen = [...requests];
    await stop();
    return seen;
  })(),
  folder: await open({ id: 'r1', name: '目录', type: 1, list: [] }),
  document: await open({
    id: 'r1',
    name: '文档',
    type: 2,
    content: '<p>原文</p>',
    meta: { content_type: 'html' },
  }),
  noLogin: await closed({ contribute_needs_login: true }),
  switchedOff: await closed({}),
  editButton: { folder: await buttons(1), document: await buttons(2) },
  once: await once(),
}))();
