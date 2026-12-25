// Run: pnpm test. Colors of code (web/patches/@tiptap__extension-code-block-lowlight):
// finding out the language and highlighting share an amount of time for each
// document. What is left without is shown without colors, and editing does
// not change it. The clock is ours: it goes on by what each step is said to
// take, so nothing here depends on how fast the computer is.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import test from 'node:test';
import { pathToFileURL } from 'node:url';

const tiptap = createRequire(
  createRequire(import.meta.url).resolve('@ctzhian/tiptap'),
);
const read = file => import(pathToFileURL(file));
const { all, createLowlight } = await read(tiptap.resolve('lowlight'));

const NAME = '@tiptap/extension-code-block-lowlight';
/** the same package twice: what import gets, and what require gets */
const builds = {
  js: Object.assign(
    {},
    ...(await Promise.all(
      [NAME, '@tiptap/core', '@tiptap/pm/state'].map(name =>
        read(tiptap.resolve(name).replace(/\.cjs$/, '.js')),
      ),
    )),
  ),
  cjs: { ...tiptap('@tiptap/core'), ...tiptap('@tiptap/pm/state') },
};
{
  // the package itself does not find its default export under Node
  const module = { exports: {} };
  const from = createRequire(tiptap.resolve(NAME));
  new Function(
    'require',
    'module',
    'exports',
    fs.readFileSync(tiptap.resolve(NAME), 'utf8'),
  )(
    name =>
      name === '@tiptap/extension-code-block' ? from(name).default : from(name),
    module,
    module.exports,
  );
  Object.assign(builds.cjs, module.exports);
}

const now = performance.now;
let clock = 0;
let calls = 0;

/**
 * An editor with these blocks of code.
 * @param cost ms for highlighting some code as a language
 */
function open(
  build,
  blocks,
  { cost = () => 1, lowlight, languages = all } = {},
) {
  if (!lowlight) {
    lowlight = createLowlight(languages);
    const { highlight } = lowlight;
    lowlight.highlight = (language, text, options) => {
      if (!text) return highlight(language, text, options);
      if (!language.startsWith('pandawiki')) {
        calls++;
        clock += cost(language, text);
      }
      return highlight(language, text, options);
    };
  }
  const { CodeBlockLowlight, EditorState, Node, getSchema } = builds[build];
  const extension = CodeBlockLowlight.configure({ lowlight });
  const schema = getSchema([
    Node.create({ name: 'doc', topNode: true, content: 'block+' }),
    Node.create({ name: 'text', group: 'inline' }),
    extension,
  ]);
  const type = schema.nodes.codeBlock;
  const [plugin] = extension.config.addProseMirrorPlugins
    .call({ name: 'codeBlock', options: extension.options, parent: undefined })
    .slice(-1);
  const make = ([text, language = null]) =>
    type.create({ language }, text ? schema.text(text) : null);
  const state = EditorState.create({
    doc: schema.node('doc', null, blocks.map(make)),
    plugins: [plugin],
  });
  return { state, plugin, lowlight, make };
}

/** how many pieces of each block have a color */
function colors({ state, plugin }) {
  const set = plugin.getState(state);
  const out = [];
  state.doc.forEach((node, at) =>
    out.push(set.find(at, at + node.nodeSize).length),
  );
  return out;
}
/** text and class of the colored pieces of a block */
function pieces({ state, plugin }, index) {
  let [at, i] = [0, 0];
  state.doc.forEach((_, offset) => {
    if (i++ === index) at = offset;
  });
  return plugin
    .getState(state)
    .find(at, at + state.doc.child(index).nodeSize)
    .map(it => [state.doc.textBetween(it.from, it.to), it.type.attrs.class]);
}
const type = (it, index, text, offset = 0) => {
  let at = 1 + offset;
  for (let i = 0; i < index; i++) at += it.state.doc.child(i).nodeSize;
  return { ...it, state: it.state.apply(it.state.tr.insertText(text, at)) };
};
const spent = make => {
  const [start, before] = [clock, calls];
  const it = make();
  return { it, ms: clock - start, calls: calls - before };
};
const code = i => `const a${i} = await load("x"); // 说明\n`;
const LANGUAGES = Object.keys(all).length;

for (const build of Object.keys(builds)) {
  test(`colors of code share an amount of time (${build})`, async t => {
    performance.now = () => clock;
    t.after(() => (performance.now = now));

    await t.test('finding out the language stops when it is used up', () => {
      const blocks = Array.from({ length: 100 }, (_, i) => [code(i)]);
      const { it, ms } = spent(() =>
        open(build, blocks, { cost: () => 99 / LANGUAGES }),
      );
      const shown = colors(it);
      assert.equal(
        shown.findIndex(n => !n),
        12,
        `${shown}`,
      );
      assert.ok(shown.slice(13).every(n => n === 0));
      assert.ok(ms >= 1200 && ms < 1210, `${ms} ms`);
      // not even one block is gone through to its end
      const slow = spent(() =>
        open(build, [[code(1)], [code(2), 'js']], { cost: () => 100 }),
      );
      assert.deepEqual(colors(slow.it), [0, 0]);
      assert.ok(slow.ms < 1300, `${slow.ms} ms`);
    });

    await t.test('and so does highlighting', () => {
      const blocks = Array.from({ length: 30 }, (_, i) => [code(i), 'js']);
      const { it, ms } = spent(() => open(build, blocks, { cost: () => 100 }));
      assert.deepEqual(
        colors(it).map(n => n > 0),
        blocks.map((_, i) => i < 12),
      );
      assert.ok(ms <= 1300, `${ms} ms`);
    });

    await t.test('enough time: everything has its colors', () => {
      const blocks = [
        ...Array.from({ length: 180 }, (_, i) => [code(i).repeat(7)]),
        [code(1).repeat(3000), 'js'],
      ];
      const it = open(build, blocks, { cost: () => 0 });
      assert.ok(colors(it).every(n => n > 0));
    });

    await t.test('a change highlights only the code that changed', () => {
      const blocks = Array.from({ length: 30 }, (_, i) => [code(i)]);
      let it = open(build, blocks, { cost: () => 100 / LANGUAGES });
      const before = colors(it);
      for (let i = 0; i < 40; i++) {
        const step = spent(() => type(it, 3, 'b', 6));
        it = step.it;
        assert.ok(step.calls <= LANGUAGES, `${step.calls} calls`);
        assert.deepEqual(colors(it), before);
      }
      // code without colors is not tried again
      const step = spent(() => type(it, 20, 'b', 6));
      assert.equal(step.calls, 0);
      assert.deepEqual(colors(step.it), before);
      // and neither is any of it when the document is opened again
      const again = spent(() => open(build, blocks, { lowlight: it.lowlight }));
      assert.ok(again.calls <= 2 * LANGUAGES, `${again.calls} calls`);
    });

    await t.test('slow code keeps its colors while it is edited', () => {
      for (const language of [undefined, 'js']) {
        const cost = () => (language ? 400 : 400 / LANGUAGES);
        let it = open(build, [[code(1), language]], { cost });
        const before = pieces(it, 0);
        assert.ok(before.length > 2);
        // in a word, between two, at the start and at the end
        const end = code(1).length + 6;
        for (const [text, at] of [
          ['bc', 2],
          [' d ', 5],
          ['x', 0],
          ['y', end],
        ]) {
          const step = spent(() => type(it, 0, text, at));
          it = step.it;
          assert.equal(step.calls, 0);
          const plain = list => list.map(([, name]) => name);
          assert.deepEqual(plain(pieces(it, 0)), plain(before));
        }
        assert.equal(pieces(it, 0)[0][0], 'xcobcn d st');
      }
    });

    await t.test('an editor opened later does not get old colors', () => {
      // a comment from the start on: what was code before is part of it
      const text = code(1).repeat(4);
      for (const [language, cost, after] of [
        ['js', 400, 400],
        [undefined, 400 / LANGUAGES, 400 / LANGUAGES],
        // stopped: no colors at all when it is opened
        [undefined, 40 / LANGUAGES, 5000 / LANGUAGES],
      ]) {
        const slow = { cost: (_, it) => (it.startsWith('/*') ? after : cost) };
        const now = [['/*' + text, language]];
        const edited = type(open(build, [[text, language]], slow), 0, '/*');
        const old = pieces(edited, 0);
        assert.ok(old.length > 8, `${old}`);
        const { lowlight } = edited;
        const step = spent(() => open(build, now, { lowlight }));
        assert.ok(step.calls > 0);
        assert.deepEqual(pieces(step.it, 0), pieces(open(build, now, slow), 0));
        assert.notDeepEqual(pieces(step.it, 0), old);
        // known from now on
        assert.equal(spent(() => open(build, now, { lowlight })).calls, 0);
        // and what is like it is not taken for it after a change
        const other = [[text, language]];
        assert.deepEqual(
          pieces(open(build, other, { lowlight }), 0),
          pieces(open(build, other, slow), 0),
        );
      }
    });

    await t.test('other text gets its own colors', () => {
      const it = open(build, [['a'.repeat(50), 'js']], { cost: () => 5000 });
      assert.deepEqual(colors(it), [0]);
      const slow = open(build, [[code(1), 'js']], { cost: () => 5000 });
      const { schema } = slow.state;
      const other = slow.make(['SELECT 1 FROM t', 'sql']);
      const state = slow.state.apply(
        slow.state.tr.replaceWith(0, slow.state.doc.content.size, other),
      );
      assert.ok(schema && colors({ ...slow, state })[0] > 0);
    });

    await t.test('trying languages inside of others stops as well', () => {
      // each look at the clock takes 1 ms. Without a stop there are three
      // times as many for every two more of these: it would never end
      let looks = 0;
      performance.now = () => (looks++, clock++);
      const scripts = '<script>1'.repeat(40);
      for (const [text, language] of [
        [scripts, 'xml'],
        [scripts.repeat(30), 'xml'], // in parts
        [scripts], // and to find out the language
        ['html`' + scripts, 'js'],
      ]) {
        looks = 0;
        const it = open(build, [
          [text, language],
          [code(1), 'js'],
        ]);
        assert.ok(looks > 1000 && looks < 3000, `${looks} looks`);
        assert.deepEqual(colors(it), [0, 0]);
      }
      // a few levels are no problem, and neither is what comes after them
      const it = open(build, [
        ['<script>1'.repeat(4), 'xml'],
        [code(1), 'js'],
      ]);
      assert.ok(colors(it).every(n => n > 0));
      performance.now = () => clock;
    });

    await t.test('code in code does not add up', () => {
      // a class for every level was megabytes for one line, and the page
      // took minutes; the length of all classes tells, whatever the computer
      const lines = unit => (unit.repeat(1900 / unit.length) + '\n').repeat(3);
      const nested = {
        rust: 'a0/*/*/*',
        python: 'f"{',
        js: '`${',
        bash: '"$(',
        ruby: '"#{',
        swift: '"\\(',
        kotlin: '"${',
        scss: 'a{',
        xml: '<a b="',
        markdown: '> *_',
      };
      for (const [language, unit] of Object.entries(nested)) {
        const text = lines(unit);
        const it = open(build, [[text, language]], { cost: () => 0 });
        const names = pieces(it, 0).map(([, name]) => name);
        for (const name of names) {
          const all = name.split(' ');
          assert.equal(new Set(all).size, all.length, `${language}: ${name}`);
        }
        const length = names.join('').length;
        assert.ok(length < 40 * text.length, `${language}: ${length} letters`);
      }
      // two languages, or two kinds of code, in turns
      const lowlight = createLowlight(all);
      const kinds = Array.from({ length: 80 }, (_, i) => `kind${i}`);
      lowlight.register('deep', () => {
        const inside = [...kinds]
          .reverse()
          .reduce(
            (contains, scope) => [{ scope, begin: /\(/, end: /\)/, contains }],
            [],
          );
        return { contains: inside };
      });
      const deep = 'a('.repeat(80) + 'x' + ')b'.repeat(80);
      const shown = pieces(open(build, [[deep, 'deep']], { lowlight }), 0);
      assert.equal(shown.map(([text]) => text).join(''), deep.slice(1, -1));
      const levels = shown.map(([, name]) => name.split(' ').length);
      // what is deeper than 50 has the color of that level, in one piece
      assert.equal(Math.max(...levels), 50);
      assert.equal(levels.filter(n => n === 50).length, 1);
      assert.match(shown[49][1], /^hljs-kind0 .*hljs-kind49$/);
      assert.match(shown[49][0], /^\(a\(.*x.*\)b\)$/);
    });

    await t.test(
      'there are not more colored pieces than a page can show',
      () => {
        // as dense as code gets: a document of the largest size has all colors
        const dense = i => `a${i}=[${'1,"b",'.repeat(150)}2];\n`;
        const large = Array.from({ length: 140 }, (_, i) => [dense(i), 'js']);
        assert.ok(large.map(([text]) => text).join('').length > 125_000);
        const whole = colors(open(build, large, { cost: () => 0 }));
        assert.ok(
          whole.every(n => n > 300),
          `${whole}`,
        );
        const sum = list => list.reduce((a, b) => a + b, 0);
        assert.ok(sum(whole) > 40_000);
        // more than that: the rest is shown without, also the same code again
        const sums = i => `a${i}=${'1+'.repeat(300)}1;\n`;
        for (const text of [sums, () => sums(0)]) {
          const blocks = Array.from({ length: 360 }, (_, i) => [text(i), 'js']);
          const it = open(build, blocks, { cost: () => 0 });
          const shown = colors(it);
          const first = shown.indexOf(0);
          assert.ok(first > 300 && first < 350, `${first}`);
          assert.ok(sum(shown) <= 100_000 && sum(shown) > 99_000);
          // and an edit does not move that
          assert.deepEqual(
            colors(type(it, 0, ' ', 2)).map(n => n > 0),
            shown.map(n => n > 0),
          );
        }
        // long names of classes count as well
        const lowlight = createLowlight(all);
        const scope = 'k'.repeat(995);
        lowlight.register('long', () => ({
          contains: [{ scope, begin: /x/ }],
        }));
        const long = Array.from({ length: 50 }, (_, i) => [
          'x '.repeat(100) + i,
          'long',
        ]);
        const shown = colors(open(build, long, { lowlight }));
        assert.deepEqual(shown, [...Array(40).fill(100), ...Array(10).fill(0)]);
      },
    );

    await t.test('long code is highlighted in parts as at once', () => {
      const jsx = `export const A = () => {\n  /* ${'a\n'.repeat(700)} */\n  return (\n    <>\n${'      <Row\n        name="x"\n        n={1}>\n        <b>t</b>\n      </Row>\n'.repeat(60)}    </>\n  );\n};\n`;
      const plain = createLowlight(all).highlight('js', jsx);
      const flat = (node, names = []) =>
        node.type === 'text'
          ? [[node.value, names.join(' ')]]
          : node.children.flatMap(it =>
              flat(it, [...names, ...(node.properties?.className ?? [])]),
            );
      const want = flat(plain).filter(([, name]) => name);
      // with time for larger and larger parts
      assert.deepEqual(
        pieces(open(build, [[jsx, 'js']], { cost: () => 0 }), 0),
        want,
      );
      // stopped in the middle of a part that is slow
      let part = 0;
      const { it, ms } = spent(() => {
        const { highlight, ...rest } = createLowlight(all);
        rest.register('slow', () => ({
          contains: [
            { begin: /x/, 'on:begin': () => void (part++, (clock += 100)) },
          ],
        }));
        return open(build, [['x\n'.repeat(5000), 'slow']], {
          lowlight: { ...rest, highlight },
        });
      });
      assert.deepEqual(colors(it), [0]);
      assert.ok(part <= 500, `${part} steps, ${ms} ms`);
    });
  });
}
