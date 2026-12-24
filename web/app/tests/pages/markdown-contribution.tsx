// Page for tests/markdown-contribution.test.mjs: the contribution editor
// (views/editor) with a Markdown document. Its data, the route, the captcha
// and the submission are the stand-ins below (see the test file).
import { ThemeProvider } from '@ctzhian/ui';
import { createTheme } from '@mui/material';
import { createRoot } from 'react-dom/client';

const DOC = {
  id: 'doc',
  name: '文档',
  type: 2,
  content: '# 原文\n',
  meta: { content_type: 'md' },
};
let submitted: { content: string }[] = [];

const params = { id: [DOC.id] };
export const useParams = () => params;
export const useSearchParams = () => new URLSearchParams();
export const redirect = () => {};
export const useBasePath = () => '';
const store = {
  kbDetail: { settings: { contribute_settings: { is_enable: true } } },
};
export const useStore = () => store;
export const getShareV1NodeDetail = () => Promise.resolve({ ...DOC });
export const getShareV1NodeList = () => Promise.resolve([]);
export class Cap {
  solve = () => Promise.resolve({ token: 'token' });
}
export const postContributeSubmit = (body: { content: string }) => {
  submitted.push(body);
  return new Promise(() => {}); // the window would be closed after it
};

const sleep = (ms: number) => new Promise(r => setTimeout(r, ms));
const until = async <T,>(what: string, find: () => T) => {
  for (const end = Date.now() + 15000; Date.now() < end; await sleep(20)) {
    const found = find();
    if (found) return found;
  }
  throw new Error(`waited for ${what}`);
};
type Ace = {
  getValue(): string;
  selectAll(): void;
  navigateFileEnd(): void;
  execCommand(command: string, args?: string): void;
};
const ace = () =>
  document.querySelector<HTMLElement & { env: { editor: Ace } }>('.ace_editor')
    ?.env.editor;
const button = (text: string) =>
  [...document.querySelectorAll('button')].find(
    b => b.textContent?.trim() === text,
  );

/** opens the document, edits it, saves at once and submits what is saved */
const run = async (edit: (editor: Ace) => Promise<void> | void) => {
  // the components import the stand-ins from this file
  const { default: DocEditor } = await import('@/views/editor');
  const el = document.body.appendChild(document.createElement('div'));
  const root = createRoot(el);
  root.render(
    <ThemeProvider theme={createTheme()}>
      <DocEditor />
    </ThemeProvider>,
  );
  const editor = (await until('the editor', ace))!;
  await sleep(300);
  submitted = [];
  await edit(editor);
  document.dispatchEvent(
    new KeyboardEvent('keydown', { key: 's', ctrlKey: true, bubbles: true }),
  );
  await sleep(600);
  const result = {
    text: editor.getValue(),
    refused: document.body.innerText.includes('请先输入文档内容'),
    submitted: undefined as string | undefined,
  };
  if (button('提交')) {
    const reason = document.querySelector<HTMLTextAreaElement>(
      '[role=dialog] textarea:not([readonly])',
    )!;
    reason.focus();
    document.execCommand('insertText', false, '更新');
    await sleep(100);
    button('提交')!.click();
    await until('the submission', () => submitted.length);
    result.submitted = submitted[0].content;
  }
  root.unmount();
  el.remove();
  await sleep(300);
  return result;
};

(
  window as unknown as { markdownContribution: Promise<unknown> }
).markdownContribution = (async () => ({
  typed: await run(async editor => {
    editor.navigateFileEnd();
    for (const letter of 'typed  text') {
      editor.execCommand('insertstring', letter);
      await sleep(30);
    }
  }),
  cleared: await run(async editor => {
    editor.selectAll();
    editor.execCommand('del');
    await sleep(100);
  }),
}))();
