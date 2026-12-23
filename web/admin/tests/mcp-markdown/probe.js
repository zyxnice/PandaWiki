// Renders Markdown with the editor used by the admin console and the public
// site (@ctzhian/tiptap with its Markdown extension, the same options as
// web/app/src/views/node), for gen.mjs. See README.md.
import { useTiptap } from '@ctzhian/tiptap';
import { createElement, useEffect } from 'react';
import { createRoot } from 'react-dom/client';

const esc = s =>
  String(s ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');

// tokensToHTML writes what reaches the page from marked tokens: raw HTML
// as it is (the editor parses it as HTML), link and image addresses as
// attributes, everything else as text.
const tokensToHTML = tokens => {
  let out = '';
  for (const t of tokens || []) {
    switch (t.type) {
      case 'html':
        out += (t.text || t.raw || '') + '\n';
        break;
      case 'link':
        out += `<a href="${esc(t.href)}">${tokensToHTML(t.tokens)}</a>`;
        break;
      case 'image':
        out += `<img src="${esc(t.href)}">`;
        break;
      case 'code':
        // a mermaid fence becomes a flowchart node (CodeBlockLowlight's
        // parseMarkdown); its code is drawn by mermaid
        out +=
          t.lang === 'mermaid'
            ? `<div data-type="flow" data-code="${esc(t.text)}"></div>`
            : esc(t.text);
        break;
      case 'list':
        for (const item of t.items || []) out += tokensToHTML(item.tokens);
        break;
      case 'table':
        for (const cell of t.header || []) out += tokensToHTML(cell.tokens);
        for (const row of t.rows || [])
          for (const cell of row) out += tokensToHTML(cell.tokens);
        break;
      default:
        out += t.tokens ? tokensToHTML(t.tokens) : esc(t.text);
    }
    out += '\n';
  }
  return out;
};

const Probe = () => {
  const { editor } = useTiptap({
    content: '',
    editable: false,
    contentType: 'markdown',
    immediatelyRender: true,
  });
  useEffect(() => {
    if (!editor) return;
    const marked = editor.markdown.instance;
    const plain = { gfm: true, breaks: false, pedantic: false };
    // (empty when marked throws on the text; the editor then shows nothing)
    const safe = f => {
      try {
        return f();
      } catch {
        return '';
      }
    };
    window.__probe = md => ({
      // marked alone, the options the editor sets
      marked: safe(() =>
        marked.Parser.parse(marked.Lexer.lex(md, { ...plain }), {
          ...plain,
        }),
      ),
      // marked with the editor's own tokenizers (math, sub/sup, highlight,
      // underline, tooltip, emoji, alert containers, lists)
      editor: safe(() => tokensToHTML(marked.lexer(md))),
      // the editor document
      // (empty when the editor fails to load it)
      dom: (() => {
        try {
          editor.commands.setContent(md, { contentType: 'markdown' });
          return editor.getHTML();
        } catch {
          editor.commands.setContent('');
          return '';
        }
      })(),
    });
    window.__ready = true;
  }, [editor]);
  return null;
};

createRoot(document.getElementById('root')).render(createElement(Probe));
