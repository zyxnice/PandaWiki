// How a contribution would look, for content nobody has reviewed yet:
// flowcharts and embedded pages are shown as text (a drawn flowchart can
// show something else than its code says, and both may load from other
// sites), links do without the icon of the site they name, which the
// editor's own link view loads from there, and nothing is folded.
import { FallbackToSource } from '@/components/VersionDiff';
import { Editor, getExtensions, useTiptap } from '@ctzhian/tiptap';
import { DetailsExtension } from '@ctzhian/tiptap/dist/extension/node/Details';
import FlowExtension from '@ctzhian/tiptap/dist/extension/node/Flow';
import IframeExtension from '@ctzhian/tiptap/dist/extension/node/Iframe';
import {
  BlockLinkExtension,
  InlineLinkExtension,
} from '@ctzhian/tiptap/dist/extension/node/Link';
import YoutubeExtension from '@ctzhian/tiptap/dist/extension/node/Youtube';
import { isSafeLinkUrl } from '@ctzhian/tiptap/dist/util/safeUrl';
import { Box } from '@mui/material';
import { useState } from 'react';

type Attrs = Record<string, unknown>;

/**
 * Draws a node as plain elements. Not with a node view: the editor puts
 * what renderHTML returns into the page before it has the node views, and an
 * embedded page starts to load then.
 */
const drawn = (draw: (attrs: Attrs) => unknown) => ({
  addNodeView: () => null,
  renderHTML: ({ node }: { node: { attrs: Attrs } }) => draw(node.attrs),
});

const link = (attrs: Attrs) => {
  const href = String(attrs.href || '');
  const target = { href, target: '_blank', rel: 'noopener noreferrer' };
  const style = 'color:var(--mui-palette-primary-main)';
  return [
    'a',
    { title: href, style, ...(isSafeLinkUrl(href) && target) },
    String(attrs.title || href),
  ];
};

const text = (label: string, attr: string) =>
  drawn(attrs => [
    'div',
    {
      style:
        'margin:8px 0;padding:8px 12px;border:1px solid var(--mui-palette-divider);border-radius:4px;font-size:13px',
    },
    label,
    [
      'pre',
      {
        style:
          'margin:4px 0 0;padding:0;background:none;color:inherit;font-size:13px;white-space:pre-wrap;word-break:break-word',
      },
      String(attrs[attr] || ''),
    ],
  ]);
const page = text('内嵌页面（预览时不加载）', 'src');

const previewExtensions = (baseUrl: string, markdown: boolean) =>
  getExtensions({
    editable: false,
    contentType: markdown ? 'markdown' : 'html', // their list items differ
    baseUrl,
    exclude: ['mention'],
    // the last extension of a name replaces the earlier ones
    extensions: [
      InlineLinkExtension.extend(drawn(link) as never),
      BlockLinkExtension.extend(drawn(a => ['p', link(a)]) as never),
      FlowExtension({}).extend(text('流程图源代码', 'code') as never),
      IframeExtension({}).extend(page as never),
      YoutubeExtension().extend(page as never),
      DetailsExtension.extend({
        addAttributes: () => ({
          open: { parseHTML: () => true, renderHTML: () => ({ open: '' }) },
        }),
      }),
    ] as never,
  });

const Preview = ({ content, markdown }: ContributePreviewProps) => {
  const baseUrl = window.__BASENAME__ || '';
  const [extensions] = useState(() => previewExtensions(baseUrl, markdown));
  const { editor } = useTiptap({
    content,
    contentType: markdown ? 'markdown' : 'html',
    editable: false,
    baseUrl,
    extensions,
    immediatelyRender: true,
  });
  return <Editor editor={editor} />;
};

interface ContributePreviewProps {
  content: string;
  markdown: boolean;
}

const ContributePreview = (props: ContributePreviewProps) => (
  <FallbackToSource source={props.content}>
    {/* 和读者页、编辑页一样换行；不然表格里很长的泰文、老挝文要好几秒才能排好 */}
    <Box sx={{ wordBreak: 'break-all' }}>
      <Preview {...props} />
    </Box>
  </FallbackToSource>
);

export default ContributePreview;
