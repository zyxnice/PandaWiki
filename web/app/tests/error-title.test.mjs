// Run with: node --test tests/error-title.test.mjs
// The browser tab and the page say the same about an error of a document
// (src/utils/errorText.ts), and a document that is hidden from the reader
// looks exactly like one that does not exist: both answers have code 40004.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';

const appDir = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');

// a component of the page as its element: { type, props }
const React = {
  createElement: (type, props, ...children) => ({
    type,
    props: { ...props, children },
  }),
};
const textOf = el =>
  Array.isArray(el)
    ? el.map(textOf).join('')
    : el && typeof el === 'object'
      ? textOf(el.props.children)
      : typeof el === 'string'
        ? el
        : '';

function load(file, modules = {}) {
  const { outputText } = ts.transpileModule(
    fs.readFileSync(path.join(appDir, file), 'utf8'),
    {
      compilerOptions: {
        module: ts.ModuleKind.CommonJS,
        target: ts.ScriptTarget.ES2020,
        jsx: ts.JsxEmit.React,
        esModuleInterop: true,
      },
      fileName: file,
    },
  );
  const require = name => modules[name] ?? { __esModule: true, default: name };
  const mod = { exports: {} };
  new Function('module', 'exports', 'require', 'React', outputText)(
    mod,
    mod.exports,
    require,
    React,
  );
  return mod.exports;
}

const errorText = load('src/utils/errorText.ts');
const ErrorPage = load('src/components/error/index.tsx', {
  '@/utils/errorText': errorText,
  '@/provider': { useStore: () => ({ mobile: false }) },
}).default;

// what the tab and the page show when reading the document fails with err
async function shown(err) {
  const page = load('src/app/(pages)/(doc)/node/[id]/page.tsx', {
    '@/utils/errorText': errorText,
    '@/utils': { formatMeta: async meta => meta },
    '@/request/ShareNode': { getShareV1NodeDetail: () => Promise.reject(err) },
  });
  const props = { params: Promise.resolve({ id: 'x' }) };
  const meta = await page.generateMetadata(props, null);
  const doc = await page.default(props);
  const view = ErrorPage({ error: doc.props.error });
  return {
    title: meta.title,
    description: meta.description,
    page: textOf(view),
    image: view.props.children[0].props.src,
  };
}

test('the tab says what the page says', async () => {
  for (const [err, text] of [
    [{ code: 40003, message: 'Permission Denied' }, '无权限访问'],
    [{ code: 40004, message: 'Not Found' }, '页面不存在'],
    [{ code: 403 }, '当前网站已关闭访问'],
    [{ code: 500 }, '页面出错了'],
    [new Error('fetch failed'), '页面出错了'],
  ]) {
    const s = await shown(err);
    assert.equal(s.page, text);
    assert.equal(s.title, text);
    assert.equal(s.description, text);
  }
});

test('nothing about "no permission" when the answer is "not found"', async () => {
  const s = await shown({ code: 40004, message: 'Not Found' });
  assert.doesNotMatch(JSON.stringify(s), /无权/);
});

test('a document that can be read has its own title', async () => {
  const page = load('src/app/(pages)/(doc)/node/[id]/page.tsx', {
    '@/utils/errorText': errorText,
    '@/utils': { formatMeta: async meta => meta },
    '@/request/ShareNode': {
      getShareV1NodeDetail: async () => ({
        name: '标题',
        meta: { summary: '摘要' },
      }),
    },
  });
  assert.deepEqual(
    await page.generateMetadata({ params: Promise.resolve({ id: 'x' }) }, null),
    { title: '标题', description: '摘要' },
  );
});
