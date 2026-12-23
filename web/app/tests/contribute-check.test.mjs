// Run with: node --test tests/contribute-check.test.mjs (needs Chrome or
// Chromium; CHROME_BIN picks one). COUNT and SEED: more or other random
// documents for a local run.
// The check of contributions (@panda-wiki/ui/contributeCheck) against the
// page readers see (tests/pages/contribute-check.tsx): whatever the page
// shows that the original does not have must be reported, ordinary writing
// must not, and the check itself loads nothing.
import assert from 'node:assert/strict';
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
  EDITOR_OUTPUT,
  ORIGINAL,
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
    const script = await bundlePage('contribute-check.tsx', root, {
      'next/navigation': stubs,
      '@cap.js/widget': stubs,
    });
    const requests = { check: [], read: [] };
    /** calls check or read of the page, in several browsers when there is much to do */
    const run = async (name, samples) => {
      const size = Math.max(
        name === 'read' ? 200 : 2000,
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
              `${name}(${JSON.stringify(part)})`,
            ],
            requests[name],
          ),
        ),
      );
      if (name === 'read') return out.flat();
      for (const { kept } of out)
        assert.ok(kept, 'other editors keep their syntax');
      return out.flatMap(it => it.results);
    };

    /** every sample: what its page shows beyond the original is reported */
    const compare = async samples => {
      const originals = [
        ...new Map(samples.map(it => [it.before, { ...it, now: it.before }])),
      ];
      const [results, shown, before] = await Promise.all([
        run('check', samples),
        run('read', samples),
        run(
          'read',
          originals.map(([, it]) => it),
        ),
      ]);
      const known = new Map(originals.map(([key], i) => [key, before[i]]));
      const seen = { showing: 0, reported: 0, unreadable: 0 };
      for (const [i, sample] of samples.entries()) {
        const { failed, added } = results[i];
        if (failed) {
          seen.unreadable++;
          continue; // cannot be approved
        }
        if (added.length > 0) seen.reported++;
        const extra = (shown[i] ?? []).filter(
          it => !known.get(sample.before).includes(it.replace(' /wiki/', ' /')),
        );
        if (extra.length > 0) seen.showing++;
        for (const it of extra) {
          const [, type, path] = it.match(/^(\S+) (.*)$/s);
          const address = path.replace(/^\/wiki(?=\/static-file)/, '').trim();
          const reported = added.some(label =>
            type === 'style'
              ? /^样式|position:/.test(label)
              : address.startsWith('https://www.youtube-nocookie.com/')
                ? label.startsWith('内嵌页面')
                : label.includes(address.slice(0, 150)),
          );
          assert.ok(
            reported,
            `shows ${it}\nreports ${JSON.stringify(added)}\nfor ${JSON.stringify(sample.now)}`,
          );
        }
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
    });

    await t.test('ordinary writing passes', async () => {
      const examples = CODES.flatMap(code =>
        CODE_FORMS.map(form => md(form.replaceAll('@@', () => code))),
      );
      await nothingNew([
        ...examples,
        ...EDITOR_OUTPUT.map(it => html(it)),
        md('for (i=0; i<n; i++)，当 a<b 且 c > d 时，x<=5\n'),
        md('用 iframe、img 和 @click 都可以，邮箱 a@example.com\n'),
        md('见 <https://a.example/b?id=1&x=2> 和 https://a.example/?a=1\n'),
        md('| a | b |\n|:--|--:|\n| **粗** | ==亮== `<img>` |\n'),
        md('- [ ] a :smile:\n\n1. b\n\n$$\n\\frac{a}{b}\n$$\n\n~~删~~ H~2~O\n'),
        md('```ts title="a.ts"\nconst a = <img src={logo} />\n```\n'),
      ]);
    });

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
          // the page of a reader finds this definition the second time
          md('- ![x][r]\n\n- a\n\n  [r]: https://new.example/r.png\n'),
        ]);
        assert.deepEqual(
          results.map(it => it.added),
          [[], [], [], ['图片：https://new.example/r.png']],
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
        md('> '.repeat(20_000)),
        // brackets, code blocks and tags each take the editor minutes
        ...[
          '[a](b'.repeat(20_000),
          '```\na\n```\n\n'.repeat(100_000),
          '<b x=1>'.repeat(100_000),
        ].map(it => ({ ...md(it), limit: 1000 })),
      ]);
      assert.match(deep.failed, /RangeError/);
      for (const it of slow) {
        assert.match(it.failed, /timeout/);
        assert.ok(it.ms < 15_000, `${it.ms} ms`);
      }
    });

    await t.test('documents of the largest size', async () => {
      const section = i =>
        `## 第 ${i} 节\n\n${`一段说明，**加粗**、\`a<b\` 和 [链接](https://a.example/${i})。`.repeat(12)}\n\n- 甲\n- 乙\n  1. 丙\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n\`\`\`js\nconst a = ${i};\n\`\`\`\n\n`;
      const fill = part => {
        let text = '';
        for (let i = 0; Buffer.byteLength(text) < 2 ** 20; i++) text += part(i);
        return text;
      };
      const big = [
        md(fill(section)),
        html(
          fill(
            i =>
              `<h2>第 ${i} 节</h2><p>一段 <strong>说明</strong> <a href="https://a.example/${i}">链接</a></p><ul><li><p>甲</p></li></ul>`,
          ),
        ),
      ];
      const results = await Promise.all(big.map(it => run('check', [it])));
      for (const [i, [{ failed, added, ms }]] of results.entries()) {
        t.diagnostic(
          `1 MB of ${i ? 'HTML' : 'Markdown'}: ${Math.round(ms)} ms`,
        );
        assert.deepEqual({ failed, added }, { failed: '', added: [] });
      }
    });

    await t.test('checking loads nothing', () => {
      assert.deepEqual(requests.check, []);
      // the same documents do load something once they are shown
      assert.ok(requests.read.length > 100);
    });
  },
);
