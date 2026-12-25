import type { ContributeDetail } from '@/request/contribute';
import { canApprove } from '@/utils/contribute';
import { visible } from '@/utils/contributeSource';
import { isMarkdown } from '@/utils/versionDiff';
import { useTiptap, type UseTiptapReturn } from '@ctzhian/tiptap';
import { Box, Button } from '@mui/material';
import {
  additionLabel,
  contributeAdditions,
  ContributeLimitError,
  type ContributeAddition,
} from '@panda-wiki/ui/contributeCheck';
import { useCallback, useEffect, useState } from 'react';

const MAX_LISTED = 50;

/**
 * 检查时页面没有反应，中途停不下来，只能在两步之间看时间：打开时只查这么久（毫秒），让审核人
 * 能先拒绝；没查完的由审核人决定要不要接着查。一步要很久的写法，检查前就按数量拒绝了
 */
const FIRST_LIMIT = 3000;
const LIMIT = 30_000;

type Result = ContributeAddition[] | 'failed' | 'slow' | { tooMuch: string };

/** 查一遍；没查完、查不了的都不是空数组 */
function check(
  editor: NonNullable<UseTiptapReturn['editor']>,
  detail: ContributeDetail,
  limit: number,
): { result: Result; links: string[] } {
  const { base_content, original_node, content, meta } = detail;
  // 找不到投稿时的原文时和当前草稿比，草稿是后台自己的内容
  const before =
    detail.type === 'add'
      ? { content: '', markdown: false }
      : base_content !== null
        ? { content: base_content, markdown: isMarkdown(meta.content_type) }
        : {
            content: original_node?.content ?? '',
            markdown: isMarkdown(original_node?.meta.content_type),
          };
  const now = { content, markdown: isMarkdown(meta.content_type) };
  try {
    const { added, links } = contributeAdditions(editor, before, now, limit);
    return { result: added, links };
  } catch (error) {
    if (error instanceof ContributeLimitError)
      return { result: { tooMuch: error.message }, links: [] };
    console.error(error);
    const slow = limit < LIMIT && /timeout/.test(String(error));
    return { result: slow ? 'slow' : 'failed', links: [] };
  }
}

interface ContributeCheckProps {
  detail: ContributeDetail;
  /** 查完并且没有新增时调用；links 是提交内容里所有链接的地址 */
  onPassed: (links: string[]) => void;
}

/**
 * 采纳和渲染预览前的检查：和投稿时的原文相比，不能新增图片、附件、音视频、内嵌页面、
 * 流程图和公式。没有查完、有新增、解析失败和超时都不能采纳，也不能预览（预览会加载其中的
 * 图片和音视频，投稿人就能知道谁在什么时候看过）。提交时的提示可以绕过，真正拦住的
 * 是这里。
 */
const ContributeCheck = ({ detail, onPassed }: ContributeCheckProps) => {
  const { editor } = useTiptap({ editable: false });
  const [result, setResult] = useState<Result>();
  const [limit, setLimit] = useState(FIRST_LIMIT);

  const run = useCallback(() => {
    if (!editor) return;
    let timer: ReturnType<typeof setTimeout>;
    // 长文档要查几秒，期间页面没有反应：先把对照和“正在检查”显示出来
    const frame = requestAnimationFrame(() => {
      timer = setTimeout(() => {
        const { result, links } = check(editor, detail, limit);
        setResult(result);
        if (Array.isArray(result) && result.length === 0) onPassed(links);
      });
    });
    return () => {
      cancelAnimationFrame(frame);
      clearTimeout(timer);
    };
  }, [editor, detail, limit, onPassed]);
  useEffect(run, [run]);

  const added = Array.isArray(result) ? result : undefined;
  if (added?.length === 0) return null;
  // 已处理的、原文已删除的本来就不能采纳，只说预览
  const pending = canApprove(detail);
  const refused = pending ? '不能采纳，也不能渲染预览' : '不能渲染预览';
  return (
    <Box
      sx={{
        px: 1.5,
        py: 1,
        borderRadius: 1,
        fontSize: 14,
        color: result && result !== 'slow' ? 'error.main' : 'text.tertiary',
        bgcolor: 'action.hover',
        wordBreak: 'break-word',
        maxHeight: 200,
        overflow: 'auto',
      }}
    >
      {!result ? (
        `正在检查有没有新增图片、流程图等内容，查完才能${pending ? '采纳和' : ''}渲染预览…`
      ) : result === 'slow' ? (
        <>
          内容较长或较复杂，还没检查完有没有新增图片、流程图等内容，{refused}。
          接着检查最多约 {LIMIT / 1000} 秒，期间页面没有反应。
          <Button
            size='small'
            onClick={() => {
              setResult(undefined);
              setLimit(LIMIT);
            }}
          >
            接着检查
          </Button>
        </>
      ) : 'tooMuch' in Object(result) ? (
        `${(result as { tooMuch: string }).tooMuch}。这样的内容会让页面打开时很久没有反应，${refused}。`
      ) : !added ? (
        `编辑器解析不了这篇内容，或者用时太长，无法确认有没有新增图片、流程图等内容，${refused}。`
      ) : (
        <>
          投稿不能新增图片、附件、音视频、内嵌页面、流程图和公式，也不能带特殊样式。和投稿时的原文相比，下面{' '}
          {added.length} 处是新增的，{refused}：
          {added.slice(0, MAX_LISTED).map((it, i) => (
            <Box key={i} sx={{ whiteSpace: 'pre-wrap' }}>
              {visible(additionLabel(it))}
            </Box>
          ))}
          {added.length > MAX_LISTED && '……'}
        </>
      )}
    </Box>
  );
};

export default ContributeCheck;
