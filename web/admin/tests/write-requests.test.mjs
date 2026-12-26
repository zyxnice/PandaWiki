// Run: pnpm test (also run by the web app's workflow)
// Writes go through the request layer (src/request/httpClient.ts,
// src/request/pro/httpClient.ts), which keeps them from being carried out
// twice (src/request/writeGuard.ts). Every place in the admin console, the web
// app and the shared packages that can write without it must be listed in
// BYPASSES with the reason. A new one fails this test: use the request layer,
// or list it.
//
// Not found here: requests of third-party packages. The captcha widget's
// (@cap.js/widget) are sent by app/src/utils/captcha.ts, listed below.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';

const web = path.join(path.dirname(fileURLToPath(import.meta.url)), '../..');
const read = file => fs.readFileSync(path.join(web, file), 'utf8');

const CLIENT = 'the request layer itself: request() is wrapped in guardWrite';
const CLIENT_INSTANCE = 'the request layer itself: the instance pages use';
const SSE_CLIENT =
  'sends for the SSEClient places below: an answer read piece by piece has no result to share. One client has one stream: subscribing again ends the one before';
const ASK =
  'asking a question: onSearch does nothing while an answer is loading, and asking the same again is meant';
const AI_TEXT =
  'AI writing help: only returns text; a new one ends the one before';

// [file, the source line (its first 100 characters), why it is no problem]
const BYPASSES = [
  ['admin/src/request/httpClient.ts', 'import axios from "axios";', CLIENT],
  [
    'admin/src/request/httpClient.ts',
    'export default new HttpClient({ format: "json" }).request;',
    CLIENT_INSTANCE,
  ],
  ['admin/src/request/pro/httpClient.ts', 'import axios from "axios";', CLIENT],
  [
    'admin/src/request/pro/httpClient.ts',
    'export default new HttpClient({ format: "json" }).request;',
    CLIENT_INSTANCE,
  ],
  ['app/src/request/httpClient.ts', 'fetch(...fetchParams);', CLIENT],
  [
    'app/src/request/httpClient.ts',
    'export default new HttpClient({ baseUrl: process.env.TARGET }).request;',
    CLIENT_INSTANCE,
  ],
  ['app/src/request/pro/httpClient.ts', 'fetch(...fetchParams);', CLIENT],
  [
    'app/src/request/pro/httpClient.ts',
    'export default new HttpClient({ baseUrl: process.env.TARGET }).request;',
    CLIENT_INSTANCE,
  ],
  [
    'admin/src/utils/fileSession.ts',
    "fetch(`${window.__BASENAME__ || ''}/api/v1/file/session`, {",
    'the cookie that files are read with, given, renewed and dropped without anybody clicking (useFileSession, a timer, logging out): it has to outlive the page (keepalive), and failing must not show a message or lead to the login page. The same again gives the same cookie, nothing is created',
  ],
  ['admin/src/utils/fetch.ts', 'fetch(url, {', SSE_CLIENT],
  ['app/src/utils/fetch.ts', 'fetch(url, {', SSE_CLIENT],
  [
    'admin/src/request/nodeStream.ts',
    'new SSEClient<StreamSummaryEvent>({',
    'summary of one document: only returns text, it is saved by a request of its own; the button is disabled meanwhile',
  ],
  [
    'admin/src/pages/document/editor/edit/AIGenerate.tsx',
    'sseClientRef.current = new SSEClient<string>({',
    AI_TEXT,
  ],
  [
    'app/src/views/editor/edit/AIGenerate.tsx',
    'sseClientRef.current = new SSEClient<string>({',
    AI_TEXT,
  ],
  [
    'app/src/components/QaModal/AiQaContent.tsx',
    'sseClientRef.current = new SSEClient({',
    ASK,
  ],
  [
    'app/src/views/widget/AiQaContent.tsx',
    'sseClientRef.current = new SSEClient({',
    ASK,
  ],
  [
    'app/src/proxy.ts',
    'proxyRes = await fetch(targetUrl.toString(), fetchOptions);',
    'in production too, on the server: Caddy sends /share/* here, except for a few addresses such as asking a question. It forwards what the browser sent through the request layer. The headers have to pass both ways, or comments and feedback lose their protection (app/tests/write-guard.test.mjs)',
  ],
  [
    'app/src/utils/captcha.ts',
    'return fetch(one.endpoint + found[2], { ...init, signal: one.signal });',
    "the captcha widget's own requests (@cap.js/widget, given to it as CAP_CUSTOM_FETCH only to add the cancel of a timeout or stop). challenge only hands out a new challenge; redeem trades a solved one for a token, and the server drops the challenge as it reads it (go-cap GetChallenge), so the same again is refused and changes nothing. Nothing is sent again here: a retry starts with a new challenge",
  ],
  [
    'app/src/request/pro/otherCustomer.ts',
    'const xhr = new XMLHttpRequest();',
    'called nowhere; a file upload with progress, which fetch cannot report. Uploads are never merged by the request layer either',
  ],
];

const HTTP_LIBRARIES =
  /^(axios|ky|got|superagent|ofetch|undici|node-fetch|cross-fetch|isomorphic-fetch|jquery|@microsoft\/fetch-event-source|swr\/mutation)$/;
const GLOBALS = new Set(['fetch', 'XMLHttpRequest', 'sendBeacon', 'WebSocket']);
const GLOBAL_OBJECTS = /^(window|self|globalThis|global)$/;
const CLIENTS = /^(SSEClient|HttpClient|Request)$/;

const isText = node => !!node && ts.isStringLiteralLike(node);
const property = (object, name) =>
  object.properties.find(p => p.name?.getText() === name);

/** Whether the options of fetch() etc. say, for sure, that it is a read. */
function onlyReads(options, byDefault) {
  if (!options) return byDefault;
  if (!ts.isObjectLiteralExpression(options)) return false;
  if (options.properties.some(ts.isSpreadAssignment)) return false;
  const method = property(options, 'method');
  if (!method) return byDefault;
  return (
    ts.isPropertyAssignment(method) &&
    isText(method.initializer) &&
    /^(GET|HEAD)$/i.test(method.initializer.text)
  );
}

/** Whether the identifier only gives something a name, such as { fetch: 1 }. */
const isName = node =>
  node.parent.name === node &&
  [
    ts.isPropertyAssignment,
    ts.isPropertyDeclaration,
    ts.isMethodDeclaration,
    ts.isParameter,
    ts.isVariableDeclaration,
    ts.isFunctionDeclaration,
  ].some(is => is(node.parent));

/** The lines of a source file that can write without the request layer. */
function findBypasses(file, text) {
  const source = ts.createSourceFile(
    file,
    text,
    ts.ScriptTarget.Latest,
    true,
    file.endsWith('x') ? ts.ScriptKind.TSX : undefined,
  );
  const lines = text.split('\n');
  const found = [];
  const add = node => {
    const { line } = source.getLineAndCharacterOfPosition(node.getStart());
    found.push({ file, line: line + 1, code: lines[line].trim() });
  };
  const visit = node => {
    if (
      ts.isTypeNode(node) ||
      ts.isInterfaceDeclaration(node) ||
      ts.isTypeAliasDeclaration(node)
    )
      return;
    if (ts.isImportDeclaration(node) || ts.isExportDeclaration(node)) {
      const from = node.moduleSpecifier;
      const types = node.importClause?.isTypeOnly || node.isTypeOnly;
      if (from && !types && HTTP_LIBRARIES.test(from.text)) add(node);
      return;
    }
    if (ts.isCallExpression(node)) {
      const [first] = node.arguments;
      const loads =
        node.expression.kind === ts.SyntaxKind.ImportKeyword ||
        node.expression.getText() === 'require';
      if (loads && isText(first) && HTTP_LIBRARIES.test(first.text)) add(node);
    }
    if (ts.isNewExpression(node)) {
      const name = node.expression.getText();
      const [first, second] = node.arguments ?? [];
      const isRequest = name === 'Request';
      if (
        CLIENTS.test(name) &&
        // the SSEClient posts unless told otherwise
        !onlyReads(isRequest ? second : first, isRequest)
      )
        add(node);
    }
    if (ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) {
      const sends = ts.isJsxAttributes(node.attributes)
        ? node.attributes.properties.some(p =>
            /^(action|method)$/.test(p.name?.getText() ?? ''),
          )
        : false;
      if (node.tagName.getText() === 'form' && sends) add(node);
    }
    if (
      ts.isElementAccessExpression(node) &&
      isText(node.argumentExpression) &&
      GLOBALS.has(node.argumentExpression.text)
    )
      add(node);
    if (ts.isIdentifier(node) && GLOBALS.has(node.text) && !isName(node)) {
      const { parent } = node;
      const isMember =
        ts.isPropertyAccessExpression(parent) && parent.name === node;
      const callee = isMember ? parent : node;
      const call = callee.parent;
      const ofGlobal =
        !isMember ||
        node.text === 'sendBeacon' ||
        GLOBAL_OBJECTS.test(parent.expression.getText());
      const isRead =
        node.text === 'fetch' &&
        ts.isCallExpression(call) &&
        call.expression === callee &&
        !call.arguments.some(ts.isSpreadElement) &&
        onlyReads(call.arguments[1], true);
      if (ofGlobal && !isRead) add(node);
    }
    ts.forEachChild(node, visit);
  };
  visit(source);
  return found;
}

function sourceFiles() {
  const list = (dir, options) =>
    fs
      .readdirSync(path.join(web, dir), options)
      .map(file => `${dir}/${file.split(path.sep).join('/')}`)
      .filter(file => /\.(tsx?|jsx?|mjs|cjs)$/.test(file))
      .sort();
  const packages = fs
    .readdirSync(path.join(web, 'packages'))
    .map(name => `packages/${name}/src`)
    .filter(dir => fs.existsSync(path.join(web, dir)));
  return [
    ...['admin/src', 'app/src', ...packages].flatMap(dir =>
      list(dir, { recursive: true }),
    ),
    // the subdirectories hold third-party files
    ...['admin/public', 'app/public'].flatMap(dir => list(dir)),
  ];
}

test('every write that does not go through the request layer is listed', () => {
  const files = sourceFiles();
  assert.ok(files.length > 500, `only ${files.length} files found`);
  const left = [...BYPASSES];
  const unlisted = [];
  for (const file of files)
    for (const place of findBypasses(file, read(file))) {
      const i = left.findIndex(
        ([listed, code]) =>
          listed === file && code === place.code.slice(0, 100),
      );
      if (i === -1) unlisted.push(`${file}:${place.line} ${place.code}`);
      else left.splice(i, 1);
    }
  assert.deepEqual(
    unlisted,
    [],
    'a write that is not protected from being sent twice: use src/request, or list it in BYPASSES with the reason',
  );
  assert.deepEqual(
    left.map(([file, code]) => `${file} ${code}`),
    [],
    'listed but no longer found: remove it from BYPASSES',
  );
  for (const [file, , reason] of BYPASSES) assert.ok(reason, file);
});

test('the check finds the ways around the request layer, and no reads', () => {
  const count = code => findBypasses('x.tsx', code).length;
  for (const code of [
    `fetch('/a', { method: 'POST' })`,
    `fetch('/a', { method: "delete", body })`,
    `window.fetch('/a', { method })`,
    `globalThis['fetch']('/a')`,
    `fetch('/a', options)`,
    `fetch('/a', { ...options })`,
    `fetch(...args)`,
    `const send = fetch`,
    `call({ customFetch: fetch })`,
    `fetch(new Request('/a', { method: 'PUT' }))`,
    `new XMLHttpRequest()`,
    `navigator.sendBeacon('/a', data)`,
    `new WebSocket('/a')`,
    `import axios from 'axios'`,
    `import type { AxiosError } from 'axios'; import { post } from 'axios'`,
    `const axios = await import('axios')`,
    `const axios = require('axios')`,
    `export { default } from 'axios'`,
    `new SSEClient({ url: '/a' })`,
    `new SSEClient<string>({ url: '/a', method: 'POST' })`,
    `new HttpClient().request`,
    `const f = <form method='post' />`,
  ])
    assert.equal(count(code), 1, code);
  for (const code of [
    `fetch('/a')`,
    `fetch('/a', { headers })`,
    `window.fetch('/a', { method: 'GET' })`,
    `import type { AxiosError } from 'axios'`,
    `new SSEClient({ url: '/a', method: 'GET' })`,
    `new Request('/a')`,
    `let f: typeof fetch; type X = XMLHttpRequest`,
    `queue.fetch('/a', options)`,
    `const x = { fetch: 1 }`,
    `const f = <form onSubmit={submit} />`,
    `httpRequest({ path: '/a', method: 'POST' })`,
  ])
    assert.equal(count(code), 0, code);
});

test('all clients, and the templates they are generated from, use the guard', () => {
  for (const app of ['admin', 'app'])
    for (const file of [
      'src/request/httpClient.ts',
      'src/request/pro/httpClient.ts',
      'api-templates/http-client.ejs',
    ]) {
      const text = read(`${app}/${file}`);
      assert.match(text, /public request = <[^]*?guardWrite\(params, /, file);
      assert.match(text, /private send = async </, file);
      assert.match(
        text,
        /import \{\s*guardWrite,\s*noteResponse[^}]*\} from/,
        file,
      );
    }
  assert.equal(
    read('app/src/request/writeGuard.ts'),
    read('admin/src/request/writeGuard.ts'),
    'both front ends have the same writeGuard.ts',
  );
});

// "it will not be created twice" may only be said where the backend sees to
// it. That the documented routes are the protected ones is checked there
// (backend/server/http/idempotency_routes_test.go).
test('the routes sent with a key are those documented to accept one', () => {
  const { paths } = JSON.parse(read('../backend/docs/swagger.json'));
  const documented = Object.entries(paths).flatMap(([route, methods]) =>
    Object.entries(methods)
      .filter(([, { parameters = [] }]) =>
        parameters.some(p => p.name === 'Idempotency-Key'),
      )
      .map(([method]) => `${method.toUpperCase()} ${route}`),
  );
  const guard = read('admin/src/request/writeGuard.ts');
  const routes = guard.match(/ONCE_ROUTES = new Set\(\[([^\]]+)\]/)[1];
  assert.deepEqual(
    [...routes.matchAll(/'([^']+)'/g)].map(([, route]) => `POST ${route}`),
    documented.sort(),
  );
});
