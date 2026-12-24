// Run: node --test tests/no-prefetch.test.mjs
// The visit of a page is counted when it is asked for (src/proxy.ts). A
// next/link loads its page in advance as soon as it is on the screen, which
// was counted as well: "下一篇" had a visit without being opened. The proxy
// cannot tell such a request apart (Next removes its headers), so no link of
// the site may do that. What the browser itself loads in advance
// (<link rel="prefetch">, e.g. added by an extension) says so and is not
// counted.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';

const src = fileURLToPath(new URL('../src', import.meta.url));
const files = fs
  .readdirSync(src, { recursive: true })
  .filter(name => /\.tsx?$/.test(name))
  .map(name => path.join(src, name));

/** the next/link elements of a file: their line, and whether they preload */
const linksOf = file => {
  const text = fs.readFileSync(file, 'utf8');
  const name = text.match(/import (\w+) from ['"]next\/link/)?.[1];
  if (!name) return [];
  // const StyledLink = styled(Link)…
  const wrapped = text.matchAll(/const (\w+) = styled\((\w+)\)/g);
  const names = [name];
  for (const [, wrapper, inner] of wrapped)
    if (inner === name) names.push(wrapper);
  const source = ts.createSourceFile(
    file,
    text,
    ts.ScriptTarget.Latest,
    true,
    ts.ScriptKind.TSX,
  );
  const found = [];
  const visit = node => {
    if (ts.isJsxOpeningLikeElement(node)) {
      // <Link …> or <Box component={Link} …>
      const attrs = Object.fromEntries(
        node.attributes.properties
          .filter(ts.isJsxAttribute)
          .map(a => [a.name.getText(), a.initializer?.getText() ?? 'true']),
      );
      if (
        names.includes(node.tagName.getText()) ||
        names.some(n => attrs.component === `{${n}}`)
      )
        found.push({
          at: `${path.relative(src, file)}:${source.getLineAndCharacterOfPosition(node.getStart()).line + 1}`,
          prefetch: attrs.prefetch,
        });
    }
    ts.forEachChild(node, visit);
  };
  visit(source);
  assert.ok(found.length, `${file}: no use of ${name} was found`);
  return found;
};

test('no page is loaded in advance: it would count as a visit', () => {
  const links = files.flatMap(linksOf);
  assert.ok(links.length >= 5, `${links.length} links`);
  assert.deepEqual(
    links.filter(link => link.prefetch !== '{false}'),
    [],
  );
  assert.deepEqual(
    files.filter(file =>
      /\brouter\.prefetch\(|rel=['"]prefetch|speculationrules/.test(
        fs.readFileSync(file, 'utf8'),
      ),
    ),
    [],
  );
});

test('a page the browser only loads in advance is no visit, opening it is one', async () => {
  const { NextRequest, NextResponse } = createRequire(import.meta.url)(
    'next/server',
  );
  let visits = 0;
  const modules = {
    'next/server': { NextResponse },
    uuid: { v4: () => 'session' },
    './request/ShareApp': {},
    '@/request/ShareApp': { getShareV1AppWebInfo: async () => ({}) },
    '@/request/ShareNode': {},
    '@/request/ShareStat': { postShareV1StatPage: () => (visits += 1) },
    '@/utils/tree': {},
    '@/utils': {
      getBasePath: () => '',
      parsePathname: pathname => {
        const [page, id] = pathname.split('/').filter(Boolean);
        return { page, id };
      },
    },
  };
  const { outputText } = ts.transpileModule(
    fs.readFileSync(path.join(src, 'proxy.ts'), 'utf8'),
    { compilerOptions: { module: ts.ModuleKind.CommonJS, target: 'es2022' } },
  );
  const mod = { exports: {} };
  new Function('module', 'exports', 'require', outputText)(
    mod,
    mod.exports,
    name => modules[name],
  );
  const visit = async headers => {
    visits = 0;
    const response = await mod.exports.proxy(
      new NextRequest('http://wiki.example.com/node/d3', { headers }),
    );
    assert.equal(response.status, 200);
    return visits;
  };
  // the headers of Chrome and Firefox
  const prefetch = { 'sec-purpose': 'prefetch', 'sec-fetch-dest': 'empty' };
  assert.equal(await visit({ ...prefetch, 'sec-fetch-mode': 'no-cors' }), 0);
  // opened or refreshed, opened from a link of the site, or by a browser that
  // sends none of these
  const open = { 'sec-fetch-mode': 'navigate', 'sec-fetch-dest': 'document' };
  assert.equal(await visit(open), 1);
  assert.equal(await visit({ rsc: '1', 'sec-fetch-mode': 'cors' }), 1);
  assert.equal(await visit({}), 1);
  // the browser prepares the page to open it, without asking again then
  for (const purpose of ['prefetch', 'prefetch;prerender'])
    assert.equal(await visit({ ...open, 'sec-purpose': purpose }), 1, purpose);
});
