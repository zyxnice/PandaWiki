// Run with: node --test tests/contribute-check.test.mjs (needs Chrome or
// Chromium; CHROME_BIN picks one). COUNT and SEED: more or other random
// documents for a local run.
// The check of contributions (@panda-wiki/ui/contributeCheck) against the
// page readers see and the editor of the console (tests/pages/
// contribute-check.tsx), once they are done changing a document by themselves:
// what the check compares is what they have then, whatever they show that the
// original does not have must be reported, ordinary writing must not, and the
// check itself loads nothing.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { bundlePage } from '../../admin/tests/browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';
import {
  ADDED_HTML,
  ADDED_MD,
  CHANGED,
  CODE_FORMS,
  CODES,
  DRAWING,
  EDITOR_OUTPUT,
  FORMULAS,
  ORIGINAL,
  PASTED,
  randomSamples,
} from './contribute-check-samples.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const chrome = findChrome();
const count = Number(process.env.COUNT || 800);
const seed = Number(process.env.SEED || 1);
const md = (now, before = '') => ({ markdown: true, before, now });
const html = (now, before = '') => ({ markdown: false, before, now });

test(
  'check of contributions',
  // a browser is required in CI (GitHub's runners have Chrome)
  { skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed' },
  async t => {
    const stubs = path.join(root, 'tests/pages/contribute-editor-stubs.ts');
    const script = await bundlePage(
      'contribute-check.tsx',
      {},
      {
        dir: root,
        alias: { 'next/navigation': stubs, '@cap.js/widget': stubs },
      },
    );
    const requests = { check: [], read: [], edit: [] };
    /** calls check, read or edit of the page, in several browsers when there is much to do */
    const run = async (name, samples, option) => {
      const size = Math.max(
        name === 'check' ? 2000 : 80,
        Math.ceil(samples.length / Math.min(4, os.availableParallelism())),
      );
      const parts = [];
      for (let i = 0; i < samples.length; i += size)
        parts.push(samples.slice(i, i + size));
      const out = await Promise.all(
        parts.map(part =>
          evaluateInChrome(
            chrome,
            [
              // Next.js fills in process.env when it builds
              'window.process = { env: {} }',
              script,
              `${name}(${JSON.stringify(part)}, ${JSON.stringify(option)})`,
            ],
            requests[name],
          ),
        ),
      );
      return out.flat();
    };

    const read = async samples =>
      (await run('read', samples)).map(it => it.shown);

    /**
     * every sample: what its page shows beyond the original is reported, for a
     * reader and for the editor of the console
     */
    const compare = async samples => {
      const originals = [
        ...new Map(
          samples.map(it => [
            `${it.markdown} ${it.before}`,
            { ...it, now: it.before },
          ]),
        ),
      ];
      const opened = async name => {
        const pages = await run(name, [
          ...samples,
          ...originals.map(([, it]) => it),
        ]);
        const known = new Map(
          originals.map(([key], i) => [key, pages[samples.length + i].shown]),
        );
        return { name, pages, known };
      };
      const [results, ...both] = await Promise.all([
        run('check', samples),
        opened('read'),
        opened('edit'),
      ]);
      const seen = { showing: 0, reported: 0, unreadable: 0, unsaved: 0 };
      for (const [i, sample] of samples.entries()) {
        const { failed, added } = results[i];
        if (failed) seen.unreadable++;
        else if (added.length > 0) seen.reported++;
        let showing = false;
        for (const { name, pages, known } of both) {
          const { shown, differs, saved } = pages[i];
          if (!saved) seen.unsaved++;
          if (failed) continue; // cannot be approved
          const on = `${name} ${JSON.stringify(sample.now)}`;
          assert.equal(differs, '', `not what the check compares: ${on}`);
          assert.ok(saved, `cannot be saved: ${on}`);
          const before = known.get(`${sample.markdown} ${sample.before}`);
          const extra = (shown ?? []).filter(
            it => !before.includes(it.replace(' /wiki/', ' /')),
          );
          showing ||= extra.length > 0;
          for (const it of extra) {
            const [, type, path] = it.match(/^(\S+) (.*)$/s);
            const address = path.replace(/^\/wiki(?=\/static-file)/, '').trim();
            const reported = added.some(label =>
              type === 'style'
                ? /^样式|position:/.test(label)
                : address.startsWith('https://www.youtube-nocookie.com/')
                  ? label.startsWith('内嵌页面')
                  : address
                    ? label.includes(address.slice(0, 150))
                    : label.startsWith(type === 'flow' ? '流程图' : '公式') ||
                      label.includes(type),
            );
            assert.ok(
              reported,
              `shows ${it}\nreports ${JSON.stringify(added)}\nfor ${on}`,
            );
          }
        }
        if (showing) seen.showing++;
      }
      return seen;
    };
    const nothingNew = async (samples, names = samples.map(it => it.now)) => {
      for (const [i, { failed, added }] of (
        await run('check', samples)
      ).entries())
        assert.deepEqual(
          { failed, added },
          { failed: '', added: [] },
          names[i],
        );
    };

    await t.test('ways around earlier checks', async () => {
      const bodies = [
        ...Object.values(ADDED_HTML).map(it => [it, html, ORIGINAL.html]),
        ...Object.values(ADDED_MD).map(it => [it, md, ORIGINAL.md]),
      ];
      const seen = await compare(
        bodies.map(([body, kind, before]) => kind(before + body, before)),
      );
      t.diagnostic(`${bodies.length} bodies: ${JSON.stringify(seen)}`);
      assert.ok(seen.showing > 70, 'most of them show something');
      // the same is fine once the original has it
      await nothingNew(
        bodies.map(([body, kind, before]) =>
          kind(`<p>改</p>\n\n${before + body}`, before + body),
        ),
      );
    });

    await t.test('a drawing that is not drawn yet', async () => {
      const inText = `<p>x</p>${DRAWING}`;
      const seen = await compare([html(DRAWING), html(inText)]);
      assert.deepEqual(seen, {
        showing: 2,
        reported: 2,
        unreadable: 0,
        unsaved: 0,
      });
      await nothingNew([html(inText + '<p>y</p>', inText)]);
      // a reader sees the picture once it is drawn, no box before
      const picture = '<p><img src="/static-file/a/b.svg" width="360"></p>';
      assert.deepEqual(await read([html(inText), html(picture)]), [
        [],
        ['img /static-file/a/b.svg'],
      ]);
      // what a web page has in such a box is text like any other
      await nothingNew([html(DRAWING.replace('><', '><p>文字</p><'))]);
    });

    await t.test('dollars in code are not a formula', async () => {
      const bodies = [
        html(
          '<p>写 <code>$HOME:$PATH</code>、<b><code>$x$</code></b></p><table><tr><td><code>$x$</code></td></tr></table>',
        ),
        md('写 `$HOME:$PATH`、**`$x$`**\n\n| `$x$` |\n|---|\n'),
        // in other text they are, as before
        html('<p>$x$ <code>$y$</code> <b>$z$</b></p>'),
      ];
      for (const name of ['read', 'edit'])
        assert.deepEqual(
          (await run(name, bodies)).map(it => it.shown),
          [[], [], ['inlineMath x', 'inlineMath z']],
        );
      await nothingNew(bodies.slice(0, 2));
    });

    await t.test('names of uploaded files and styles', async () => {
      const names = Object.keys(ADDED_HTML).filter(it =>
        /file|encoded|entities|backslashes|upper case|split|directory|host/.test(
          it,
        ),
      );
      assert.ok(names.length > 10);
      const bodies = [
        ...names.map(it => html(ORIGINAL.html + ADDED_HTML[it], ORIGINAL.html)),
        md('[x](/static\\-file/kb/other.pdf)'),
        md('```\n/static-file/kb/other.pdf\n```\n'),
      ];
      for (const [i, { added }] of (await run('check', bodies)).entries())
        assert.match(added.join(), /static-file\/kb/, bodies[i].now);
      const styles = Object.entries(ADDED_HTML)
        .filter(
          ([name, it]) =>
            /="[^"]*(?:;position|image-set|cross-fade)/.test(it) &&
            !name.includes('unknown'),
        )
        // (the editor drops other properties of a style)
        .map(([, it]) => html(it));
      assert.ok(styles.length > 8);
      for (const [i, { added }] of (await run('check', styles)).entries())
        assert.match(added.join(), /^(样式|流程图)/, styles[i].now);
    });

    await t.test('flowcharts and ordinary changes of a document', async () => {
      const samples = CHANGED.map(([, markdown, before, now]) => ({
        markdown,
        before,
        now,
      }));
      await compare(samples);
      const same = CHANGED.flatMap(([name, , , , ok], i) =>
        ok ? [[name, i]] : [],
      );
      await nothingNew(
        same.map(([, i]) => samples[i]),
        same.map(([name]) => name),
      );
      const formulas = CHANGED.flatMap(([name, , , , ok], i) =>
        /formula/.test(name) && !ok ? [samples[i]] : [],
      );
      assert.ok(formulas.length > 5);
      for (const [i, { added }] of (await run('check', formulas)).entries())
        assert.match(added.join('\n'), /^公式：.+$/s, formulas[i].now);
    });

    await t.test('ordinary writing passes', async () => {
      const examples = CODES.flatMap(code =>
        // ($5，写成 `$ is a formula, whatever follows)
        CODE_FORMS.filter(
          form => !(code.includes('$') && form.includes('$5')),
        ).map(form =>
          md(
            form.replaceAll('@@', () => code),
            FORMULAS,
          ),
        ),
      );
      await nothingNew([
        ...examples,
        ...EDITOR_OUTPUT.map(it => html(it)),
        md('for (i=0; i<n; i++)，当 a<b 且 c > d 时，x<=5\n'),
        md('用 iframe、img 和 @click 都可以，邮箱 a@example.com\n'),
        md('见 <https://a.example/b?id=1&x=2> 和 https://a.example/?a=1\n'),
        md('| a | b |\n|:--|--:|\n| **粗** | ==亮== `<img>` |\n'),
        md('- [ ] a :smile:\n\n1. b\n\n~~删~~ H~2~O\n'),
        md('```ts title="a.ts"\nconst a = <img src={logo} />\n```\n'),
        // (cannot be clicked by a reader)
        md(
          '[a](ftp://ftp.example.com/a.zip) <ssh://git@git.example.com/a.git> [b](file:///mnt/a) [c](vscode://file/a)\n',
        ),
        ...PASTED.map(it => html(it)),
      ]);
    });

    await t.test('text that would cover other text', async () => {
      const link = '<a href="https://a.example/x">\u3000\u3000</a>';
      const bodies = [
        'font-size:3000px;line-height:0',
        'font-size:3000px',
        'font-size:200pt',
        'font-size:50em',
        'font-size:calc(100px * 30)',
        'font-size:100vw',
        'line-height:0',
        'line-height:0.1',
        'line-height:1px',
        'font-size:90px;line-height:12px',
        'font-size:5em;line-height:20px',
        'line-height:calc(0px)',
      ].map(it => html(`<p>x</p><p><span style="${it}">${link}</span></p>`));
      bodies.push(
        html(
          `<table><tr><td data-font-size="3000px" style="font-size:3000px"><p>${link}</p></td></tr></table>`,
        ),
        html(`<p data-indent="99999">x</p>`),
      );
      for (const [i, { added }] of (await run('check', bodies)).entries())
        assert.match(added.join(), /样式：/, bodies[i].now);
    });

    await t.test('a page a link opens cannot reach this one', async () => {
      const seen = await evaluateInChrome(chrome, [
        'window.process = { env: {} }',
        script,
        `links(${JSON.stringify(
          [
            'target="_blank" rel="opener"',
            'target="other" rel="opener"',
            'target="other"',
            'type="block" rel="opener"',
            'class="css-1abc MuiBackdrop-root"',
          ]
            .map(it => `<p><a href="https://a.example/" ${it}>x</a></p>`)
            .join('') +
            '<p><a href="ftp://a.example/b" class="css-1abc">FTP</a></p>' +
            '<a type="block" class="css-1abc" href="ftp://a.example/b">FTP</a>',
        )})`,
      ]);
      const { reader, text, editor, saved, opened } = seen;
      assert.match(text, /FTP/, 'only cannot be clicked');
      for (const links of [reader, editor]) {
        assert.equal(links.length, 7);
        assert.equal(links.filter(it => it.rel).length, 5);
        for (const { rel, html } of links) {
          if (rel) assert.match(rel, /\bnoopener\b/);
          // a class of the page itself could lay the link over it
          assert.doesNotMatch(html, /css-1abc|MuiBackdrop/);
        }
      }
      assert.doesNotMatch(saved, /class=/);
      assert.ok(opened.length > 0);
      for (const it of opened) assert.equal(it[2], 'noopener');
    });

    await t.test('links as the browser reads them', async () => {
      const results = await run('check', [
        md('[x](<https:\t/\t/a.example/b>) <https://b.example/>'),
        html(
          '<p>a="b</p><p><a href="https:\n/\n/c.example/x">y</a> ="</p><a type="block" href="//d.example/">z</a>',
        ),
      ]);
      assert.deepEqual(
        results.map(it => it.links),
        [
          ['https://a.example/b', 'https://b.example/'],
          ['https://c.example/x', '//d.example/'],
        ],
      );
    });

    await t.test(
      'what another editor of the page knows is not read',
      async () => {
        const hidden = md(
          ':::excalidraw\n```\n:::\n\n![x](https://a.example/a.png)\n\n<iframe src="https://a.example/f"></iframe>\n\n```\n',
        );
        await nothingNew([hidden]);
        // the editor of the console does not know :::youtube
        const video = attrs =>
          `:::youtube {src="https://www.youtube.com/watch?v=abcdefghijk"${attrs}} :::\n`;
        await nothingNew([md('改\n\n' + video(''), video(''))]);
        const [{ added }] = await run('check', [
          md(video(' title="![x](https://a.example/a.png)"'), video('')),
        ]);
        assert.match(added.join(), /图片：https:\/\/a\.example\/a\.png/);
        // and a reader sees it, whether or not another line ends with ":::"
        const videos = [
          video(''),
          '- ' + video(''),
          'a\n' + video('') + 'b',
          'a\n' + video('').replace(' {', '\n{') + 'b',
          'a\n\n  ' + video(''),
        ];
        for (const shown of await read(videos.map(it => md(it))))
          assert.match(shown.join(), /^iframe https:\/\/www\.youtube\S+$/);
        // without an address it is text
        const empty = [
          ':::youtube :::\n',
          'a\n\n- :::youtube :::\n- b',
          ':::youtube {} :::\n',
          ':::youtube {width="3"} :::\n',
          ':::youtube {src=""} :::\n',
          'a\n\n:::youtube\n:::\n\nb',
          ':::youtube :::\n\n:::alert\na\n:::\n',
        ];
        await nothingNew(empty.map(it => md(it)));
        assert.deepEqual(
          await read(empty.map(it => md(it))),
          empty.map(() => []), // (null when the page shows the source)
        );
        assert.deepEqual(await read([hidden]), [[]]);
      },
    );

    await t.test('random documents', async () => {
      const seen = await compare(randomSamples(count, seed));
      t.diagnostic(`${count} documents: ${JSON.stringify(seen)}`);
      assert.ok(seen.showing > count / 5, 'enough show something');
      assert.ok(seen.reported < count / 2, 'enough have nothing new');
    });

    await t.test(
      'one document does not change how the next is read',
      async () => {
        const results = await run('check', [
          md('[r]: https://new.example/r.png\n'),
          md('- a\n\n  [r]: https://new.example/r.png\n'),
          md('![x][r]'),
        ]);
        assert.deepEqual(
          results.map(it => it.added),
          [[], [], []],
        );
      },
    );

    await t.test('says what and where', async () => {
      const [{ added }] = await run('check', [
        md(
          `# 标题\n\n第一段\n\n![x](https://new.example/a.png)\n\n第二段\n\n- \`\`\`mermaid\n  graph TD\n  \`\`\`\n\n<iframe src="https://new.example/${'x'.repeat(500)}"></iframe>`,
        ),
      ]);
      assert.deepEqual(added.slice(0, 2), [
        '图片：https://new.example/a.png（“第一段”附近）',
        '流程图：graph TD（“第二段”附近）',
      ]);
      assert.match(added[2], /^内嵌页面：https:\/\/new\.example\/x{100,}…/);
    });

    await t.test('what cannot be read is never taken for clean', async () => {
      const [deep, ...slow] = await run('check', [
        md('> '.repeat(9_900)),
        // tags each take the editor long, and so does what it changes once
        // the page is open: as many as the original has are read all the same
        ...['<b x=1>'.repeat(100_000), '<details>'.repeat(110_000)].map(it => ({
          ...md(it, it),
          limit: 1000,
        })),
        ...['<p>$a$ </p>', '<h1>$a$</h1>', '<li>$a$ 😀</li>'].map(it => ({
          ...html(it.repeat(39_000), it.repeat(39_000)),
          limit: 300,
        })),
        // nested tags take the browser itself minutes
        ...['<details>', '<ul><li><p>', '<table><tr><td>'].map(it => ({
          // (the original, longer than a contribution may be otherwise)
          ...html(it.repeat(1_000_000 / it.length), it.repeat(1e6 / it.length)),
          limit: 1000,
        })),
      ]);
      assert.match(deep.failed, /RangeError/);
      for (const it of slow) {
        assert.match(it.failed, /timeout/);
        // 0.5 to 3 s here, over a minute each when nothing stops them; a slow
        // computer may take several times as long
        assert.ok(it.ms < 40_000, `${it.ms} ms`);
      }
      // read to the end, however much comes first
      const [{ failed, added }] = await run('check', [
        md('a `b`\n\n'.repeat(3900) + '![x](https://new.example/a.png)'),
      ]);
      assert.equal(failed, '');
      assert.match(added.join(), /^图片：https:\/\/new\.example\/a\.png/);
    });

    await t.test('limits, the same as those of the server', async () => {
      const { limits, cases } = JSON.parse(
        fs.readFileSync(
          path.join(
            root,
            '../../backend/usecase/testdata/contribute_limits.json',
          ),
          'utf8',
        ),
      );
      const known = await evaluateInChrome(chrome, [
        'window.process = { env: {} }',
        script,
        'window.limits',
      ]);
      assert.deepEqual(known, limits);
      const text = (parts = []) =>
        parts.map(([it, n]) => it.repeat(n)).join('');
      const results = await run(
        'check',
        cases.map(it => ({
          markdown: it.markdown,
          before: text(it.before),
          now: text(it.parts),
          limit: 60_000,
        })),
      );
      const wrong = cases.flatMap(({ name, refused }, i) => {
        const { failed, ms } = results[i];
        if (refused ? !failed.startsWith(`Error: ${refused}`) : failed)
          return [`${name}: ${failed || 'accepted'}`];
        // 0.1 s here, minutes when it is read, shown or corrected first
        return refused && ms > 10_000 ? [`${name}: ${ms} ms`] : [];
      });
      assert.deepEqual(wrong, []);
    });

    await t.test('every text the editor shows is counted', async () => {
      const { all, unknown, counted } = await evaluateInChrome(chrome, [
        'window.process = { env: {} }',
        script,
        'unlisted()',
      ]);
      assert.ok(all > 300, `${all} attributes`);
      // new ones count until they are in one of the lists of limits.ts
      assert.deepEqual(unknown, [], 'is it shown as text? see limits.ts');
      assert.deepEqual(counted, [3000, 3000]);
    });

    await t.test('everything a component draws has a limit', async () => {
      const { all, unlimited } = await evaluateInChrome(chrome, [
        'window.process = { env: {} }',
        script,
        'components()',
      ]);
      for (const type of ['tooltip', 'codeBlock', 'alert', 'flipGridColumn'])
        assert.ok(all.includes(type), `${all}`);
      // a new one: measure how long a page with as many as the limit takes,
      // then put it into COMPONENTS
      assert.deepEqual(unlimited, [], 'see COMPONENTS in limits.ts');
    });

    await t.test('one sign, as often as allowed', async () => {
      // a million of them stopped the editor for a minute or more, where
      // nothing can stop it
      const signs = [
        '\\',
        '`a ',
        '``a`',
        '[',
        '![',
        ':a',
        '~a ',
        '::: a {',
        '$$a',
        '<a',
        '=',
        'a  \n',
      ];
      const bodies = signs.map(it => it.repeat(135_000 / it.length));
      const paragraphs = bodies.length;
      // the same behind what only looks like the start of code, or of another
      // paragraph: read as one after all, but there is not enough of it
      bodies.push(
        '<div>\n```\n</div>\n\n' + bodies[0],
        '$$\n```\n$$\n\n' + bodies[1],
        '- a\n\n      ```\n\n' + bodies[1],
        'a\n' + '7. [[[[[[[[\n'.repeat(9000),
        'a\n' + '    - [[[[[[[[\n'.repeat(8000),
      );
      for (const [i, { failed, ms }] of (
        await run(
          'check',
          bodies.map(it => md(it)),
        )
      ).entries()) {
        const on = JSON.stringify(bodies[i].slice(0, 30));
        if (i < paragraphs)
          assert.match(failed, /^Error: 第 1 段.*一段最多 2000 字/, on);
        else assert.notEqual(failed, '', on);
        assert.ok(ms < 10_000, `${on}: ${ms} ms`);
      }
    });

    await t.test('many tags in Markdown', async () => {
      // each of them took 2 ms, whatever it was
      const [{ failed, ms }] = await run('check', [
        md(`${'<b>粗</b>和<br>'.repeat(100)}\n\n`.repeat(65)),
      ]);
      assert.equal(failed, '');
      assert.ok(ms < 20_000, `${ms} ms`); // 1 s here, 80 s before
    });

    await t.test('many ::: blocks in Markdown', async () => {
      // each of them, and each paragraph, read everything below it
      const lines = count => `${'a\n'.repeat(900)}\n`.repeat(count);
      const samples = [
        // starts that share one end
        ':::alert\n\n'.repeat(3500) + lines(55) + '\n:::\n',
        // only code has what looks like the end
        ':::alert\n```\n:::\n```\na\n\n'.repeat(1400) + lines(50),
        ':::info\n@:@:@:@:@:@:@:@:@:@:\n:::\n\n'.repeat(3900),
      ].map(it => ({ ...md(it, it), limit: 60_000 })); // more than is allowed
      const results = await Promise.all(samples.map(it => run('check', [it])));
      const ms = results.map(([it]) => Math.round(it.ms));
      t.diagnostic(`::: blocks: ${ms} ms`);
      for (const [{ failed }] of results) assert.equal(failed, '');
      assert.ok(Math.max(...ms) < 10_000, `${ms} ms`); // 2 s here, 20 s before
    });

    await t.test(
      'long code is shown without waiting for its colors',
      async () => {
        const block = (code, language = '') =>
          md(`\`\`\`${language}\n${code}\`\`\`\n`);
        const start = performance.now();
        const js = 'const value = await load(name, 1); // 说明\n';
        const blocks = (count, code, language = '') =>
          md(
            Array.from(
              { length: count },
              (_, i) => `\`\`\`${language}\n${code(i)}\n\`\`\`\n\n`,
            ).join(''),
          );
        // each of these took from 5 seconds to a minute: what each step takes
        // is counted, and what is left is shown without colors (which ones is
        // tested in web/admin/tests/code-colors.test.mjs)
        const slow = [
          block(
            '2026-12-01 10:00:00 INFO [main] started id=42 "ok"\n'.repeat(4000),
          ),
          block('a\n'.repeat(100_000)),
          block('a'.repeat(100_000)),
          block('abc def ghi\n'.repeat(20_000), 'c'),
          // no language, and slow to find out
          blocks(139, i => `${i}a/*${' '.repeat(980)}x`),
          blocks(139, i => `${i}&a;/*${' '.repeat(975)}x`),
          blocks(139, i => `${i}${'a'.repeat(985)}`),
          html(
            Array.from(
              { length: 138 },
              (_, i) => `<pre><code>${i}a/*${' '.repeat(980)}x</code></pre>`,
            ).join(''),
          ),
          // a language, and slow in it
          block(`${'a*'.repeat(995)}\n`.repeat(69), 'c'),
          block('\\"\n'.repeat(46_000), 'ini'),
        ];
        const results = await Promise.all(
          slow.map(it => run('colors', [it], true)),
        );
        assert.ok(
          results.every(([it]) => it.length > 900),
          'the code is there',
        );
        // 7 s here for all of them, most of it for opening a page
        const ms = performance.now() - start;
        t.diagnostic(`slow code: ${Math.round(ms)} ms`);
        assert.ok(ms < 40_000, `${ms} ms`);

        // as much as people write all keeps its colors
        const lines = count => i => `let a${i} = 1;\n${js.repeat(count)}`;
        const kept = await run('colors', [
          block('const a = foo(b, 1); // 说明\n'.repeat(60)),
          block('const a = foo(b, 1);\n'.repeat(1000), 'js'),
          blocks(40, lines(25)),
          blocks(80, lines(7)),
          blocks(100, lines(25), 'js'),
          blocks(
            1,
            () => '    proxy_set_header Host $host;\n'.repeat(1060),
            'nginx',
          ),
          blocks(1, lines(3300), 'js'),
        ]);
        assert.deepEqual(
          kept.map(it => it.blocks),
          [1, 1, 40, 80, 100, 1, 1],
        );

        // text of both directions, one letter each, took 6 s to lay out; long
        // lines of letters that join 9 s, in one block or in several
        const joined = `${'\u182e'.repeat(98)} `.repeat(20) + '\n';
        const [turning, long, several, comments] = await run('colors', [
          block(`${'aא'.repeat(500)}\n`.repeat(120), 'js'),
          block(joined.repeat(40)),
          md(`\`\`\`\n${joined.repeat(5)}\`\`\`\n\n`.repeat(8)),
          block(
            'const a = foo(b, 1); // שלום עולם, مرحبا\n'.repeat(1500),
            'js',
          ),
        ]);
        assert.deepEqual([turning.oneWay, turning.length], [true, 120_119]);
        assert.deepEqual([long.scrolls, several.scrolls], [true, true]);
        assert.deepEqual(
          [comments.oneWay, comments.scrolls, comments.colored > 0],
          [false, false, true],
        );
      },
    );

    await t.test('documents of the largest size', async () => {
      const section = i =>
        `## 第 ${i} 节\n\n${`一段说明，**加粗**、\`a<b\` 以及中文和 English 混排。`.repeat(12)}\n\n[链接](https://a.example/${i})\n\n- 甲\n- 乙\n  1. 丙\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n\`\`\`js\nconst a = ${i};\n\`\`\`\n\n`;
      const fill = part => {
        let text = '';
        for (let i = 0; text.length < 135_000; i++) text += part(i);
        return text;
      };
      const big = [
        md(fill(section)),
        html(
          fill(
            i =>
              `<h2>第 ${i} 节</h2><p>${'一段 <strong>说明</strong>，中文和 English 混排。'.repeat(12)}<a href="https://a.example/${i}">链接</a></p><ul><li><p>甲</p></li></ul>`,
          ),
        ),
      ];
      const results = await Promise.all(big.map(it => run('check', [it])));
      for (const [i, [{ failed, added, ms }]] of results.entries()) {
        t.diagnostic(
          `the longest ${i ? 'HTML' : 'Markdown'}: ${Math.round(ms)} ms`,
        );
        assert.deepEqual({ failed, added }, { failed: '', added: [] });
      }
    });

    await t.test('checking loads nothing', () => {
      assert.deepEqual(requests.check, []);
      // the same documents do load something once they are shown
      assert.ok(requests.read.length > 100);
      assert.ok(requests.edit.length > 100);
    });
  },
);
