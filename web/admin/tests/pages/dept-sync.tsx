// Page for tests/auth-group-sync.test.mjs: the login settings of a knowledge
// base with the department sync below them, with a mock backend
// (XMLHttpRequest) that offers the sync only once WeCom login is saved, and
// whose first round is interrupted; then the same page opened while a round
// is running.
import CardAuth from '@/pages/setting/component/CardAuth';
import { DomainKnowledgeBaseDetail } from '@/request/types';
import store from '@/store';
import { setKbId } from '@/store/slices/config';
import { theme } from '@/themes';
import { ThemeProvider } from '@ctzhian/ui';
import dayjs from 'dayjs';
import relativeTime from 'dayjs/plugin/relativeTime';
import { useState } from 'react';
import { createRoot } from 'react-dom/client';
import { Provider } from 'react-redux';

dayjs.extend(relativeTime); // as src/main.tsx does

const w = window as unknown as Record<string, unknown>;
const sleep = (ms: number) => new Promise(r => setTimeout(r, ms));

Object.defineProperty(window, 'localStorage', {
  value: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
});

let kb = {
  id: 'kb1',
  access_settings: {
    simple_auth: { enabled: false, password: '' },
    enterprise_auth: { enabled: false },
  },
} as DomainKnowledgeBaseDetail;
let enabled = false;
const started_at = new Date(2026, 0, 2, 3, 4, 5).toISOString();
// the last round
let round: Record<string, unknown> = {
  status: 'failed',
  reason: 'interrupted',
  message: '同步中断（服务重启）',
  trigger: 'manual',
  started_at,
  finished_at: null,
};
// people in the one department, once the sync was on
let people = -1;

const answer = (method: string, path: string, body?: string): unknown => {
  if (path === '/api/v1/user/login/wecom/config') return { enabled: true };
  if (path === '/api/pro/v1/auth/group/tree') {
    const dept = {
      id: 1,
      name: '市场',
      sync_id: '20',
      count: people,
      disabled: !people,
    };
    return { list: people < 0 ? [] : [dept] };
  }
  if (path === '/api/v1/auth/get') {
    const member = { id: 1, username: '甲', out_of_sync: !people };
    return { auths: people < 0 ? [] : [member] };
  }
  if (path === '/api/v1/knowledge_base/detail' && method === 'PUT') {
    kb = { ...kb, access_settings: JSON.parse(body!).access_settings };
    return null;
  }
  if (path === '/api/pro/v1/auth/group/sync/setting') {
    enabled = JSON.parse(body!).enabled;
    return null;
  }
  if (path === '/api/pro/v1/auth/group/sync/status') {
    const s = kb.access_settings;
    return {
      available: !!s?.enterprise_auth?.enabled && s.source_type === 'wecom',
      enabled,
      ...(enabled ? round : { status: '' }),
    };
  }
  return {};
};

// just enough of XMLHttpRequest for axios
class MockXHR extends EventTarget {
  status = 0;
  statusText = 'OK';
  readyState = 0;
  responseType = '';
  response = '';
  responseText = '';
  upload = new EventTarget();
  onloadend: (() => void) | null = null;
  private request = { method: '', path: '' };
  open(method: string, url: string) {
    this.request = {
      method: method.toUpperCase(),
      path: new URL(url, 'http://backend').pathname,
    };
  }
  setRequestHeader() {}
  getAllResponseHeaders() {
    return 'content-type: application/json';
  }
  abort() {}
  send(body?: string) {
    const data = answer(this.request.method, this.request.path, body);
    this.response = this.responseText = JSON.stringify({ success: true, data });
    this.status = 200;
    this.readyState = 4;
    setTimeout(() => this.onloadend?.());
  }
}
w.XMLHttpRequest = MockXHR;

// the settings page reads the knowledge base again after a save
const Page = () => {
  const [current, setCurrent] = useState(kb);
  return <CardAuth kb={current} refresh={() => setCurrent(kb)} />;
};

let error = '';
const open = async () => {
  const el = document.body.appendChild(document.createElement('div'));
  const root = createRoot(el, {
    onUncaughtError: e => {
      error = String((e as Error)?.message || e);
    },
  });
  root.render(
    <Provider store={store}>
      <ThemeProvider theme={theme} defaultMode='light' storageManager={null}>
        <Page />
      </ThemeProvider>
    </Provider>,
  );
  await sleep(500);
  const close = () => {
    root.unmount();
    el.remove();
  };
  return { el, close };
};

/** what the page shows opened while a round runs, and once it ended so */
const openWhileRunning = async (end: Record<string, unknown>) => {
  round = { status: 'running', trigger: 'schedule', started_at };
  people = 0;
  const { el, close } = await open();
  const during = el.innerText;
  round = { trigger: 'schedule', started_at, ...end };
  people = 3;
  // the page asks every 3 seconds
  for (let i = 0; i < 50 && el.innerText.includes('同步中'); i++) {
    await sleep(100);
  }
  await sleep(500);
  const after = el.innerText;
  close();
  return { during, after };
};

w.deptSync = (async () => {
  store.dispatch(setKbId('kb1'));
  const { el, close } = await open();
  const find = (text: string, tag: string) => {
    const found = [...document.querySelectorAll<HTMLElement>(tag)].find(
      e => e.textContent?.trim() === text,
    );
    if (!found) throw new Error(`not found: ${text}`);
    return found;
  };
  const toggle = () =>
    [...el.querySelectorAll('label')]
      .find(e => e.textContent?.includes('企业微信部门同步为用户组'))
      ?.querySelector('input');
  const state = () => {
    return {
      disabled: toggle()?.disabled,
      hint: el.innerText.includes('先保存并开启企业微信登录'),
    };
  };
  find('需要认证', 'label').click();
  await sleep(300);
  el.querySelector('[role=combobox]')!.dispatchEvent(
    new MouseEvent('mousedown', { bubbles: true, button: 0 }),
  );
  await sleep(300);
  find('企业微信登录', '[role=option]').click();
  await sleep(500);
  const chosen = state();
  find('保存', 'button').click();
  await sleep(500);
  const saved = state();
  const off = el.innerText;
  toggle()?.click();
  await sleep(400);
  find('确认', '[role=dialog] button').click();
  await sleep(500);
  const interrupted = el.innerText;
  close();
  const succeeds = await openWhileRunning({
    status: 'success',
    finished_at: new Date(2026, 0, 2, 3, 5, 6).toISOString(),
  });
  // stopped half way by a restart: it wrote something, but has no end
  const stops = await openWhileRunning({
    status: 'failed',
    reason: 'interrupted',
    message: '同步中断（服务重启）',
    finished_at: null,
  });
  return { error, chosen, saved, off, interrupted, succeeds, stops };
})();
