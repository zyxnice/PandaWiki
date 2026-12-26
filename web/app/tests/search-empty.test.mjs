// Run with: node --test tests/search-empty.test.mjs
// Every search of the front end says so when it has nothing to list: the
// search dialog, the same in the widget, and the mobile catalog's filter. A
// failed search is not called "no results". The dialogs list documents that
// match apart from those that are only similar.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';

const appDir = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');

function load(file, require, React) {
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
  const mod = { exports: {} };
  new Function('module', 'exports', 'require', 'React', outputText)(
    mod,
    mod.exports,
    require,
    React,
  );
  return mod.exports;
}

// Runs one component without a DOM: hooks keep their state between calls of
// render(), elements stay { type, props }, components of other modules are
// not entered.
function mount(file, modules, props = {}) {
  const state = [];
  let at = 0;
  const hooks = {
    useState: initial => {
      const i = at++;
      if (!(i in state)) state[i] = initial;
      return [state[i], v => (state[i] = v)];
    },
    useMemo: fn => fn(),
    useEffect: () => {},
  };
  const React = {
    createElement: (type, p, ...children) => ({
      type,
      props: { ...p, children },
    }),
  };
  // any name of a module that is not given: a component of that name
  const other = () =>
    new Proxy(
      { __esModule: true, default: 'default' },
      { get: (t, name) => t[name] ?? (() => () => name) },
    );
  const require = name =>
    ({ react: { __esModule: true, default: React, ...hooks }, ...modules })[
      name
    ] ?? other();
  const component = load(file, require, React).default;
  const render = () => {
    at = 0;
    return component(props);
  };
  const all = el =>
    Array.isArray(el)
      ? el.flatMap(all)
      : el && typeof el === 'object' && el.props
        ? [el, ...all(el.props.children)]
        : [];
  const text = el =>
    Array.isArray(el)
      ? el.map(text).join('')
      : el && typeof el === 'object'
        ? text(el.props?.children)
        : typeof el === 'string' || typeof el === 'number'
          ? String(el)
          : '';
  return {
    find: match => all(render()).find(match),
    text: () => text(render()),
  };
}

const settle = () => new Promise(resolve => setTimeout(resolve, 20));
// what the captcha helper reads of the page
globalThis.window = { location: { origin: 'http://wiki' } };

for (const [file, request, call] of [
  [
    'src/components/QaModal/SearchDocContent.tsx',
    '@/request/ShareChatSearch',
    'postShareV1ChatSearch',
  ],
  [
    'src/views/widget/SearchDocContent.tsx',
    '@/request',
    'postShareV1ChatWidgetSearch',
  ],
]) {
  test(`search dialog: ${file}`, async () => {
    let answer;
    let solve = async () => ({ token: 't' });
    const view = mount(
      file,
      {
        '@/provider': { useStore: () => ({ kbDetail: {} }) },
        '@/hooks': { useBasePath: () => '' },
        '@/utils/getImagePath': { getImagePath: src => src },
        '@/utils/searchResults': load('src/utils/searchResults.ts'),
        '@ctzhian/ui': { message: { error: () => {} } },
        // the one helper every captcha goes through, with the widget stubbed
        '@/utils/captcha': load('src/utils/captcha.ts', name =>
          name === '@cap.js/widget'
            ? {
                __esModule: true,
                default: class {
                  solve() {
                    return solve();
                  }
                },
              }
            : undefined,
        ),
        [request]: { [call]: () => answer() },
      },
      { placeholder: '搜索' },
    );
    const search = async result => {
      answer = result;
      const input = () => view.find(el => el.props.onKeyDown);
      input().props.onChange({ target: { value: '词' } });
      input().props.onKeyDown({ key: 'Enter', preventDefault: () => {} });
      await settle();
      return view.text();
    };

    assert.doesNotMatch(view.text(), /暂无相关结果|搜索失败/);
    // the very first search failing used to leave the dialog blank
    const failed = () => Promise.reject({ success: false });
    assert.match(await search(failed), /搜索失败，请重试/);
    // null is what the API answers without results
    const none = await search(async () => ({ node_result: null }));
    assert.match(none, /暂无相关结果/);
    assert.doesNotMatch(none, /搜索失败/);
    const found = await search(async () => ({
      node_result: [{ node_id: '1', name: '文档一' }],
    }));
    assert.match(found, /共找到 1 个结果.*文档一/);
    assert.doesNotMatch(found, /暂无相关结果|搜索失败/);
    // after a search that worked: not "no results" either
    const again = await search(failed);
    assert.match(again, /搜索失败，请重试/);
    assert.doesNotMatch(again, /暂无相关结果|文档一/);
    solve = () => Promise.reject(new Error('captcha'));
    assert.match(
      await search(async () => ({ node_result: null })),
      /搜索失败，请重试/,
    );
    solve = async () => ({ token: 't' });

    // match: direct matches first and counted, then the similar documents
    const listed = (...results) =>
      search(async () => ({
        node_result: results.map(([name, match]) => ({
          node_id: name,
          name,
          match,
        })),
      }));
    const similar = [1, 2, 3, 4, 5, 6, 7].map(i => [`像${i}。`, 'related']);
    const both = await listed(
      ['中一。', 'direct'],
      similar[0],
      ['中二。', 'direct'],
      ...similar.slice(1),
    );
    assert.match(
      both,
      /找到 2 个直接匹配的结果.*中一。.*中二。.*可能相关.*像1。.*像7。/,
    );
    assert.doesNotMatch(both, /没有找到直接匹配|共找到|暂无相关结果/);
    const direct = await listed(['中一。', 'direct']);
    assert.match(direct, /找到 1 个直接匹配的结果.*中一。/);
    assert.doesNotMatch(direct, /可能相关|没有找到直接匹配/);
    // no direct match: says so, and lists five at most without a number
    const related = await listed(...similar);
    assert.match(
      related,
      /没有找到直接匹配，下面是可能相关的内容.*像1。.*像5。/,
    );
    assert.doesNotMatch(related, /像6|像7|共找到|\d 个|暂无相关结果/);
    assert.equal(related.match(/可能相关/g).length, 1);
    // a retrieval service that cannot tell: all as before
    const plain = await listed(...similar.map(([name]) => [name]));
    assert.match(plain, /共找到 7 个结果.*像1。.*像7。/);
    assert.doesNotMatch(plain, /直接匹配|可能相关/);
  });
}

test('mobile catalog filter', () => {
  const tree = [{ id: '1', name: '公开文档' }];
  const view = mount('src/views/node/CatalogH5.tsx', {
    '@/provider': { useStore: () => ({ tree, nodeList: tree }) },
    '@/utils': {
      filterTreeBySearch: (items, term) =>
        items.filter(it => it.name.includes(term.trim())),
    },
    '@/utils/tree': { addExpandState: items => ({ tree: items }) },
    ahooks: { useDebounce: value => value },
    'next/navigation': { useParams: () => ({}) },
    './CatalogFolder': { __esModule: true, default: 'CatalogFolder' },
  });
  const type = value =>
    view
      .find(el => el.props.placeholder === '搜索')
      .props.onChange({
        target: { value },
      });
  const items = () => !!view.find(el => el.type === 'CatalogFolder');
  assert.ok(items());
  assert.doesNotMatch(view.text(), /暂无相关结果/);
  type('zz');
  assert.ok(!items());
  assert.match(view.text(), /暂无相关结果/);
  type('公开');
  assert.ok(items());
  assert.doesNotMatch(view.text(), /暂无相关结果/);
  // an empty catalog is not a search without results
  tree.length = 0;
  type(' ');
  assert.doesNotMatch(view.text(), /暂无相关结果/);
});
