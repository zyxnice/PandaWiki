// Page for tests/opened-settings.test.mjs: the settings that this build
// opens, used the way an administrator does, and what they send.
import CardAuth from '@/pages/setting/component/CardAuth';
import CardFeedback from '@/pages/setting/component/CardFeedback';
import CardRobotWebComponent from '@/pages/setting/component/CardRobot/WebComponent';
import CardRobotWecom from '@/pages/setting/component/CardRobotWecom';
import CardRobotWecomService from '@/pages/setting/component/CardRobotWecomService';
import { DomainKnowledgeBaseDetail } from '@/request/types';
import store from '@/store';
import { setKbId } from '@/store/slices/config';
import { theme } from '@/themes';
import { ThemeProvider } from '@ctzhian/ui';
import { ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { Provider } from 'react-redux';
import { MemoryRouter } from 'react-router-dom';
import {
  answerReads,
  changes,
  forget,
  sleep,
  startBackend,
  succeed,
  type,
} from './fake-backend';

startBackend();
let settings: Record<string, unknown> = {};
let wecom = false;
let auth: Record<string, unknown> | null = null;
answerReads(path => {
  if (path === '/api/v1/app/detail') return { id: 'app', settings };
  if (path.endsWith('/wecom/config')) return { enabled: wecom };
  if (path === '/api/v1/auth/get') return auth;
  return [];
});

/** draws one card, uses it, and returns what it sent */
const use = async (card: ReactNode, act: () => Promise<unknown>) => {
  store.dispatch(setKbId('kb'));
  forget();
  const el = document.body.appendChild(document.createElement('div'));
  const root = createRoot(el);
  root.render(
    <MemoryRouter>
      <Provider store={store}>
        <ThemeProvider theme={theme} defaultMode='light' storageManager={null}>
          {card}
        </ThemeProvider>
      </Provider>
    </MemoryRouter>,
  );
  await sleep(400);
  const seen = await act();
  root.unmount();
  el.remove();
  await sleep(50);
  return { seen, sent: changes };
};

const field = (placeholder: string) => {
  const found = [
    ...document.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>(
      'input, textarea',
    ),
  ].filter(el => el.placeholder === placeholder);
  if (!found.length) throw new Error(`no field "${placeholder}"`);
  return found;
};
const click = async (text: string, nth = 0) => {
  const el = [
    ...document.querySelectorAll<HTMLElement>('button, label, [role=option]'),
  ].filter(it => it.textContent?.trim() === text)[nth];
  if (!el) throw new Error(`no "${text}" (${nth})`);
  el.click();
  await sleep(100);
};
const save = async () => {
  await click('保存');
  await succeed();
};
const enter = async (input: HTMLInputElement | HTMLTextAreaElement) => {
  input.dispatchEvent(
    new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }),
  );
  await sleep(100);
};
const text = () => document.body.innerText;

/** the choices of the login list, and what is chosen */
const logins = async () => {
  const box = document.querySelector<HTMLElement>('[role=combobox]')!;
  const chosen = box.innerText;
  box.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }));
  await sleep(200);
  const list = [...document.querySelectorAll<HTMLElement>('[role=option]')].map(
    it => it.innerText,
  );
  return { chosen, list };
};
const closeList = async () => {
  document.querySelector<HTMLElement>('.MuiMenu-root > div')?.click();
  await sleep(300);
};

const kb = (access: object) =>
  ({
    id: 'kb',
    access_settings: { base_url: 'https://wiki.example.com/docs', ...access },
  }) as DomainKnowledgeBaseDetail;
const url = 'https://wiki.example.com';

const run = async () => {
  // values of an older build that have no field here
  settings = {
    widget_bot_settings: {
      is_open: true,
      copyright_info: '旧的版权文字',
      copyright_hide_enabled: true,
      recommend_node_ids: ['doc'],
    },
  };
  const widget = await use(<CardRobotWebComponent kb={kb({})} />, async () => {
    for (const el of [...document.querySelectorAll('button')])
      if (el.textContent === '展开') el.click();
    await sleep(300);
    await type(
      field('本回答由 PandaWiki AI 自动生成，仅供参考。')[0],
      '挂件的声明',
    );
    await save();
  });

  settings = {
    title: '站点',
    disclaimer_settings: { content: '' },
    ai_feedback_settings: { is_enabled: true, ai_feedback_type: ['其他'] },
  };
  const disclaimer = await use(<CardFeedback kb={kb({})} />, async () => {
    await type(
      field('本回答由 PandaWiki 基于 AI 生成，仅供参考。')[0],
      '以制度原文为准',
    );
    await save();
  });

  // contributions need a login, whatever the switch says
  settings = { contribute_settings: { is_enable: true } };
  const contribution = async (access: object) =>
    (await use(<CardFeedback kb={kb(access)} />, async () => text())).seen;
  const contributions = {
    open: await contribution({}),
    password: await contribution({ simple_auth: { enabled: true } }),
    enterprise: await contribution({ enterprise_auth: { enabled: true } }),
  };

  settings = {
    wechat_app_is_enabled: true,
    wechat_app_agent_id: '1',
    wechat_app_secret: 's',
    wechat_app_token: 't',
    wechat_app_encodingaeskey: 'k',
    wechat_app_corpid: 'c',
  };
  const wecomBot = await use(
    <CardRobotWecom kb={kb({})} url={url} />,
    async () => {
      await click('文本');
      await type(
        field('留空时使用本知识库的智能问答提示词')[0],
        '只用一句话回答。',
      );
      await click('启用', 1);
      const types = field('选择或输入评价，可多选，回车确认')[0];
      await type(types, '看不懂');
      await enter(types);
      await type(
        field('留空时回答页面显示本知识库的免责声明')[0],
        '机器人的声明',
      );
      await save();
    },
  );

  settings = {
    wechat_service_is_enabled: true,
    wechat_service_secret: 's',
    wechat_service_token: 't',
    wechat_service_encodingaeskey: 'k',
    wechat_service_corpid: 'c',
  };
  const wecomService = await use(
    <CardRobotWecomService kb={kb({})} url={url} />,
    async () => {
      const [contain, equal] = field('回车确认，填写下一个');
      await type(contain, '投诉');
      await enter(contain);
      await type(equal, '人工');
      await enter(equal);
      await save();
    },
  );

  // a login that only the commercial build has, in use
  const dingtalk = {
    enterprise_auth: { enabled: true },
    source_type: 'dingtalk',
  };
  const refresh = () => {};
  const unavailable = await use(
    <CardAuth kb={kb(dingtalk)} refresh={refresh} />,
    async () => {
      const seen = { ...(await logins()), hint: text() };
      await closeList();
      await click('完全公开');
      await click('需要认证');
      await save();
      return seen;
    },
  );
  const madePublic = await use(
    <CardAuth kb={kb(dingtalk)} refresh={refresh} />,
    async () => {
      await click('完全公开');
      await save();
    },
  );
  // stored, but the knowledge base is public: not offered
  const leftOver = await use(
    <CardAuth kb={kb({ source_type: 'ldap' })} refresh={refresh} />,
    async () => {
      await click('需要认证');
      return logins();
    },
  );
  await closeList();

  // GitHub: chosen, filled in and saved
  const github = await use(
    <CardAuth
      kb={kb({ simple_auth: { enabled: true, password: 'pw' } })}
      refresh={refresh}
    />,
    async () => {
      const seen = await logins();
      await click('GitHub 登录');
      await sleep(400);
      const [id, secret] = field('请输入');
      await type(id, 'client');
      await type(secret, 'secret');
      const form = text();
      await save();
      return { ...seen, form };
    },
  );
  // in use: loaded, not taken for a password
  auth = {
    auths: [{ id: 1, username: 'octo' }],
    client_id: 'client',
    client_secret: 'secret',
  };
  const githubInUse = await use(
    <CardAuth
      kb={kb({ enterprise_auth: { enabled: true }, source_type: 'github' })}
      refresh={refresh}
    />,
    async () => ({
      ...(await logins()),
      id: field('请输入')[0].value,
      member: text().includes('octo'),
    }),
  );
  await closeList();
  // the address GitHub sends the visitor back to
  const githubHint = async (access: object) =>
    use(
      <CardAuth
        kb={kb({
          enterprise_auth: { enabled: true },
          source_type: 'github',
          base_url: '',
          ...access,
        })}
        refresh={refresh}
      />,
      async () => text(),
    );
  const githubHints = [
    await githubHint({
      hosts: ['a.example.com'],
      ssl_ports: [443],
      ports: [80],
    }),
    await githubHint({ hosts: ['*', 'b.example.com'], ports: [8080] }),
    await githubHint({ hosts: ['*'], ports: [80] }),
  ];

  wecom = true;
  const wecomOn = await use(
    <CardAuth
      kb={kb({ enterprise_auth: { enabled: true }, source_type: 'wecom' })}
      refresh={refresh}
    />,
    logins,
  );
  return {
    widget,
    disclaimer,
    contributions,
    wecomBot,
    wecomService,
    unavailable,
    madePublic,
    leftOver,
    github,
    githubInUse,
    githubHints,
    wecomOn,
  };
};
(window as unknown as { settings: ReturnType<typeof run> }).settings = run();
