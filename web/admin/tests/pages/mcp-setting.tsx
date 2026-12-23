// Page for tests/mcp-token.test.mjs: draws "MCP 设置" and "我的 MCP 密钥"
// with every answer the service status can give, and returns what they show
// and copy. The requests go through the real client; only the answers of the
// server are given here.
import McpKeys from '@/pages/mcpKeys';
import CardMCP from '@/pages/setting/component/CardMCP';
import store from '@/store';
import { setKbId } from '@/store/slices/config';
import { theme } from '@/themes';
import { ThemeProvider } from '@ctzhian/ui';
import { ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { Provider } from 'react-redux';
import { MemoryRouter, useLocation } from 'react-router-dom';

type Answer = 'on' | 'off' | 'failed' | 'odd';
let answer: Answer = 'on';

// a blank page has no storage
Object.defineProperty(window, 'localStorage', {
  value: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
});
// nor a clipboard
let copied: string[] = [];
Object.defineProperty(navigator, 'clipboard', {
  value: { writeText: async (text: string) => void copied.push(text) },
});

// what the server answers, below the client's own handling of it
class FakeXHR extends XMLHttpRequest {
  private url = '';
  private reply = { status: 200, body: '' };
  open(_method: string, url: string) {
    this.url = url;
  }
  setRequestHeader() {}
  getAllResponseHeaders() {
    return 'content-type: application/json';
  }
  get status() {
    return this.reply.status;
  }
  get response() {
    return this.reply.body;
  }
  get responseText() {
    return this.reply.body;
  }
  get responseURL() {
    return this.url;
  }
  get readyState() {
    return 4;
  }
  send() {
    const ok = (data: unknown) => ({
      status: 200,
      body: JSON.stringify({ success: true, data }),
    });
    if (this.url.endsWith('/api/v1/mcp_token'))
      this.reply = ok({ token: 'pwmcp_test', permission: 'doc_manage' });
    else if (this.url.includes('/knowledge_base/detail'))
      this.reply = ok({ perm: 'doc_manage' });
    else if (!this.url.includes('/mcp_token/service')) this.reply = ok([]);
    else if (answer === 'failed')
      this.reply = { status: 502, body: '<html>Bad Gateway</html>' };
    else if (answer === 'odd') this.reply = ok(null);
    else this.reply = ok({ enabled: answer === 'on', path: '/api/mcp' });
    setTimeout(() => this.onloadend?.(new ProgressEvent('loadend')));
  }
}
window.XMLHttpRequest = FakeXHR;

const wait = (ms: number) => new Promise(r => setTimeout(r, ms));

let path = '';
const Where = () => {
  path = useLocation().pathname;
  return null;
};

const draw = async (page: ReactNode) => {
  const el = document.body.appendChild(document.createElement('div'));
  const root = createRoot(el);
  root.render(
    <MemoryRouter initialEntries={['/setting']}>
      <Provider store={store}>
        <ThemeProvider theme={theme} defaultMode='light' storageManager={null}>
          <Where />
          {page}
        </ThemeProvider>
      </Provider>
    </MemoryRouter>,
  );
  await wait(500);
  return {
    el,
    close: () => {
      root.unmount();
      el.remove();
    },
  };
};

const labels = (el: Element) =>
  [...el.querySelectorAll('.MuiChip-label')].map(it => it.textContent);
const click = async (el: Element, text: string) => {
  [...el.querySelectorAll('button')]
    .find(it => it.textContent === text)!
    .click();
  await wait(300);
};

/** clicks the text itself, and returns what that copies */
const copy = async (el: Element, text: string) => {
  copied = [];
  [...el.querySelectorAll<HTMLElement>('*')]
    .find(it => it.children.length === 0 && it.textContent === text)
    ?.click();
  await wait(50);
  return copied;
};

/** creates a key on the key page; returns what is said along with it */
const createKey = async (el: Element) => {
  await click(el, '创建密钥');
  const name = document.querySelector<HTMLInputElement>(
    'input[placeholder*="笔记本"]',
  )!;
  // past React's own value property, so that it sees the change
  Object.getOwnPropertyDescriptor(
    HTMLInputElement.prototype,
    'value',
  )!.set!.call(name, 'test');
  name.dispatchEvent(new Event('input', { bubbles: true }));
  await click(document.body, '创建');
  return [...document.querySelectorAll<HTMLElement>('[role=dialog]')]
    .map(it => it.innerText)
    .find(it => it.includes('密钥已创建'));
};

(window as unknown as { mcpSetting: Promise<unknown> }).mcpSetting =
  (async () => {
    const endpoint = `${window.location.origin}/api/mcp`;
    const settings: Record<string, unknown> = {};
    const keys: Record<string, unknown> = {};
    let retried: unknown;
    let keysRetried: unknown;
    for (answer of ['on', 'off', 'failed', 'odd'] as Answer[]) {
      const { el, close } = await draw(<CardMCP />);
      const shown = {
        labels: labels(el),
        text: el.innerText,
        inputs: el.querySelectorAll('input, textarea').length,
        copied: await copy(el, endpoint),
      };
      if (answer === 'failed') {
        answer = 'on';
        await click(el, '重新读取');
        retried = labels(el);
        answer = 'failed';
      }
      await click(el, '去创建密钥');
      settings[answer] = { ...shown, path };
      close();
    }
    store.dispatch(setKbId('kb'));
    for (answer of ['on', 'off', 'failed', 'odd'] as Answer[]) {
      const { el, close } = await draw(<McpKeys />);
      const text = el.innerText;
      keys[answer] = { text, created: await createKey(el) };
      close();
    }
    answer = 'failed';
    const { el } = await draw(<McpKeys />);
    answer = 'on';
    await click(el, '重新读取');
    keysRetried = el.innerText;
    return { settings, retried, endpoint, keys, keysRetried };
  })();
