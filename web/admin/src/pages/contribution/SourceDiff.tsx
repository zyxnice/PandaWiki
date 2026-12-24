import {
  changedPart,
  diffLines,
  newAddresses,
  sourceLines,
  visible,
  type SourceRow,
} from '@/utils/contributeSource';
import { Box } from '@mui/material';
import { useEffect, useMemo } from 'react';

/** 超过这么多行时不逐行对齐，两边各自完整显示，避免页面卡死 */
const MAX_ROWS = 20_000;

const sx = {
  fontFamily: 'monospace',
  fontSize: 12,
  lineHeight: '20px',
  '.row': { display: 'grid', gridTemplateColumns: 'minmax(0, 1fr)' },
  '&.two .row': { gridTemplateColumns: 'repeat(2, minmax(0, 1fr))' },
  '.title': {
    position: 'sticky',
    top: 0,
    zIndex: 1,
    bgcolor: 'background.paper',
    fontWeight: 700,
  },
  '.title > div': { pl: '52px' },
  // 逐字符从左到右显示，长行换行；叠加的符号不能画到别的行上
  '.line': {
    position: 'relative',
    minHeight: 20,
    pl: '52px',
    overflow: 'hidden',
    whiteSpace: 'break-spaces',
    overflowWrap: 'anywhere',
    direction: 'ltr',
    unicodeBidi: 'bidi-override',
  },
  '.line::before': {
    content: 'attr(data-no)',
    position: 'absolute',
    left: 0,
    width: 44,
    textAlign: 'right',
    color: 'text.tertiary',
  },
  '.old': { bgcolor: 'rgba(244, 67, 54, 0.1)' },
  '.new': { bgcolor: 'rgba(76, 175, 80, 0.12)' },
  '.old mark, .new mark': {
    color: 'inherit',
    bgcolor: 'rgba(255, 193, 7, 0.5)',
  },
};

const Side = ({ row, side }: { row: SourceRow; side: 'old' | 'now' }) => {
  const line = row[side];
  if (!line) return <div className='line' />;
  const other = row[side === 'old' ? 'now' : 'old'];
  const kind = row.same ? '' : side === 'old' ? ' old' : ' new';
  const parts =
    !row.same && other ? changedPart(line.text, other.text) : [line.text];
  return (
    <div className={'line' + kind} data-no={line.no || '↳'}>
      {parts.map((text, i) =>
        i === 1 ? <mark key={i}>{visible(text)}</mark> : visible(text),
      )}
    </div>
  );
};

interface SourceDiffProps {
  /** 对照的旧内容；没有时只显示提交的内容 */
  old?: { title: string; content: string };
  now: { title: string; content: string };
  /** 编辑器从提交内容里读出的链接地址；还没查完时没有 */
  links?: string[];
  /** 显示出来之后调用 */
  onShown: () => void;
}

/**
 * 原文对照：旧内容和提交内容的原始代码逐行并排，只作为文本显示，一个字也不省略
 * （没有变化的行也不折叠），看不见的字符写成 ⟦U+200B⟧ 这样的标记。
 */
const SourceDiff = ({ old, now, links, onShown }: SourceDiffProps) => {
  const from = old?.content;
  const { rows, tooMany } = useMemo(() => {
    const lines = sourceLines(now.content);
    const before = sourceLines(from ?? '');
    if (lines.length + before.length > MAX_ROWS) {
      return { rows: [], tooMany: true };
    }
    return {
      rows:
        from === undefined
          ? lines.map(line => ({ now: line, same: true }))
          : diffLines(before, lines),
      tooMany: false,
    };
  }, [from, now.content]);
  const addresses = useMemo(
    () => newAddresses(from ?? '', now.content, links),
    [from, now.content, links],
  );
  useEffect(onShown, [onShown]);

  return (
    <>
      <Box sx={{ mb: 1, fontSize: 13 }}>
        提交内容里新出现的外部地址：
        {addresses.length === 0 ? '没有' : `${addresses.length} 个`}
        {addresses.length > 0 && (
          <Box
            className='addresses'
            component='ul'
            sx={{
              m: 0,
              pl: 3,
              maxHeight: 120,
              overflow: 'auto',
              color: 'warning.main',
              overflowWrap: 'anywhere',
              direction: 'ltr',
              unicodeBidi: 'bidi-override',
            }}
          >
            {addresses.map(address => (
              <li key={address}>{address}</li>
            ))}
          </Box>
        )}
      </Box>
      {tooMany && (
        <Box sx={{ mb: 1, fontSize: 13, color: 'warning.main' }}>
          行数太多，不逐行对齐，两边各自完整显示。
        </Box>
      )}
      <Box
        className={old ? 'source two' : 'source'}
        sx={{
          ...sx,
          maxHeight: 'calc(100vh - 480px)',
          minHeight: 160,
          overflow: 'auto',
        }}
      >
        <div className='row title'>
          {old && <div>{old.title}</div>}
          <div>{now.title}</div>
        </div>
        {tooMany ? (
          <div className='row'>
            {old && <div className='line'>{visible(old.content)}</div>}
            <div className='line'>{visible(now.content)}</div>
          </div>
        ) : (
          rows.map((row, i) => (
            <div className='row' key={i}>
              {old && <Side row={row} side='old' />}
              <Side row={row} side='now' />
            </div>
          ))
        )}
      </Box>
    </>
  );
};

export default SourceDiff;
