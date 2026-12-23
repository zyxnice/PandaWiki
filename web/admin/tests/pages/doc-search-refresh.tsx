// Page for tests/doc-create.test.mjs: the document page, searching, where a
// new document in one of the found folders gets no answer.
import DocPage from '@/pages/document/layout';
import { DomainNodeListItemResp } from '@/request/types';
import store from '@/store';
import { setKbId, setKbList } from '@/store/slices/config';
import { theme } from '@/themes';
import { ThemeProvider } from '@ctzhian/ui';
import { createRoot } from 'react-dom/client';
import { Provider } from 'react-redux';
import { MemoryRouter } from 'react-router-dom';
import {
  answer,
  answerReads,
  changes,
  sleep,
  startBackend,
  type,
} from './fake-backend';

startBackend();
const node = (id: string, name: string, type: 1 | 2, parent = '', status = 2) =>
  ({
    id,
    name,
    type,
    status,
    parent_id: parent,
    position: 1,
    updated_at: '2020-01-01T00:00:00Z',
  }) as DomainNodeListItemResp;
const nodes = [
  // so many that the folder at the end is out of sight
  ...Array.from({ length: 60 }, (_, i) => node(`d${i}`, `别的文档${i}`, 2)),
  node('top', '上级', 1),
  node('found', '找到的文件夹', 1, 'top'),
];
/** what the list was asked for, one search after another */
let asked: string[] = [];
answerReads((path, query) => {
  if (path.endsWith('/node/stats')) return {};
  if (!path.endsWith('/node/list/group/nav')) return [];
  const search = query.get('search') || '';
  asked.push(search);
  return [
    {
      nav_id: 'nav',
      nav_name: '栏目',
      list: nodes.filter(n => n.name!.includes(search)),
    },
  ];
});

const rowOf = (text: string) =>
  [...document.querySelectorAll('li')].find(li => li.innerText.includes(text));
const input = () =>
  document.querySelector<HTMLInputElement>(
    'input[placeholder="请输入文档名称"]',
  );
const button = (scope: ParentNode, text: string) =>
  [...scope.querySelectorAll('button')].find(b => b.textContent === text);
const press = async (e?: HTMLElement | null) => {
  e?.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
  e?.click();
  await sleep(300);
};
const look = () => ({
  search: [...document.querySelectorAll('input')].find(i =>
    i.closest('.MuiFormControl-root')?.textContent?.startsWith('搜索内容'),
  )?.value,
  row: input()?.value ?? null,
  // the label of the new row
  label: input()?.closest('li')?.innerText.includes('更新未发布')
    ? '更新未发布'
    : input()?.closest('li')?.innerText.includes('未发布')
      ? '未发布'
      : null,
  built: !!rowOf('没有回应的文件夹') && !input(),
});

(window as unknown as Record<string, unknown>).docSearchRefresh = (async () => {
  store.dispatch(setKbId('kb'));
  store.dispatch(setKbList([{ id: 'kb', name: '知识库' }]));
  const el = document.body.appendChild(document.createElement('div'));
  createRoot(el).render(
    <MemoryRouter initialEntries={['/?search=找到']}>
      <Provider store={store}>
        <ThemeProvider theme={theme} defaultMode='light' storageManager={null}>
          <DocPage />
        </ThemeProvider>
      </Provider>
    </MemoryRouter>,
  );
  await sleep(600);
  const out: Record<string, unknown> = {};
  const found = rowOf('找到的文件夹')!;
  await press([...found.querySelectorAll('button')].at(-1));
  await press(
    [...document.querySelectorAll<HTMLElement>('#cascader *')].find(
      e => e.children.length === 0 && e.textContent === '创建文件夹',
    ),
  );
  out.typing = look();
  await type(input()!, '没有回应的文件夹');
  await press(button(input()!.closest('li')!, '保存'));
  await answer(504, '<html>504 Gateway Time-out</html>');
  out.unknown = look();
  out.sent = changes.length;

  // it was created all the same, last in the list
  nodes.push(node('new', '没有回应的文件夹', 1, 'found', 0));
  asked = [];
  button(document, '刷新列表')!.click();
  await sleep(1500);
  out.refreshed = look();
  out.asked = asked;
  return out;
})();
