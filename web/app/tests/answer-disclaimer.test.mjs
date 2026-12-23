// Run with: node --test tests/answer-disclaimer.test.mjs
// The text under AI answers (it can be set in the admin console) and the
// notice of the upstream project, which stays whatever is set.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';

const appDir = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const read = rel => fs.readFileSync(path.join(appDir, rel), 'utf8');

const { outputText } = ts.transpileModule(
  read('src/utils/answerDisclaimer.ts'),
  { compilerOptions: { module: ts.ModuleKind.CommonJS } },
);
const mod = { exports: {} };
new Function('module', 'exports', outputText)(mod, mod.exports);
const { answerDisclaimer, UPSTREAM_NOTICE } = mod.exports;

test('WeCom answer page: the text of the bot, else of the knowledge base', () => {
  const site = { disclaimer_settings: { content: '以制度原文为准' } };
  assert.equal(
    answerDisclaimer({ disclaimer_content: '机器人的声明' }, site),
    '机器人的声明',
  );
  // the backend sends '' while the bot has none
  for (const bot of [undefined, null, {}, { disclaimer_content: ' ' }])
    assert.equal(answerDisclaimer(bot, site), '以制度原文为准');
  assert.equal(answerDisclaimer({ disclaimer_content: '' }, undefined), '');
  assert.match(
    read('src/views/h5Chat/index.tsx'),
    /answerDisclaimer\(appSetting, kbDetail\?\.settings\)/,
  );
});

test('every place with a changeable text also shows the upstream notice', () => {
  assert.equal(UPSTREAM_NOTICE, '本网站由 PandaWiki 提供技术支持');
  assert.match(
    read('src/views/h5Chat/index.tsx'),
    /copyright_info \|\|\s*UPSTREAM_NOTICE\}/,
  );
  for (const file of [
    'src/components/QaModal/index.tsx',
    'src/views/widget/index.tsx',
  ])
    assert.match(
      read(file),
      /copyright_info \|\|\s*'本网站由 PandaWiki 提供技术支持'/,
    );
});
