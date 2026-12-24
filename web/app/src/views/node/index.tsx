'use client';

import DocFab from '@/components/docFab';
import DocSkeleton from '@/components/docSkeleton';
import ErrorComponent from '@/components/error';
import ScrollToTopFab from '@/components/scrollToTopFab';
import SourceFallback from '@/components/sourceFallback';
import { useBasePath } from '@/hooks/useBasePath';
import { getDocContentSx } from '@/utils/getDocContentSx';
import { useStore } from '@/provider';
import { TocList, useTiptap } from '@ctzhian/tiptap';
import { Box } from '@mui/material';
import { readerPage } from '@panda-wiki/ui/contributeCheck';
import { usePathname } from 'next/navigation';
import { useEffect, useMemo, useState } from 'react';
import DocAnchor from './DocAnchor';
import DocContent from './DocContent';

const Doc = ({
  node,
  error,
}: {
  node?: any;
  error?: Partial<Error> & { digest?: string } & { code?: number | string };
}) => {
  const { kbDetail, mobile, catalogWidth } = useStore();
  const [loading, setLoading] = useState(true);
  const [headings, setHeadings] = useState<TocList>([]);
  const [characterCount, setCharacterCount] = useState(0);
  const pathname = usePathname();
  const isMarkdown = useMemo(() => {
    return node?.meta?.content_type === 'md';
  }, [node?.meta?.content_type]);
  const baseUrl = useBasePath();
  // 正文没能显示（在 requestAnimationFrame 里出错，不会被错误边界捕获）：在渲染
  // 中抛出，交给外层 SourceFallback 按纯文本显示原文
  const [renderError, setRenderError] = useState<unknown>(null);
  const editorRef = useTiptap({
    ...readerPage(isMarkdown),
    content: node?.content || '',
    immediatelyRender: false,
    baseUrl: baseUrl,
    onTocUpdate: (toc: TocList) => {
      setHeadings(toc);
    },
    onBeforeCreate: () => {
      setLoading(true);
    },
    onCreate: ({ editor }) => {
      setLoading(false);
      setCharacterCount((editor.storage as any).characterCount.characters());
    },
  });

  const docWidth = useMemo(() => {
    return kbDetail?.settings?.theme_and_style?.doc_width || 'full';
  }, [kbDetail]);

  useEffect(() => {
    if (!node || !editorRef.editor) return;

    setHeadings([]);
    requestAnimationFrame(() => {
      try {
        editorRef.setContent(
          node?.content || '',
          isMarkdown ? 'markdown' : 'html',
        );
      } catch (err) {
        // 编辑器创建时已经用这份内容显示过，再设置一次出错时（列表里的表情等）
        // 正文仍在，保持不变
        if (node?.content && editorRef.editor.isEmpty) setRenderError(err);
        else console.error('content could not be set again', err);
      }
    });
  }, [editorRef.editor, isMarkdown, node]);

  useEffect(() => {
    document.querySelector('#scroll-container')?.scrollTo({ top: 0 });
  }, [pathname]);

  if (renderError) throw renderError;

  return (
    <>
      {error ? (
        <Box
          sx={{
            height: '100%',
            ...getDocContentSx({
              docWidth,
              mobile: mobile ?? false,
              catalogWidth: catalogWidth ?? 260,
              variant: 'error',
            }),
          }}
        >
          <ErrorComponent error={error} />
        </Box>
      ) : (
        <>
          {loading ? (
            <Box
              sx={getDocContentSx({
                docWidth,
                mobile: mobile ?? false,
                catalogWidth: catalogWidth ?? 260,
              })}
            >
              <DocSkeleton showSummary={node?.type === 2} />
            </Box>
          ) : (
            <DocContent
              info={node}
              docWidth={docWidth}
              editorRef={editorRef}
              characterCount={characterCount}
            />
          )}
          {!mobile && <DocAnchor headings={headings} />}
          <DocFab nodeType={node?.type} />
          {!mobile && <ScrollToTopFab />}
        </>
      )}
    </>
  );
};

const RENDER_FAILED_NOTICE =
  '这篇文档含有无法按格式显示的内容，下面按纯文本显示原文';

/** 正文无法按格式显示时按纯文本显示原文，不让整页出错。 */
const DocWithFallback = (props: Parameters<typeof Doc>[0]) => {
  const { mobile, catalogWidth, kbDetail } = useStore();
  return (
    <SourceFallback
      key={`${props.node?.id}:${props.node?.content}`}
      source={props.node?.content || ''}
      notice={RENDER_FAILED_NOTICE}
      // 和正文一样受复制设置约束
      copyProtected
      sx={getDocContentSx({
        docWidth: kbDetail?.settings?.theme_and_style?.doc_width || 'full',
        mobile: mobile ?? false,
        catalogWidth: catalogWidth ?? 260,
      })}
    >
      <Doc {...props} />
    </SourceFallback>
  );
};

export default DocWithFallback;
