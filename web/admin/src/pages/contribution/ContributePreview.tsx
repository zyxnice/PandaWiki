// How a contribution would look, for content nobody has reviewed yet, and
// how long it takes to open: it is opened the way the page of a reader does
// it. Different from there: embedded pages are shown as text, links do
// without the icon of the site they name (both would load from other sites),
// flowcharts have their code next to them (a drawn one can show something
// else than it says; new ones are refused before a preview, so what they load
// is what the original loads, as with pictures) and large ones are drawn
// without a click, and nothing is folded.
import { FallbackToSource } from '@/components/VersionDiff';
import type { DrawResult } from '@/utils/drawTime';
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
import { useCallback, useEffect, useState } from 'react';
import { useDrawTime } from './useDrawTime';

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

const BOX =
  'margin:8px 0;padding:8px 12px;border:1px solid var(--mui-palette-divider);border-radius:4px;font-size:13px';
const PRE =
  'margin:4px 0 0;padding:0;background:none;color:inherit;font-size:13px;white-space:pre-wrap;word-break:break-word';
const text = (label: string, attr: string) => (attrs: Attrs) => [
  'div',
  {
    style: BOX,
  },
  label,
  [
    'pre',
    {
      style: PRE,
    },
    String(attrs[attr] || ''),
  ],
];
const page = drawn(text('内嵌页面（预览时不加载）', 'src'));

const flowCode = text('流程图源代码', 'code');
interface NodeView {
  dom: HTMLElement;
  destroy?: () => void;
}
/**
 * The code, and below it the flowchart as the editor's own view draws it, or
 * how long the page of a reader takes would not be known.
 */
const flow = {
  renderHTML: ({ node }: { node: { attrs: Attrs } }) => flowCode(node.attrs),
  addNodeView(this: { parent?: () => (props: unknown) => NodeView }) {
    const drawChart = this.parent!();
    return (props: { node: { attrs: Attrs } }) => {
      const code = document.createElement('pre');
      code.textContent = String(props.node.attrs.code || '');
      code.style.cssText = PRE;
      const dom = document.createElement('div');
      dom.style.cssText = BOX;
      const chart = drawChart(props);
      dom.append('流程图源代码', code, chart.dom);
      if (code.textContent.trim()) dom.className = 'flow';
      return {
        dom,
        ignoreMutation: () => true,
        destroy: () => chart.destroy?.(),
      };
    };
  },
};
/**
 * Whether the editor is not on the page yet, or a flowchart is neither drawn
 * nor known to be wrong.
 */
const isWaiting = (box: HTMLElement) =>
  !box.querySelector('.ProseMirror') ||
  [...box.querySelectorAll('.flow > :last-child')].some(
    chart => !chart.textContent && !chart.querySelector('svg'),
  );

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
      // a large one without a click as well: how long it takes is what is asked
      FlowExtension({ drawLarge: true }).extend(flow as never),
      IframeExtension({}).extend(page as never),
      YoutubeExtension().extend(page as never),
      DetailsExtension.extend({
        addAttributes: () => ({
          open: { parseHTML: () => true, renderHTML: () => ({ open: '' }) },
        }),
      }),
    ] as never,
  });

interface ContributePreviewProps {
  content: string;
  markdown: boolean;
  /** 全部画完，或者用时太长、出错，不会再画完了 */
  onDrawn: (result: DrawResult) => void;
}

const Preview = ({ content, markdown }: ContributePreviewProps) => {
  const baseUrl = window.__BASENAME__ || '';
  const contentType = markdown ? 'markdown' : 'html';
  const [extensions] = useState(() => previewExtensions(baseUrl, markdown));
  const [isCreated, setIsCreated] = useState(false);
  const [failure, setFailure] = useState<{ error: unknown }>();
  const { editor } = useTiptap({
    content,
    contentType,
    editable: false,
    baseUrl,
    extensions,
    immediatelyRender: false,
    onCreate: () => setIsCreated(true),
  });
  // 和读者页的顺序一样（web/app/src/views/node/index.tsx）：创建好以后才放到页面上，再设置一次
  // 内容。顺序不同，用时能差几倍
  useEffect(() => {
    if (!editor) return;
    const frame = requestAnimationFrame(() => {
      try {
        editor.commands.setContent(content, { contentType } as never);
      } catch (error) {
        // 已经显示出来的保持不变，和读者页一样
        if (content && editor.isEmpty) setFailure({ error });
        else console.error('content could not be set again', error);
      }
    });
    return () => cancelAnimationFrame(frame);
  }, [editor, content, contentType]);
  if (failure) throw failure.error;
  return editor && isCreated ? <Editor editor={editor} /> : null;
};

const Timed = ({
  onHidden,
  ...props
}: ContributePreviewProps & { onHidden: () => void }) => {
  // 在正文渲染之前取
  const [start] = useState(() => performance.now());
  const { box, isDone } = useDrawTime(
    start,
    isWaiting,
    props.onDrawn,
    onHidden,
  );
  return (
    <Box
      ref={box}
      sx={{
        // 和读者页、编辑页一样换行；不然表格里很长的泰文、老挝文要好几秒才能排好
        wordBreak: 'break-all',
        // 鼠标经过时的变化不算在用时里
        pointerEvents: isDone ? undefined : 'none',
      }}
    >
      <Preview {...props} />
    </Box>
  );
};

const ContributePreview = (props: ContributePreviewProps) => {
  const { content, onDrawn } = props;
  // 页面在后台时量不准：回来以后从头渲染
  const [round, setRound] = useState(0);
  const [isHidden, setIsHidden] = useState(false);
  const onHidden = useCallback(() => setIsHidden(true), []);
  const onFailed = useCallback(() => onDrawn('failed'), [onDrawn]);
  useEffect(() => {
    if (!isHidden) return;
    const onChange = () => {
      if (document.hidden) return;
      setRound(it => it + 1);
      setIsHidden(false);
    };
    onChange();
    document.addEventListener('visibilitychange', onChange);
    return () => document.removeEventListener('visibilitychange', onChange);
  }, [isHidden]);
  if (isHidden) return null;
  return (
    <FallbackToSource source={content} onFailed={onFailed}>
      <Timed key={round} {...props} onHidden={onHidden} />
    </FallbackToSource>
  );
};

export default ContributePreview;
