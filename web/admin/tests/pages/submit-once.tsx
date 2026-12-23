// Page for tests/submit-once.test.mjs: the dialogs of the admin site that
// create something, with a server that answers only when told to.
import CreateWikiModal from '@/components/CreateWikiModal';
import MemberAdd from '@/components/System/component/MemberAdd';
import RagErrorReStart from '@/pages/document/component/RagErrorReStart';
import BatchActionBar from '@/pages/document/component/AddDocByType/ListRender/Action';
import { ListDataItem } from '@/pages/document/component/AddDocByType';
import { useGlobalQueue } from '@/pages/document/component/AddDocByType/hooks/useGlobalQueue';
import NavEditModal from '@/pages/document/layout/DocPageNavs/NavEditModal';
import McpKeys from '@/pages/mcpKeys';
import VersionPublish from '@/pages/release/components/VersionPublish';
import AddRole from '@/pages/setting/component/AddRole';
import UserGroupModal from '@/pages/setting/component/UserGroupModal';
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
  answerReads,
  changes,
  fail,
  forget,
  sleep,
  startBackend,
  succeed,
  type,
} from './fake-backend';

startBackend();
const node = { id: 'doc', name: '文档', type: 2, nav_id: 'nav' };
let wecom = false;
answerReads(path => {
  if (path.endsWith('/wecom/config')) return { admin_enabled: wecom };
  if (path.endsWith('/wecom/directory'))
    return {
      departments: [{ id: 1, name: '全部成员', parent_id: 0, member_count: 1 }],
      member_count: 1,
    };
  if (path.endsWith('/wecom/directory/members'))
    return { members: [{ wecom_userid: 'u1', name: '成员甲' }], matched: 1 };
  if (path.endsWith('/user/list'))
    return { users: [{ id: 'u1', account: 'account-1' }] };
  if (path.endsWith('/knowledge_base/detail'))
    return { id: 'kb', perm: 'full_control' };
  if (path.endsWith('/node/list/group/nav'))
    return [{ nav_id: 'nav', nav_name: '目录', list: [node] }];
  return [];
});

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

/** a dialog the way its page uses it: closed by itself, reopened by a click */
const Opened = ({
  children,
}: {
  children: (open: boolean, close: () => void) => ReactNode;
}) => {
  const [open, setOpen] = useState(true);
  return children(open, () => setOpen(false));
};

const dialog = () =>
  [...document.querySelectorAll<HTMLElement>('[role=dialog]')].at(-1);
const field = (selector = 'input[type=text]') =>
  dialog()!.querySelector<HTMLInputElement>(selector)!;
const ok = () =>
  dialog()?.querySelector<HTMLButtonElement>('.MuiButton-contained');
const button = (text: string) =>
  [...document.querySelectorAll('button')].find(b => b.textContent === text)!;
const look = () => ({
  open: !!dialog(),
  ok: !!ok() && !ok()!.disabled,
  sent: changes.map(c => `${c.method} ${c.path}`),
});

/**
 * Submits over and over while the server does not answer, tries to leave,
 * gets an error, and submits again.
 */
const use = async (reply: unknown = {}) => {
  forget();
  // the second one in the same tick, before anything is drawn again
  ok()!.click();
  ok()!.click();
  await sleep(100);
  // Enter clicks the button that has the focus
  ok()?.click();
  await sleep(100);
  // closed and opened again, it could be submitted once more
  [...(dialog()?.querySelectorAll('button') || [])]
    .filter(b => /^(取消|Cancel)$/.test(b.textContent || ''))
    .forEach(b => b.click());
  dialog()?.querySelector<HTMLElement>('h2 button')?.click();
  dialog()?.dispatchEvent(
    new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }),
  );
  await sleep(400);
  const slow = look();
  await fail();
  const afterError = look();
  ok()?.click();
  await sleep(100);
  const again = look();
  await succeed(reply);
  await sleep(300);
  return { slow, afterError, again, done: look() };
};

const Import = () => {
  const queue = useGlobalQueue();
  const [data, setData] = useState<ListDataItem[]>(
    ['目录一', '目录二'].map(title => ({
      uuid: title,
      id: title,
      title,
      file: false,
      folderReq: true,
      status: 'parsed',
    })),
  );
  const [checked, setChecked] = useState<string[]>([]);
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

(window as unknown as Record<string, unknown>).submitOnce = (async () => {
  store.dispatch(setKbId('kb'));
  store.dispatch(setKbList([{ id: 'kb', name: '知识库' }]));
  store.dispatch(setUser({ id: 'me', role: ConstsUserRole.UserRoleAdmin }));
  const out: Record<string, unknown> = {};

  for (const [name, nav] of [
    ['addNav', null],
    ['renameNav', { id: 'nav', name: '旧名字' }],
  ] as const) {
    const close = await draw(
      <Opened>
        {(open, hide) => (
          <NavEditModal
            open={open}
            onClose={hide}
            onSuccess={hide}
            nav={nav}
            kb_id='kb'
          />
        )}
      </Opened>,
    );
    await type(field(), '同名目录');
    out[name] = await use();
    await close();
  }

  let close = await draw(
    <Opened>
      {(open, hide) => (
        <UserGroupModal
          open={open}
          onCancel={hide}
          onOk={hide}
          userList={[]}
          type='add'
        />
      )}
    </Opened>,
  );
  await type(field(), '用户组');
  out.userGroup = await use();
  await close();

  close = await draw(<MemberAdd refresh={() => {}} userLen={1} />);
  button('添加新管理员').click();
  await sleep(300);
  await type(field(), 'new-member');
  out.member = await use({ id: 'new' });
  out.memberPassword = dialog()?.textContent?.includes('新用户创建成功');
  await close();

  close = await draw(<McpKeys />);
  button('创建密钥').click();
  await sleep(300);
  await type(field(), 'key');
  out.mcpKey = await use({ token: 'pwmcp_x', permission: 'doc_manage' });
  out.mcpKeyShown = dialog()?.textContent?.includes('密钥已创建');
  await close();

  const invite = (
    <Opened>
      {(open, hide) => (
        <AddRole open={open} onCancel={hide} onOk={hide} selectedIds={[]} />
      )}
    </Opened>
  );
  close = await draw(invite);
  field('input[type=radio]').click();
  await sleep(50);
  out.inviteAccount = await use();
  await close();
  wecom = true;
  close = await draw(invite);
  dialog()!.querySelector<HTMLElement>('[title=全部成员]')!.click();
  await sleep(200);
  dialog()!
    .querySelector<HTMLElement>('[data-testid=wecom-member-u1]')!
    .click();
  await sleep(50);
  out.inviteWecom = await use({ results: [{ success: true }] });
  await close();

  close = await draw(
    <Opened>
      {(open, hide) => (
        <VersionPublish open={open} onClose={hide} refresh={() => {}} />
      )}
    </Opened>,
  );
  out.publish = await use();
  await close();

  close = await draw(
    <Opened>
      {(open, hide) => (
        <RagErrorReStart open={open} onClose={hide} refresh={() => {}} />
      )}
    </Opened>,
  );
  out.restudy = await use();
  await close();

  // the second step: which addresses the new knowledge base listens on
  store.dispatch(setKbC(true));
  close = await draw(<CreateWikiModal />);
  await type(field(), '新知识库');
  out.wiki = await use({ id: 'kb' });
  out.wikiNextStep = dialog()?.textContent?.includes('导入样例文档');
  await close();
  store.dispatch(setKbC(false));

  close = await draw(<Import />);
  forget();
  button('批量导入').click();
  button('批量导入').click();
  await sleep(100);
  button('批量导入').click();
  await sleep(100);
  // the folders are created one after another
  for (let i = 0; i < 6; i++) await succeed({ id: `new-${i}` });
  out.imported = changes.map(c => (c.body as { name: string }).name);
  await close();
  return out;
})();
