// Page for tests/write-retry.test.mjs: submitting again after the answer to
// the first try was lost, where a page makes up part of what it sends or
// sends several requests for one click.
import CreateWikiModal from '@/components/CreateWikiModal';
import MemberAdd from '@/components/System/component/MemberAdd';
import { ListDataItem } from '@/pages/document/component/AddDocByType';
import BatchActionBar from '@/pages/document/component/AddDocByType/ListRender/Action';
import { useGlobalQueue } from '@/pages/document/component/AddDocByType/hooks/useGlobalQueue';
import { ConstsCrawlerSource, ConstsUserRole } from '@/request/types';
import store from '@/store';
import { setKbC, setKbId, setKbList, setUser } from '@/store/slices/config';
import { theme } from '@/themes';
import { ThemeProvider } from '@ctzhian/ui';
import { ReactNode, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { Provider } from 'react-redux';
import { MemoryRouter } from 'react-router-dom';
import {
  answer,
  answerReads,
  changes,
  forget,
  keys,
  lose,
  sleep,
  startBackend,
  succeed,
  type,
} from './fake-backend';

startBackend();
answerReads(path =>
  path.endsWith('/node/list/group/nav') ? [{ nav_id: 'nav', list: [] }] : [],
);

const draw = async (page: ReactNode) => {
  const el = document.body.appendChild(document.createElement('div'));
  const root = createRoot(el);
  root.render(
    <MemoryRouter initialEntries={['/']}>
      <Provider store={store}>
        <ThemeProvider theme={theme} defaultMode='light' storageManager={null}>
          {page}
        </ThemeProvider>
      </Provider>
    </MemoryRouter>,
  );
  await sleep(400);
  return async () => {
    root.unmount();
    el.remove();
    await sleep(50);
  };
};

const dialog = () =>
  [...document.querySelectorAll<HTMLElement>('[role=dialog]')].at(-1)!;
const field = () => dialog().querySelector<HTMLInputElement>('input')!;
const button = (text: string) =>
  [...document.querySelectorAll('button')].find(b => b.textContent === text)!;
const click = async (text: string) => {
  button(text).click();
  await sleep(150);
};
/** what was sent since the last time */
const sent = () => {
  const list = changes.map((c, i) => ({ ...c, key: keys[i] }));
  forget();
  return list;
};

let rows: ListDataItem[] = [];
const Import = () => {
  const queue = useGlobalQueue();
  const [data, setData] = useState<ListDataItem[]>([
    {
      uuid: '1',
      id: 'folder',
      title: '目录',
      file: false,
      folderReq: true,
      status: 'parsed',
    },
    {
      uuid: '2',
      id: 'doc',
      platform_id: 'platform',
      parent_id: 'folder',
      title: '文档',
      file: true,
      status: 'parsed',
    },
  ]);
  const [checked, setChecked] = useState<string[]>([]);
  rows = data;
  return (
    <BatchActionBar
      loading={false}
      data={data}
      setData={setData}
      checked={checked}
      setChecked={setChecked}
      type={ConstsCrawlerSource.CrawlerSourceNotion}
      isSupportSelect={false}
      parent_id={null}
      queue={queue}
    />
  );
};

(window as unknown as Record<string, unknown>).writeRetry = (async () => {
  store.dispatch(setKbId('kb'));
  store.dispatch(setKbList([{ id: 'kb', name: '知识库' }]));
  store.dispatch(setUser({ id: 'me', role: ConstsUserRole.UserRoleAdmin }));
  const out: Record<string, unknown> = {};

  // a new member: the password is made up when submitting
  let close = await draw(<MemberAdd refresh={() => {}} />);
  await click('添加新管理员');
  await sleep(300);
  await type(field(), 'member-1');
  await click('确认');
  await lose();
  await click('确认');
  await succeed({ id: 'new' });
  await sleep(300);
  out.member = { tries: sent(), shown: dialog().textContent };
  await click('关闭');
  await sleep(300);
  await click('添加新管理员');
  await sleep(300);
  await type(field(), 'member-1');
  await click('确认');
  out.nextMember = sent();
  await succeed({ id: 'new-2' });
  await close();

  // the steps of a new knowledge base
  store.dispatch(setKbC(true));
  close = await draw(<CreateWikiModal />);
  await type(field(), '新知识库');
  await click('下一步');
  await succeed({ id: 'kb' });
  sent();
  // sample documents: one answer is lost, the others arrive
  await click('下一步');
  const documents = sent();
  await lose();
  await succeed({ id: 'node' });
  await click('下一步');
  out.documents = { first: documents, again: sent() };
  await succeed({ id: 'node' });
  // release: its version number is made up when submitting
  await click('下一步');
  await lose();
  const step = dialog().textContent;
  await click('下一步');
  out.release = { tries: sent(), stays: dialog().textContent === step };
  // refused: goes on, as it can be repeated on the release page
  await answer(200, { success: false, message: '不行' });
  out.releaseRefused = { goesOn: dialog().textContent !== step };
  await close();
  store.dispatch(setKbC(false));

  // batch import: a folder and a document in it
  close = await draw(<Import />);
  sent();
  await click('批量导入');
  await lose();
  const lostFolder = { sent: sent(), rows };
  await click('批量导入');
  await succeed({ id: 'new-folder' });
  await succeed({ task_id: 'task' }); // the export
  await succeed({ list: [{ status: 'completed', content: '正文' }] });
  const second = sent();
  await lose();
  const lostDocument = { sent: second, rows };
  await click('批量导入');
  const third = sent();
  await succeed({ id: 'new-doc' });
  out.batch = { lostFolder, lostDocument, third, rows };
  await close();
  return out;
})();
