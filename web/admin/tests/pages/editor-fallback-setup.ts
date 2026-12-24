// Runs before the editor page is loaded (first import of
// tests/pages/editor-fallback.tsx): the server is replaced by the documents
// below and every request is recorded; localStorage works on the blank page.
import axios, { type AxiosAdapter } from 'axios';

export const FAIL_MARK = 'FORCE_PARSE_FAIL';

export type Doc = {
  id: string;
  name: string;
  content: string;
  meta: { content_type: 'md' | 'html' };
};
export const docs: Record<string, Doc> = {};

export type Request = {
  method: string;
  url: string;
  params?: Record<string, unknown>;
  body?: Record<string, unknown>;
};
export const requests: Request[] = [];
/** what a test may change: how long an answer takes (ms), and the answer */
export const server = {
  latency: (_: Request): number | Promise<number> => 5,
  answer: (_: Request): unknown => undefined,
};

// what is saved is not kept in docs; a test that changes them is somebody else
// who writes, and there is another version
let version = 0;
const versions = new Map<string, { version: string; draft: string }>();
const respond = (r: Request): unknown => {
  if (r.url === '/api/v1/node/detail' && r.method === 'GET') {
    const doc = docs[String(r.params?.id)];
    if (!doc) return undefined;
    const draft = JSON.stringify([doc.name, doc.content]);
    if (versions.get(doc.id)?.draft !== draft)
      versions.set(doc.id, { version: `v${++version}`, draft });
    return { ...doc, version: versions.get(doc.id)!.version };
  }
  if (r.url === '/api/v1/node/detail' && r.method === 'PUT') {
    const last = versions.get(String(r.body?.id));
    if (last && (r.body?.name ?? r.body?.content) !== undefined)
      last.version = `v${++version}`;
    return { version: last?.version ?? `v${++version}`, changed: true };
  }
  if (r.url === '/api/v1/knowledge_base/list')
    return [{ id: 'kb1', name: '知识库' }];
  if (r.url === '/api/v1/app/detail') return { settings: {} };
  if (r.url === '/api/v1/node/list/group/nav') return [];
  return null;
};

// instances made with axios.create (the request clients) take this
const adapter: AxiosAdapter = async config => {
  const r: Request = {
    method: String(config.method).toUpperCase(),
    url: String(config.url).split('?')[0],
    params: config.params,
    body:
      typeof config.data === 'string' && config.data
        ? JSON.parse(config.data)
        : config.data,
  };
  requests.push(r);
  const latency = await server.latency(r);
  await new Promise(resolve => setTimeout(resolve, latency));
  return {
    data: server.answer(r) ?? { success: true, data: respond(r) },
    status: 200,
    statusText: 'OK',
    headers: {},
    config,
  };
};
axios.defaults.adapter = adapter;

// the blank test page has no storage of its own
const memory = new Map<string, string>();
Object.defineProperty(window, 'localStorage', {
  configurable: true,
  value: {
    getItem: (k: string) => (memory.has(k) ? memory.get(k)! : null),
    setItem: (k: string, v: string) => void memory.set(k, String(v)),
    removeItem: (k: string) => void memory.delete(k),
    clear: () => memory.clear(),
    key: (i: number) => [...memory.keys()][i] ?? null,
    get length() {
      return memory.size;
    },
  },
});
window.localStorage.setItem('kb_id', 'kb1');

// HTML the editor parses (with DOMParser) fails on FAIL_MARK
const parseFromString = DOMParser.prototype.parseFromString;
DOMParser.prototype.parseFromString = function (
  this: DOMParser,
  ...args: Parameters<DOMParser['parseFromString']>
) {
  if (String(args[0]).includes(FAIL_MARK))
    throw new Error('TECHNICAL_DETAIL parse failed');
  return parseFromString.apply(this, args);
} as typeof DOMParser.prototype.parseFromString;
