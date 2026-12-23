// Page for tests/wording.test.mjs: parts of the console that explain
// themselves, drawn with the answers of a mock backend (XMLHttpRequest).
import gilroy from '@/assets/fonts/gilroy-regular.otf';
import DocPropertiesModal from '@/pages/document/component/DocPropertiesModal';
import History from '@/pages/document/editor/history';
import VersionPublish from '@/pages/release/components/VersionPublish';
import CardAI from '@/pages/setting/component/CardAI';
import { DomainNodeListItemResp } from '@/request/types';
import store from '@/store';
import { setKbId } from '@/store/slices/config';
import { theme } from '@/themes';
import { ThemeProvider } from '@ctzhian/ui';
import { ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { Provider } from 'react-redux';
import { MemoryRouter, Outlet, Route, Routes } from 'react-router-dom';

const w = window as unknown as Record<string, unknown>;
const sleep = (ms: number) => new Promise(r => setTimeout(r, ms));

Object.defineProperty(window, 'localStorage', {
  value: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
});

const local = (minute: number, second: number) =>
  new Date(2026, 0, 2, 10, minute, second).toISOString();
// the version numbers are the time the publish window was opened
const release = (
  id: string,
  release_name: string,
  release_message: string,
  updated_at: string,
) => ({
  id,
  node_id: 'doc',
  name: '请假流程',
  meta: { content_type: 'html' },
  editor_account: '',
  publisher_account: '甲',
  release_id: release_name && `r-${id}`,
  release_name,
  release_message,
  updated_at,
});
const releases = [
  release('v2', '2026-01-02 10:05:00', '改了天数', local(9, 30)),
  release('v1', '', '', local(1, 0)),
];
/** what the publish window sent */
let published: { tag: string; message: string } | undefined;

// permissions of the documents and folders by id
const perms = (answerable: string) => ({
  visible: 'open',
  visitable: 'open',
  answerable,
});
const permissions: Record<string, unknown> = {
  open: { permissions: perms('open') },
  closed: { permissions: perms('closed') },
  partial: { permissions: perms('partial'), answerable_groups: [] },
  inherits: { permissions: perms('closed'), inherit: true },
  folder: { name: '上级', permissions: perms('closed') },
};

const answer = (path: string, query: URLSearchParams): unknown => {
  switch (path) {
    case '/api/pro/v1/node/release/list':
      return releases;
    case '/api/pro/v1/node/release/detail':
      return {
        ...releases.find(r => r.id === query.get('id')),
        content: '<p>正文</p>',
      };
    case '/api/v1/node/detail':
      return { id: 'doc', name: '请假流程', content: '<p>草稿</p>', status: 2 };
    case '/api/v1/node/permission':
      return {
        id: query.get('id'),
        ...(permissions[query.get('id')!] as object),
      };
    case '/api/v1/node/list/group/nav':
      return [
        {
          nav_id: 'nav',
          nav_name: '制度',
          list: [{ id: 'doc', name: '请假流程', type: 2, status: 1 }],
        },
      ];
    case '/api/pro/v1/prompt':
      return {
        content: '你是助手',
        summary_content: '总结',
        enable_preset: false,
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
  private url = new URL('http://backend');
  open(_: string, url: string) {
    this.url = new URL(url, 'http://backend');
  }
  setRequestHeader() {}
  getAllResponseHeaders() {
    return 'content-type: application/json';
  }
  abort() {}
  send(body?: string) {
    if (this.url.pathname === '/api/v1/knowledge_base/release') {
      published = JSON.parse(body!);
    }
    const data = answer(this.url.pathname, this.url.searchParams);
    this.response = this.responseText = JSON.stringify({ success: true, data });
    this.status = 200;
    this.readyState = 4;
    setTimeout(() => this.onloadend?.());
  }
}
w.XMLHttpRequest = MockXHR;

/** draws page, returns the text of the whole document, and removes it */
const textOf = async (page: ReactNode, use?: () => unknown) => {
  const el = document.body.appendChild(document.createElement('div'));
  const root = createRoot(el);
  root.render(
    <Provider store={store}>
      <ThemeProvider theme={theme} defaultMode='light' storageManager={null}>
        {page}
      </ThemeProvider>
    </Provider>,
  );
  await sleep(600);
  await use?.();
  const text = document.body.innerText;
  root.unmount();
  el.remove();
  await sleep(100);
  return text;
};

const properties = (id: string, parent_id = '') => (
  <DocPropertiesModal
    open
    onCancel={() => {}}
    onOk={() => {}}
    data={[{ id, parent_id, name: id, type: 2 } as DomainNodeListItemResp]}
  />
);

w.wording = (async () => {
  store.dispatch(setKbId('kb'));
  const context = {
    catalogOpen: true,
    setCatalogOpen: () => {},
    docWidth: 'full',
    draftSaver: { flush: async () => {} },
  };
  const history = (
    <MemoryRouter initialEntries={['/doc/editor/history/doc']}>
      <Routes>
        <Route element={<Outlet context={context} />}>
          <Route path='/doc/editor/history/:id' element={<History />} />
        </Route>
      </Routes>
    </MemoryRouter>
  );
  const permission: Record<string, string> = {};
  for (const id of ['open', 'closed', 'partial']) {
    permission[id] = await textOf(properties(id));
  }
  permission.inherits = await textOf(properties('inherits', 'folder'));
  const historyText = await textOf(history);

  // published with what the window fills in, a while after it was opened
  await textOf(
    <VersionPublish open onClose={() => {}} refresh={() => {}} />,
    async () => {
      await sleep(1000);
      [...document.querySelectorAll<HTMLElement>('[role=dialog] button')]
        .at(-1)!
        .click();
      await sleep(300);
    },
  );
  releases.unshift(
    release('v3', published!.tag, published!.message, new Date().toISOString()),
  );
  const publishedText = await textOf(history);

  // how much room is left next to the version numbers of the list, in the font
  // of the console; a time with its widest digits
  document.fonts.add(await new FontFace('G', `url(${gilroy})`).load());
  document.body.style.fontFamily = 'G, sans-serif';
  releases.unshift(release('v4', '2026-04-04 04:04:04', '', local(1, 0)));
  const room: [string, number][] = [];
  await textOf(history, () => {
    for (const e of document.querySelectorAll<HTMLElement>('*')) {
      if (getComputedStyle(e).textOverflow !== 'ellipsis') continue;
      if (!e.innerText.startsWith('版本号')) continue;
      const text = document.createRange();
      text.selectNodeContents(e);
      room.push([
        e.innerText,
        e.clientWidth - text.getBoundingClientRect().width,
      ]);
    }
  });

  return {
    history: historyText,
    published: { ...published, text: publishedText },
    room,
    prompt: await textOf(<CardAI kb={{ id: 'kb' }} />),
    permission,
  };
})();
