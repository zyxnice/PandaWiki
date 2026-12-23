// Links for content nobody has reviewed yet: plain text links that show
// where they lead. The editor's own link view loads the icon of the site a
// link names, which would tell that site who is reading and when.
import { getExtensions } from '@ctzhian/tiptap';
import {
  BlockLinkExtension,
  InlineLinkExtension,
} from '@ctzhian/tiptap/dist/extension/node/Link';
import { isSafeLinkUrl } from '@ctzhian/tiptap/dist/util/safeUrl';

const plainLinkView =
  (tag: 'span' | 'p') =>
  ({ node }: { node: { attrs: Record<string, unknown> } }) => {
    const { href, title } = node.attrs;
    const dom = document.createElement(tag);
    const link = dom.appendChild(document.createElement('a'));
    link.textContent = String(title || href || '');
    link.title = String(href || '');
    link.style.color = 'var(--mui-palette-primary-main)';
    // the address comes from the content
    if (isSafeLinkUrl(href)) {
      link.setAttribute('href', String(href));
      link.target = '_blank';
      link.rel = 'noopener noreferrer';
    }
    return { dom };
  };

/** the editor's read-only extensions, with plain links */
export const plainLinkExtensions = (baseUrl: string) =>
  getExtensions({
    editable: false,
    baseUrl,
    exclude: ['youtube', 'mention'],
    // the last extension of a name replaces the earlier ones
    extensions: [
      InlineLinkExtension.extend({ addNodeView: () => plainLinkView('span') }),
      BlockLinkExtension.extend({ addNodeView: () => plainLinkView('p') }),
    ] as never,
  });
