// Page for tests/submit-once.test.mjs: the dialogs of the admin site that
// create something, with a server that answers only when told to.
import CreateWikiModal from '@/components/CreateWikiModal';
import MemberAdd from '@/components/System/component/MemberAdd';
import RagErrorReStart from '@/pages/document/component/RagErrorReStart';
import DocAddByCustomText from '@/pages/document/component/DocAddByCustomText';
import BatchActionBar from '@/pages/document/component/AddDocByType/ListRender/Action';
import { ListDataItem } from '@/pages/document/component/AddDocByType';
import { useGlobalQueue } from '@/pages/document/component/AddDocByType/hooks/useGlobalQueue';
import DocPageNavs from '@/pages/document/layout/DocPageNavs';
import McpKeys from '@/pages/mcpKeys';
import VersionPublish from '@/pages/release/components/VersionPublish';
import AddRole from '@/pages/setting/component/AddRole';
import CardApiToken from '@/pages/setting/component/CardApiToken';
import CardRobotApi from '@/pages/setting/component/CardRobotApi';
import UserGroupModal from '@/pages/setting/component/UserGroupModal';
import {
  ConstsCrawlerSource,
  ConstsUserRole,
  V1NavListResp,
} from '@/request/types';
import store from '@/store';
import { setKbC, setKbId, setKbList, setUser } from '@/store/slices/config';
import { theme } from '@/themes';
import { Modal, ThemeProvider } from '@ctzhian/ui';
import {
  ButtonBase,
  Drawer,
  Menu,
  MenuItem,
  Modal as PlainModal,
} from '@mui/material';
import { ignoreEnterAfterDialog } from '@panda-wiki/ui/enterAfterDialog';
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
  if (path.endsWith('/app/detail')) return { id: 'app', settings: {} };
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
  [...document.querySelectorAll<HTMLElement>('button, [role=button]')].find(
    b => b.textContent === text,
  )!;
const look = () => ({
  open: !!dialog(),
  ok: !!ok() && !ok()!.disabled,
  sent: changes.map(c => `${c.method} ${c.path}`),
});

/**
 * Clicks the button from the moment the server answers until the dialog is
 * gone: it fades out for a moment after closing, with the button on it.
 * @returns the titles it had from before the answer on
 */
const clickWhileClosing = async (el: HTMLElement) => {
  const title = () =>
    el.closest('[role=dialog]')!.querySelector('h2')!.textContent!;
  const titles = new Set([title()]);
  // the answer has arrived but nothing is drawn yet
  for (let i = 0; i < 300; i++) {
    await null;
    el.click();
  }
  for (let i = 0; i < 30; i++) {
    await sleep(i < 10 ? 0 : 20);
    if (!el.isConnected) break;
    titles.add(title());
    el.click();
  }
  return [...titles];
};

/**
 * Submits over and over while the server does not answer, tries to leave,
 * gets an error, and submits again, also while the dialog closes.
 * @param closes false: it goes on to a next step, with the same button
 */
const use = async (reply: unknown = {}, closes = true) => {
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
  const el = ok()!;
  const saved = succeed(reply);
  const titles = closes ? await clickWhileClosing(el) : [];
  await saved;
  await sleep(300);
  return { slow, afterError, again, titles, done: look() };
};

/** what a browser does with a click of the mouse */
const mouse = (el: HTMLElement) => {
  el.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }));
  el.focus();
  el.click();
};
/**
 * and with a key: Enter clicks the button that has the focus, Space when it is
 * released (in Firefox also after a keydown that was cancelled)
 */
const press = (key: string, repeat = false) => {
  const el = document.activeElement as HTMLElement;
  const send = (type: string) =>
    el.dispatchEvent(
      new KeyboardEvent(type, { key, repeat, bubbles: true, cancelable: true }),
    );
  const down = send('keydown');
  const free = key === ' ' ? send('keyup') : key === 'Enter' && down;
  if (free && el instanceof HTMLButtonElement) el.click();
  return down;
};

/**
 * Adds a directory (or leaves the dialog) and presses Enter right after it,
 * as main.tsx sets it up.
 * @param leave what closes the dialog
 * @param then what is done after it closed
 */
const enterAfter = async (
  leave: () => Promise<unknown>,
  then: () => unknown,
) => {
  forget();
  const add = button('添加目录');
  mouse(add);
  await sleep(300);
  await type(field(), '目录');
  await leave();
  // closed: the focus is back where the dialog was opened
  const focus = document.activeElement === add;
  await then();
  await sleep(400);
  const result = {
    focus,
    open: !!dialog(),
    kept: document.activeElement === add,
    sent: changes.length,
  };
  if (dialog()) {
    press('Escape');
    await sleep(400);
  }
  await sleep(900);
  return result;
};
/** the server answers, up to the moment the dialog gives the focus back */
const answered = async () => {
  const add = button('添加目录');
  succeed();
  for (let i = 0; i < 100 && document.activeElement !== add; i++)
    await sleep(5);
};

/** the directories of the document page, with one to rename */
const Navs = () => {
  const [navs, setNavs] = useState<V1NavListResp[]>([
    { id: 'nav', name: '旧名字' },
  ]);
  return <DocPageNavs navList={navs} onNavListChange={setNavs} />;
};

/**
 * a dialog that is only drawn while it is open
 * @param opener what opens it instead of a button
 */
const Gone = ({ opener }: { opener?: 'item' | 'field' }) => {
  const [open, setOpen] = useState(false);
  return (
    <>
      {opener === 'item' ? (
        <ButtonBase component='div' onClick={() => setOpen(true)}>
          添加目录
        </ButtonBase>
      ) : opener === 'field' ? (
        <textarea onClick={() => setOpen(true)} />
      ) : (
        <button onClick={() => setOpen(true)}>添加目录</button>
      )}
      {open && (
        <Modal open onCancel={() => setOpen(false)} onOk={() => setOpen(false)}>
          <input type='text' autoFocus />
        </Modal>
      )}
    </>
  );
};

/** what else opens over the page and gives the focus back */
const Over = ({ kind }: { kind: 'modal' | 'drawer' | 'menu' }) => {
  const [from, setFrom] = useState<HTMLElement | null>(null);
  const [opened, setOpened] = useState(0);
  const props = { open: !!from, onClose: () => setFrom(null) };
  const close = <button onClick={props.onClose}>关闭</button>;
  return (
    <>
      <button
        onClick={e => {
          setFrom(e.currentTarget);
          setOpened(opened + 1);
        }}
      >
        打开
      </button>
      <span className='opened'>{opened}</span>
      {kind === 'modal' ? (
        <PlainModal {...props}>
          <div>{close}</div>
        </PlainModal>
      ) : kind === 'drawer' ? (
        <Drawer {...props}>{close}</Drawer>
      ) : (
        <Menu {...props} anchorEl={from}>
          <MenuItem onClick={props.onClose}>关闭</MenuItem>
        </Menu>
      )}
    </>
  );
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

  let close = await draw(<Navs />);
  button('添加目录').click();
  await sleep(300);
  await type(field(), '同名目录');
  out.addNav = await use();
  await close();

  close = await draw(<Navs />);
  document.querySelector<HTMLElement>('.nav-name + * button')!.click();
  await sleep(300);
  [...document.querySelectorAll<HTMLElement>('div')]
    .filter(el => el.textContent === '修改目录')
    .at(-1)!
    .click();
  await sleep(300);
  await type(field(), '新名字');
  out.renameNav = await use();
  await close();

  close = await draw(
    <Opened>
      {(open, hide) => (
        <DocAddByCustomText open={open} onClose={hide} type={1} />
      )}
    </Opened>,
  );
  await type(field(), '文件夹');
  out.folder = await use({ id: 'new' });
  await close();

  close = await draw(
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

  close = await draw(<CardApiToken />);
  button('创建 API Token').click();
  await sleep(300);
  await type(field(), 'token');
  out.apiToken = await use({ id: 't1', token: 'pwapi_x' });
  out.apiTokenShown = dialog()?.textContent?.includes('API Token 已创建');
  await close();

  // no dialog: the button itself waits
  close = await draw(
    <CardRobotApi kb={{ id: 'kb' }} url='https://wiki.example.com' />,
  );
  forget();
  button('生成密钥').click();
  button('生成密钥').click();
  await sleep(100);
  button('生成密钥').click();
  await succeed({ secret_key: 'pwqa_x' });
  out.qaKey = {
    sent: changes.map(c => c.path),
    canReset: !button('重置').disabled,
  };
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
  out.wiki = await use({ id: 'kb' }, false);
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

  const stop = ignoreEnterAfterDialog();
  const enter: Record<string, unknown> = {};
  const save = async (click: () => void) => {
    click();
    await sleep(50);
    await answered();
  };
  const byMouse = () => save(() => mouse(ok()!));
  const byKey = () =>
    save(() => {
      ok()!.focus();
      press('Enter');
    });
  close = await draw(<Navs />);
  enter.clicked = await enterAfter(byMouse, () => press('Enter'));
  enter.pressed = await enterAfter(byKey, () => press('Enter'));
  enter.held = await enterAfter(byKey, async () => {
    for (let i = 0; i < 12; i++) {
      press('Enter', true);
      await sleep(100);
    }
  });
  enter.cancelled = await enterAfter(
    async () => mouse([...dialog()!.querySelectorAll('button')].at(-2)!),
    () => press('Enter'),
  );
  enter.later = await enterAfter(byMouse, async () => {
    await sleep(900);
    press('Enter');
  });
  enter.escape = await enterAfter(
    async () => press('Escape'),
    () => press('Enter'),
  );
  enter.tab = await enterAfter(byKey, () => {
    press('Tab');
    press('Enter');
  });
  // Space clicks a button as well
  const bySpace = () =>
    save(() => {
      ok()!.focus();
      press(' ');
    });
  enter.space = await enterAfter(bySpace, () => press(' '));
  enter.spaceThenEnter = await enterAfter(bySpace, () => press('Enter'));
  enter.spaceLater = await enterAfter(bySpace, async () => {
    await sleep(900);
    press(' ');
  });
  await close();
  // some dialogs are gone at once instead of fading out
  close = await draw(<Gone />);
  enter.gone = await enterAfter(
    async () => mouse(ok()!),
    () => press('Enter'),
  );
  await close();
  // a menu item or another element that is no <button>
  close = await draw(<Gone opener='item' />);
  enter.item = await enterAfter(
    async () => mouse(ok()!),
    () => press(' '),
  );
  await close();
  // typing goes on where the dialog was opened from a text
  close = await draw(<Gone opener='field' />);
  const text = document.querySelector('textarea')!;
  mouse(text);
  await sleep(300);
  mouse(ok()!);
  await sleep(300);
  enter.typing = {
    focus: document.activeElement === text,
    typed: [press(' '), press('Enter')],
  };
  await close();
  // a window that is no Dialog is one all the same; a menu or a drawer is not
  const over: Record<string, unknown> = {};
  for (const kind of ['modal', 'drawer', 'menu'] as const)
    for (const [name, key] of [
      ['enter', 'Enter'],
      ['space', ' '],
    ]) {
      close = await draw(<Over kind={kind} />);
      const opener = button('打开');
      mouse(opener);
      await sleep(400);
      mouse(
        kind === 'menu'
          ? document.querySelector<HTMLElement>('[role=menuitem]')!
          : button('关闭'),
      );
      for (let i = 0; i < 100 && document.activeElement !== opener; i++)
        await sleep(5);
      const focus = document.activeElement === opener;
      press(key);
      await sleep(400);
      over[`${kind} ${name}`] = [
        focus,
        document.querySelector('.opened')!.textContent,
      ];
      await close();
      await sleep(900);
    }
  stop();
  out.enter = enter;
  out.over = over;
  return out;
})();
