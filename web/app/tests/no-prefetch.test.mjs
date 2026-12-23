// Run: node --test tests/no-prefetch.test.mjs
// The visit of a page is counted when it is asked for (src/proxy.ts). A
// next/link loads its page in advance as soon as it is on the screen, which
// was counted as well: "下一篇" had a visit without being opened. The proxy
// cannot tell such a request apart (Next removes its headers), so no link of
// the site may do that.
import assert from 'node:assert/strict';
import fs from 'node:fs';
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
