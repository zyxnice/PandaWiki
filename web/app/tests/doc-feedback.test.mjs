// Run with: node --test tests/doc-feedback.test.mjs (the dialog needs Chrome
// or Chromium; CHROME_BIN picks one).
// Feedback on a document: off unless the knowledge base turned it on, only
// on documents, the text and its limits, and what is sent (a JSON body with
// a captcha, no pictures). A key pressed right after the dialog closed does not
// open it again.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const appDir = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const read = rel => fs.readFileSync(path.join(appDir, rel), 'utf8');

function load(rel, modules = {}) {
  const { outputText } = ts.transpileModule(read(rel), {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2020,
      esModuleInterop: true,
    },
  });
  const mod = { exports: {} };
  new Function('module', 'exports', 'require', outputText)(
    mod,
    mod.exports,
    name => modules[name],
  );
  return mod.exports;
}

const {
  DOC_FEEDBACK_MAX,
  docFeedbackContent,
  docFeedbackEnabled,
  docFeedbackProblem,
} = load('src/utils/docFeedback.ts');

test('the entry is hidden unless the switch is on, and on folders', () => {
  assert.equal(
    docFeedbackEnabled({ document_feedback_is_enabled: true }, 2),
    true,
  );
  for (const settings of [
    undefined,
    null,
    {},
    { document_feedback_is_enabled: false },
    { document_feedback_is_enabled: 'false' },
  ])
    assert.equal(docFeedbackEnabled(settings, 2), false);
  assert.equal(
    docFeedbackEnabled({ document_feedback_is_enabled: true }, 1),
    false,
  );
  // the document page asks it
  assert.match(
    read('src/views/node/DocContent.tsx'),
    /\{docFeedbackEnabled\(kbDetail\?\.settings, info\.type\) && \(\s*<DocFeedback /,
  );
});

test('the picked type and the text become one plain text', () => {
  assert.equal(
    docFeedbackContent('内容有误', ' 第 3 步\n不对 '),
    '【内容有误】第 3 步\n不对',
  );
  assert.equal(docFeedbackContent('看不懂', '  '), '【看不懂】');
  assert.equal(docFeedbackContent('', '只有说明'), '只有说明');
  assert.equal(docFeedbackContent('', ' \n '), '');
});

test('nothing to send, or too long: said before sending', () => {
  assert.match(docFeedbackProblem('', '建议'), /请选择问题类型或填写说明/);
  assert.equal(docFeedbackProblem('【看不懂】', ''), '');
  // counted in characters like the backend: 1000 emoji fit
  assert.equal(docFeedbackProblem('😀'.repeat(DOC_FEEDBACK_MAX), ''), '');
  assert.match(
    docFeedbackProblem('字'.repeat(DOC_FEEDBACK_MAX + 1), ''),
    /反馈内容不能超过 1000 字/,
  );
  assert.match(
    docFeedbackProblem('字', '字'.repeat(DOC_FEEDBACK_MAX + 1)),
    /修改建议不能超过 1000 字/,
  );
});

test('sent as JSON with the captcha, no picture upload', async () => {
  const calls = [];
  const { postDocumentFeedback } = load('src/request/documentFeedback.ts', {
    './httpClient': {
      __esModule: true,
      default: params => calls.push(params),
      ContentType: { Json: 'application/json' },
    },
  });
  const body = {
    node_id: 'n1',
    content: '【内容有误】',
    correction_suggestion: '',
    captcha_token: 'token',
  };
  postDocumentFeedback(body);
  assert.deepEqual(calls, [
    {
      path: '/share/pro/v1/document/feedback',
      method: 'POST',
      body,
      type: 'application/json',
      format: 'json',
    },
  ]);
  const dialog = read('src/views/node/components/DocFeedback.tsx');
  assert.match(dialog, /captcha_token: token/);
  assert.doesNotMatch(dialog, /type=['"]file|upload|dangerouslySetInnerHTML/i);
});

const chrome = findChrome();
test(
  'Enter or Space right after the dialog closed does not open it again',
  // a browser is required in CI (GitHub's runners have Chrome)
  { skip: !chrome && !process.env.CI && 'no Chrome or Chromium installed' },
  async () => {
    const r = await evaluateInChrome(chrome, [
      await bundlePage('doc-feedback.tsx', {
        '@cap.js/widget':
          "export default class { solve = async () => ({ token: 't' }) }",
        '@/request/documentFeedback':
          'export const postDocumentFeedback = async () => {};',
        // an empty page has no cookies
        'js-cookie': 'export default { set() {} };',
      }),
      'window.docFeedback',
    ]);
    const closed = { opened: true, focus: true, open: false };
    assert.deepEqual(r.cancelled, closed);
    assert.deepEqual(r.cancelledSpace, closed);
    assert.deepEqual(r.sent, closed);
    // the button works with the keyboard a moment later
    assert.deepEqual(r.later, { ...closed, open: true });
  },
);
