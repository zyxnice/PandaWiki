// For content nobody has reviewed yet: links that show where they lead, and
// flowcharts as their source code. The editor's own link view loads the icon
// of the site a link names, which would tell that site who is reading and
// when; a drawn flowchart may load images and styles, and can show something
// else than its code says.
import { getExtensions } from '@ctzhian/tiptap';
import FlowExtension from '@ctzhian/tiptap/dist/extension/node/Flow';
import {
  BlockLinkExtension,
  InlineLinkExtension,
} from '@ctzhian/tiptap/dist/extension/node/Link';
import { isSafeLinkUrl } from '@ctzhian/tiptap/dist/util/safeUrl';

type View = { node: { attrs: Record<string, unknown> } };

/**
 * The address as a browser reads it: "/\site" leads to another site, too.
 * One without a site of its own stays as it is written.
 */
const written = (address: string) => {
  const here = 'https://here.invalid';
  try {
    const url = new URL(address, here);
    return url.origin === here ? address : String(url);
  } catch {
    return address;
  }
};

const plainLinkView =
  (tag: 'span' | 'p') =>
  ({ node }: View) => {
    const href = String(node.attrs.href || '');
    const address = written(href);
    const text = String(node.attrs.title || address);
    const dom = document.createElement(tag);
    const link = dom.appendChild(document.createElement('a'));
    link.textContent = text;
    link.title = address;
    link.style.color = 'var(--mui-palette-primary-main)';
    if (text !== address) {
      // the text may say anything: the address follows it, in its own style
      // and direction, whatever the content around it sets
      const where = dom.appendChild(document.createElement('bdi'));
      where.dir = 'ltr';
      where.textContent = `（${address}）`;
      where.style.cssText =
        'font-size:12px;line-height:1.5;word-break:break-all;color:var(--mui-palette-text-primary, #000);background:var(--mui-palette-background-default, #fff)';
    }
    // the address comes from the content
    if (isSafeLinkUrl(href)) {
      link.setAttribute('href', href);
      link.target = '_blank';
      link.rel = 'noopener noreferrer';
    }
    return { dom };
  };

const flowSourceView = ({ node }: View) => {
  const dom = document.createElement('div');
  dom.style.cssText =
    'margin:8px 0;padding:8px 12px;border:1px solid var(--mui-palette-divider);border-radius:4px;font-size:13px';
  const label = dom.appendChild(document.createElement('div'));
  label.textContent = '流程图源代码';
  label.style.color = 'var(--mui-palette-text-secondary)';
  const code = dom.appendChild(document.createElement('pre'));
  code.textContent = String(node.attrs.code || '');
  code.style.cssText =
    'margin:4px 0 0;padding:0;background:none;color:inherit;font-size:13px;white-space:pre-wrap;word-break:break-word';
  return { dom };
};

/** the editor's read-only extensions, with plain links and flowchart code */
export const unreviewedExtensions = (baseUrl: string) =>
  getExtensions({
    editable: false,
    baseUrl,
    exclude: ['youtube', 'mention'],
    // the last extension of a name replaces the earlier ones
    extensions: [
      InlineLinkExtension.extend({ addNodeView: () => plainLinkView('span') }),
      BlockLinkExtension.extend({ addNodeView: () => plainLinkView('p') }),
      FlowExtension({}).extend({ addNodeView: () => flowSourceView }),
    ] as never,
  });
