// Run with: node --test tests/copy-protection.test.mjs
// Copy protection covers only document bodies and AI answers: the visitor's
// own inputs are never blocked, and in "disabled" mode every copy path of the
// protected text (selection, code buttons, answer buttons) is closed.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';

const appDir = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const read = rel => fs.readFileSync(path.join(appDir, rel), 'utf8');

function load(rel) {
  const { outputText } = ts.transpileModule(read(rel), {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2020,
    },
  });
  const mod = { exports: {} };
  new Function('module', 'exports', outputText)(mod, mod.exports);
  return mod.exports;
}

const cp = load('src/utils/copyProtection.ts');
const HREF = 'https://wiki.example.org/node/1';
const SUFFIX = `\n\n-----------------------------------------\n内容来自 ${HREF}`;

// --- tiny DOM stand-ins -------------------------------------------------

function el(
  tag,
  { attrs = {}, parent = null, editable = false, cls = [] } = {},
) {
  const e = {
    nodeType: 1,
    tagName: tag.toUpperCase(),
    attrs,
    cls,
    parentElement: parent,
    isContentEditable: editable || (parent ? parent.isContentEditable : false),
    textContent: '',
    closest(selector) {
      if (this.matches(selector)) return this;
      return this.parentElement ? this.parentElement.closest(selector) : null;
    },
    matches(selector) {
      return selector.split(',').some(s => {
        s = s.trim();
        if (s === `[${cp.COPY_PROTECTED_ATTR}]`)
          return cp.COPY_PROTECTED_ATTR in this.attrs;
        if (s === cp.CODE_BLOCK_COPY_BUTTON)
          return this.cls.includes('copy-button');
        if (s.startsWith('.')) return this.cls.includes(s.slice(1));
        return false;
      });
    },
    querySelector(selector) {
      return selector === 'pre code' ? (this.code ?? null) : null;
    },
  };
  return e;
}

function text(parent) {
  return { nodeType: 3, parentElement: parent };
}

function selection(str, touched) {
  return {
    rangeCount: str ? 1 : 0,
    isCollapsed: !str,
    toString: () => str,
    getRangeAt: () => ({
      intersectsNode: node => touched.includes(node),
      cloneContents: () => ({ html: `<p>${str}</p>` }),
    }),
  };
}

function doc(sel, protectedEls) {
  return {
    getSelection: () => sel,
    querySelectorAll: s => {
      assert.equal(s, `[${cp.COPY_PROTECTED_ATTR}]`);
      return protectedEls;
    },
    createElement: () => {
      const parts = [];
      return {
        appendChild: f => parts.push(f.html),
        get innerHTML() {
          return parts.join('');
        },
      };
    },
  };
}

function clipEvent(target) {
  const data = {};
  return {
    target,
    data,
    prevented: false,
    stopped: false,
    clipboardData: { setData: (k, v) => (data[k] = v) },
    preventDefault() {
      this.prevented = true;
    },
    stopImmediatePropagation() {
      this.stopped = true;
    },
  };
}

const body = el('div', { attrs: { [cp.COPY_PROTECTED_ATTR]: '' } });
const para = el('p', { parent: body });
const comments = el('div');
const commentBox = el('textarea', { parent: comments });
const questionBox = el('input');
const richInput = el('div', { editable: true });

// --- settings ---------------------------------------------------------------

test('copy setting: only append and disabled restrict', () => {
  assert.equal(cp.copyMode('append'), 'append');
  assert.equal(cp.copyMode('disabled'), 'disabled');
  for (const v of [undefined, null, '', 'none', 'DISABLED']) {
    assert.equal(cp.copyMode(v), 'none', String(v));
  }
});

test('copy buttons: disabled gives nothing, append adds the address', () => {
  assert.equal(cp.copyPayload('答案', 'none', HREF), '答案');
  assert.equal(cp.copyPayload('答案', 'append', HREF), '答案' + SUFFIX);
  assert.equal(cp.copyPayload('答案', 'disabled', HREF), null);
});

// --- selection copy ---------------------------------------------------------

test('disabled: copying selected body text is stopped before the editor sees it', () => {
  for (const type of ['copy', 'cut']) {
    const e = clipEvent(text(para));
    const r = cp.handleClipboardEvent(
      e,
      'disabled',
      HREF,
      doc(selection('正文', [body]), [body]),
    );
    assert.equal(r, 'blocked', type);
    assert.equal(e.prevented, true);
    // the read-only editor writes its own clipboard data in its copy handler
    assert.equal(e.stopped, true);
    assert.deepEqual(e.data, {});
  }
});

test('append: selected body text is copied with the address (text and html)', () => {
  const e = clipEvent(para);
  const r = cp.handleClipboardEvent(
    e,
    'append',
    HREF,
    doc(selection('正文', [body]), [body]),
  );
  assert.equal(r, 'appended');
  assert.equal(e.prevented && e.stopped, true);
  assert.equal(e.data['text/plain'], '正文' + SUFFIX);
  assert.match(
    e.data['text/html'],
    /^<p>正文<\/p><p>-+<br>内容来自 https:\/\/wiki\.example\.org\/node\/1<\/p>$/,
  );
});

test('append: the address is escaped in html', () => {
  const e = clipEvent(para);
  cp.handleClipboardEvent(
    e,
    'append',
    'https://x.example/?a=<b>&c="d"',
    doc(selection('x', [body]), [body]),
  );
  assert.match(e.data['text/html'], /a=&lt;b&gt;&amp;c=&quot;d&quot;/);
});

test("the visitor's own inputs are never blocked", () => {
  for (const mode of ['disabled', 'append']) {
    for (const target of [
      commentBox,
      questionBox,
      richInput,
      text(richInput),
    ]) {
      // even with a stale selection still touching the body
      const e = clipEvent(target);
      const r = cp.handleClipboardEvent(
        e,
        mode,
        HREF,
        doc(selection('正文', [body]), [body]),
      );
      assert.equal(r, 'ignored');
      assert.equal(e.prevented || e.stopped, false);
    }
  }
});

test('selections outside protected areas, empty ones and no restriction are left alone', () => {
  const cases = [
    ['disabled', selection('评论', [comments])],
    ['disabled', selection('', [body])],
    ['disabled', null],
    ['none', selection('正文', [body])],
  ];
  for (const [mode, sel] of cases) {
    const e = clipEvent(comments);
    assert.equal(
      cp.handleClipboardEvent(e, mode, HREF, doc(sel, [body])),
      'ignored',
    );
    assert.equal(e.prevented || e.stopped, false);
  }
});

// --- code block copy button --------------------------------------------------

function codeBlock(protectedArea) {
  const wrapper = el('div', {
    parent: protectedArea,
    cls: ['codeblock-wrapper'],
  });
  wrapper.code = { textContent: 'echo hi' };
  const toolbar = el('div', { parent: wrapper, cls: ['codeblock-toolbar'] });
  const group = el('div', { parent: toolbar });
  const button = el('div', { parent: group, cls: ['copy-button'] });
  const label = el('div', { parent: button });
  return { button, label };
}

function clickEvent(target) {
  return {
    target,
    prevented: false,
    stopped: false,
    preventDefault() {
      this.prevented = true;
    },
    stopImmediatePropagation() {
      this.stopped = true;
    },
  };
}

test('code copy button in the body: disabled swallows, append adds the address', () => {
  const { label } = codeBlock(body);
  const copied = [];
  let e = clickEvent(text(label));
  assert.equal(
    cp.handleCodeCopyClick(e, 'disabled', HREF, t => copied.push(t)),
    'blocked',
  );
  assert.equal(e.prevented && e.stopped, true);
  assert.deepEqual(copied, []);

  e = clickEvent(label);
  assert.equal(
    cp.handleCodeCopyClick(e, 'append', HREF, t => copied.push(t)),
    'appended',
  );
  assert.equal(e.stopped, true);
  assert.deepEqual(copied, ['echo hi' + SUFFIX]);

  e = clickEvent(label);
  assert.equal(
    cp.handleCodeCopyClick(e, 'none', HREF, t => copied.push(t)),
    'ignored',
  );
  assert.equal(e.stopped, false);
});

test('code blocks outside protected areas (the visitor editor) are left alone', () => {
  const { label } = codeBlock(el('div'));
  const e = clickEvent(label);
  assert.equal(
    cp.handleCodeCopyClick(e, 'disabled', HREF, () => assert.fail()),
    'ignored',
  );
  assert.equal(e.stopped, false);
});

// --- wiring -------------------------------------------------------------------

test('document body, summary and AI answers are marked as protected', () => {
  const doc = read('src/views/node/DocContent.tsx');
  assert.equal((doc.match(/data-copy-protected=''/g) || []).length, 2);
  assert.match(doc, /className='editor-container'\s+data-copy-protected=''/);
  assert.match(
    read('src/components/markdown2/index.tsx'),
    /<div ref=\{containerRef\} data-copy-protected='' \/>/,
  );
  assert.equal(cp.COPY_PROTECTED_ATTR, 'data-copy-protected');
});

test('listeners are global (capture) and installed from the root layout', () => {
  assert.match(read('src/app/layout.tsx'), /<CopyProtection \/>/);
  const c = read('src/components/copyProtection/index.tsx');
  for (const name of ['copy', 'cut', 'click']) {
    assert.match(
      c,
      new RegExp(`window\\.addEventListener\\('${name}', \\w+, true\\)`),
    );
  }
  // the code button payload already has the address: copied as is, not
  // through the hook's copy (which would append it a second time)
  assert.match(c, /handleCodeCopyClick\([^;]*copyText\(text\)/);
  assert.doesNotMatch(c, /handleCodeCopyClick\([^;]*,\s*copy\)/);
  // the old hook blocked Ctrl+C everywhere, including the comment box
  assert.equal(
    fs.existsSync(path.join(appDir, 'src/hooks/useCopy.tsx')),
    false,
  );
  assert.doesNotMatch(c, /keydown|contextmenu/);
});

test('AI answer copy buttons follow the setting on the doc page, widget and h5 page', () => {
  for (const file of [
    'src/components/QaModal/AiQaContent.tsx',
    'src/views/widget/AiQaContent.tsx',
    'src/views/h5Chat/index.tsx',
  ]) {
    const src = read(file);
    assert.match(
      src,
      /copyProtection\.mode !== 'disabled' && \(\s*<IconCopy/,
      file,
    );
    assert.match(src, /copyProtection\.copy\(/, file);
    assert.doesNotMatch(src, /\bcopyText\(/, file);
  }
  const md = read('src/components/markdown2/index.tsx');
  assert.doesNotMatch(md, /\bcopyText\(/);
  assert.equal((md.match(/copyRef\.current\(/g) || []).length, 2);
});

test('the share page is named without its token, other pages as they are', () => {
  const token = 'AbCdEfGh_-'.repeat(4) + 'xyz';
  assert.equal(
    cp.copySourceHref(`https://wiki.example.org/s?doc=d2#${token}`),
    'https://wiki.example.org/s?doc=d2',
  );
  assert.equal(
    cp.copySourceHref(`https://wiki.example.org/docs/s#${token}`),
    'https://wiki.example.org/docs/s',
  );
  for (const href of [
    'https://wiki.example.org/node/1#heading',
    'https://wiki.example.org/node/s1#x',
    'not an address',
  ])
    assert.equal(cp.copySourceHref(href), href);
  // both places the page address is taken from go through it
  for (const file of [
    'src/components/copyProtection/index.tsx',
    'src/hooks/useCopyProtection.ts',
  ])
    assert.doesNotMatch(
      read(file).replace(/copySourceHref\(window\.location\.href\)/g, ''),
      /window\.location\.href/,
      file,
    );
});
