// Page for tests/edition-marks.test.mjs: opens the admin site page by page
// like a system administrator, with the settings on that show more fields,
// and collects every text and hint on the way.
import App from '@/App';
import VersionMask from '@/components/VersionMask';
import {
  BUSINESS_VERSION_PERMISSION,
  isFeatureImplemented,
  PROFESSION_VERSION_PERMISSION,
} from '@/constant/version';
import { FormItem, SettingCardItem } from '@/pages/setting/component/Common';
import router from '@/router';
import store from '@/store';
import { theme } from '@/themes';
import { ThemeProvider } from '@ctzhian/ui';
import { ErrorInfo, Component, ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { Provider } from 'react-redux';
import { MemoryRouter, NavigateFunction, useNavigate } from 'react-router-dom';
import {
  answerReads,
  sleep,
  startBackend,
  succeed,
  type,
} from './fake-backend';

startBackend({ panda_wiki_token: 'token', kb_id: 'kb' });
// requests made with fetch (the others go through the fake XMLHttpRequest)
const fetched: string[] = [];
window.fetch = async input => {
  fetched.push(String(input instanceof Request ? input.url : input));
  return new Response('');
};

const errors: string[] = [];
window.addEventListener('error', e => errors.push(e.message));
window.addEventListener('unhandledrejection', e =>
  errors.push(String(e.reason?.stack || e.reason)),
);

const kb = {
  id: 'kb',
  name: '知识库',
  perm: 'full_control',
  dataset_id: 'ds',
  access_settings: {
    hosts: ['wiki.example.com'],
    ports: [80],
    ssl_ports: [443],
    base_url: 'https://wiki.example.com',
    enterprise_auth: { enabled: true },
    source_type: 'github',
  },
};
const node = {
  id: 'doc',
  name: '文档',
  type: 2,
  status: 2,
  nav_id: 'nav',
  permissions: { visible: 'open', visitable: 'open', answerable: 'open' },
};
const on = { is_enabled: true, is_enable: true, is_open: true };
const app = {
  id: 'app',
  kb_id: 'kb',
  settings: {
    title: '站点',
    btns: [],
    // stored by an older version that could switch the notice off
    web_app_custom_style: {
      show_brand_info: false as boolean | undefined,
      social_media_accounts: [],
    },
    footer_settings: { brand_groups: [] },
    // with a block, as a new knowledge base gets it: without one the dialogs
    // open the settings of the navigation bar instead of their own
    web_app_landing_configs: [
      { type: 'banner', node_ids: [], banner_config: { title: '欢迎' } },
    ],
    theme_and_style: {},
    web_app_comment_settings: { is_enable: true, moderation_enable: true },
    contribute_settings: on,
    ai_feedback_settings: { is_enabled: true, ai_feedback_type: ['其他'] },
    widget_bot_settings: { ...on, btn_style: 'side_sticky' },
    openai_api_bot_settings: { ...on, secret_key: 'secret' },
    wecom_ai_bot_settings: on,
    lark_bot_settings: on,
    mcp_server_settings: on,
    stats_setting: { pv_enable: true },
    dingtalk_bot_is_enabled: true,
    feishu_bot_is_enabled: true,
    discord_bot_is_enabled: true,
    wechat_app_is_enabled: true,
    wechat_service_is_enabled: true,
    wechat_official_account_is_enabled: true,
    watermark_setting: 'visible',
    copy_setting: 'append',
  },
};

// one as it was given, one of an older build whose creator was demoted
const token = {
  id: 't1',
  name: '每日同步脚本',
  token_tail: 'Ab12',
  legacy: false,
  permission: 'doc_manage',
  effective_permission: 'doc_manage',
  user_id: 'u1',
  user_account: 'admin',
  user_name: '',
  last_used_at: '2026-01-02T03:04:05Z',
  last_used_ip: '192.0.2.10',
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
};
const tokens = [
  token,
  {
    ...token,
    id: 't2',
    name: '统计脚本',
    legacy: true,
    permission: 'full_control',
    effective_permission: 'data_operate',
    last_used_at: null,
  },
];
// counting only, while older content is still read, with something to report
const fileAccess = {
  mode: 'observe',
  supported: true,
  backfill: { done: false, phase: 'release', scanned: 120, finished_at: null },
  denied: [{ reason: 'signed_out', observed: 3, refused: 0 }],
  unusable: [{ node_id: 'doc', name: '文档', files: 2 }],
};

const requests: string[] = [];
answerReads(path => {
  requests.push(path);
  const answers: Record<string, unknown> = {
    '/api/v1/user': { id: 'u1', account: 'admin', role: 'admin' },
    '/api/v1/user/list': {
      users: [
        { id: 'u1', account: 'admin', role: 'admin' },
        { id: 'u2', account: 'li', role: 'user' },
      ],
    },
    '/api/v1/knowledge_base/list': [{ id: 'kb', name: '知识库' }],
    '/api/v1/knowledge_base/detail': kb,
    '/api/v1/knowledge_base/user/list': [
      { id: 'u1', account: 'admin', role: 'admin', perms: 'full_control' },
      { id: 'u2', account: 'li', role: 'user', perms: 'doc_manage' },
    ],
    '/api/v1/app/detail': app,
    '/api/v1/mcp_token/service': { enabled: true },
    '/api/v1/auth/get': { auths: [], source_type: 'github', client_id: 'id' },
    '/api/v1/node/list/group/nav': [
      { nav_id: 'nav', nav_name: '目录', list: [node] },
    ],
    '/api/v1/nav/list': [{ id: 'nav', name: '目录' }],
    '/api/v1/node/detail': { ...node, content: '<p>正文</p>', meta: {} },
    '/api/pro/v1/prompt': { content: '', summary_content: '' },
    '/api/pro/v1/block': { words: [] },
    '/api/pro/v1/token/list': tokens,
    '/api/v1/file/access': fileAccess,
  };
  if (path in answers) return answers[path];
  if (/\/stat\/(count|geo_count|browsers)$/.test(path)) return {};
  if (path.includes('/stat/')) return [];
  if (/\/(conversation|feedback|comment|knowledge_base\/release)/.test(path))
    return { data: [], total: 0 };
  if (/wecom/.test(path)) return { enabled: true, admin_enabled: true };
  return [];
});

class Caught extends Component<{ children: ReactNode }> {
  state = { failed: false };
  static getDerivedStateFromError = () => ({ failed: true });
  componentDidCatch(e: Error, info: ErrorInfo) {
    errors.push(`${e.stack} ${info.componentStack?.slice(0, 300)}`);
  }
  render() {
    return this.state.failed ? '页面出错' : this.props.children;
  }
}

let navigate: NavigateFunction;
const Navigator = () => {
  navigate = useNavigate();
  return null;
};

/** what a person can read: texts, fields, hints and names of pictures */
const readable = () =>
  [
    document.body.innerText,
    ...[...document.querySelectorAll('*')].flatMap(el =>
      ['title', 'aria-label', 'placeholder', 'alt', 'value'].map(
        name => el.getAttribute(name) || '',
      ),
    ),
  ]
    .filter(Boolean)
    .join('\n');

/** what the page itself shows, next to the sidebar and below the header */
const content = () => {
  const el = [...document.querySelectorAll('div')].find(
    it => getComputedStyle(it).marginLeft === '170px',
  );
  if (!el) throw new Error('no page next to the sidebar');
  return el.innerText.trim();
};

/** cards of the settings by title, and whether there is anything below it */
const cards = () =>
  [...document.querySelectorAll('div')]
    .filter(el => {
      const { height, fontWeight, display } = getComputedStyle(el);
      return height === '32px' && fontWeight === '700' && display === 'flex';
    })
    .map(el => ({
      title: (el.firstElementChild as HTMLElement).innerText.trim(),
      empty: !el.nextElementSibling?.childElementCount,
    }));

/** what the parts of a page show that need an edition nobody has here */
const masked = async () => {
  const el = document.body.appendChild(document.createElement('div'));
  const root = createRoot(el);
  root.render(
    <Provider store={store}>
      <ThemeProvider theme={theme} defaultMode='light' storageManager={null}>
        <VersionMask>没有限制</VersionMask>
        <VersionMask permission={PROFESSION_VERSION_PERMISSION}>
          内容
        </VersionMask>
        <FormItem label='一项设置' permission={BUSINESS_VERSION_PERMISSION}>
          内容
        </FormItem>
        <SettingCardItem title='卡片' permission={BUSINESS_VERSION_PERMISSION}>
          内容
        </SettingCardItem>
      </ThemeProvider>
    </Provider>,
  );
  await sleep(200);
  const text = el.innerText.trim();
  root.unmount();
  el.remove();
  return text;
};

const clickText = async (text: string) => {
  const all = [
    ...document.querySelectorAll<HTMLElement>(
      'button, [role=tab], [role=tablist] *',
    ),
  ].filter(el => el.textContent?.trim() === text);
  if (!all.length) throw new Error(`no "${text}" on the page`);
  for (const el of all) el.click();
  await sleep(400);
};
const openSelects = async () => {
  // every list of choices, one after another
  let text = '';
  for (const el of document.querySelectorAll<HTMLElement>('[role=combobox]')) {
    if (el.tagName === 'INPUT') continue;
    el.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }));
    await sleep(150);
    text += '\n' + readable();
    document.querySelector<HTMLElement>('.MuiMenu-root > div')?.click();
    await sleep(300);
  }
  return text;
};

const walk = async () => {
  const root = document.body.appendChild(document.createElement('div'));
  createRoot(root).render(
    <MemoryRouter initialEntries={['/setting']}>
      <Provider store={store}>
        <Navigator />
        <Caught>
          <App />
        </Caught>
      </Provider>
    </MemoryRouter>,
  );
  await sleep(1500);
  const pages: Record<string, string> = {};
  const settingCards: ReturnType<typeof cards> = [];
  const settings = [
    'portal-website',
    'robot',
    'ai-setting',
    'feedback',
    'security',
    'backend-info',
    'mcp',
  ].map(tab => `/setting?tab=${tab}`);
  // every page of the router, and its tabs
  const paths = (router as { path: string; children?: { path?: string }[] }[])
    .flatMap(it => it.children || [])
    .map(it => '/' + (it.path || '').replace(/^\//, '').replace('/:tab?', ''))
    .filter(it => !['/setting', '/doc/editor', '/login'].includes(it));
  for (const path of [
    ...new Set([
      ...settings,
      ...paths,
      '/feedback/comments',
      '/feedback/doc-feedback',
      '/doc/editor/doc',
      '/doc/editor/history/doc',
      '/doc/editor/drafts/doc',
    ]),
  ]) {
    navigate(path);
    await sleep(700);
    pages[path] = readable();
    if (path.startsWith('/setting')) {
      for (const el of [...document.querySelectorAll('button')])
        if (el.innerText.trim() === '展开') el.click();
      await sleep(300);
      settingCards.push(...cards());
      pages[path] += readable() + (await openSelects());
    }
  }

  // every entry of the sidebar, and what is there
  navigate('/release');
  await sleep(500);
  const menu: Record<string, string> = {};
  const entries = [
    ...document.querySelectorAll<HTMLElement>('a:has(> button)'),
  ].map(a => [a.innerText.trim(), a.getAttribute('href')!]);
  for (const [label, path] of entries) {
    navigate(path);
    await sleep(700);
    menu[label] = content();
  }

  // dialogs behind the pages
  for (const name of ['定制欢迎页面', '定制导航栏', '定制 Footer']) {
    navigate('/setting?tab=portal-website');
    await sleep(500);
    await clickText(name);
    await sleep(500);
    pages[`dialog: ${name}`] = readable();
    navigate('/release');
    await sleep(500);
  }
  // the footer in the preview, whatever is stored for the notice in it
  const footers: Record<string, string> = {};
  const style = app.settings.web_app_custom_style;
  for (const stored of [false, true, undefined]) {
    style.show_brand_info = stored;
    navigate('/setting?tab=portal-website');
    await sleep(500);
    await clickText('定制 Footer');
    await sleep(500);
    const tabs = [
      ...document.querySelectorAll<HTMLElement>('[role=dialog] [role=tab]'),
    ];
    for (const [i, device] of ['computer', 'phone'].entries()) {
      tabs[i].click();
      await sleep(400);
      footers[`${device}, stored: ${stored}`] = [
        ...document.querySelectorAll<HTMLElement>(
          '.show-content-container [data-component]',
        ),
      ].at(-1)!.innerText;
    }
    navigate('/release');
    await sleep(500);
  }
  navigate('/setting?tab=backend-info');
  await sleep(500);
  await clickText('添加 Wiki 站管理员');
  pages['dialog: add a member of the knowledge base'] =
    readable() + (await openSelects());
  await clickText('取消');
  await clickText('创建 API Token');
  pages['dialog: create an API token'] = readable() + (await openSelects());
  await type(
    document.querySelector<HTMLInputElement>('[role=dialog] input[type=text]')!,
    '新的脚本',
  );
  await clickText('创建');
  await succeed({ id: 't3', token: 'pwapi_new' });
  pages['dialog: the new API token'] = readable();
  await clickText('我已保存');
  navigate('/setting?tab=robot');
  await sleep(700);
  await clickText('重置');
  pages['dialog: reset the key of the question-answering API'] = readable();
  await clickText('取消');
  await clickText('系统配置');
  pages['dialog: models'] = readable();
  // the source code link and the version at the bottom of the dialog
  const source = [
    ...document.querySelectorAll<HTMLAnchorElement>('[role=dialog] a'),
  ].find(a => a.textContent?.trim() === '源代码');
  const sourceLine = source?.parentElement?.innerText ?? '';
  const sourceHref = source?.href ?? '';
  await clickText('用户管理');
  await clickText('添加新管理员');
  pages['dialog: add an account'] = readable() + (await openSelects());
  await clickText('取消');

  return {
    pages,
    menu,
    cards: settingCards,
    footers,
    masked: await masked(),
    implemented: {
      contribute: isFeatureImplemented('contribute'),
    },
    sourceLine,
    sourceHref,
    requests: [...new Set(requests)],
    fetched,
    errors,
  };
};
(window as unknown as { walk: ReturnType<typeof walk> }).walk = walk();
