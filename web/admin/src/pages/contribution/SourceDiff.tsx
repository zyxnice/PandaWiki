import {
  diffLines,
  findNewAddresses,
  pagesShownFirst,
  sourceLines,
  sourcePages,
  type ShownRow,
  type SourcePage,
} from '@/utils/contributeSource';
import { Box, Button } from '@mui/material';
import { memo, useEffect, useMemo, useState } from 'react';

/** 超过这么多行时不逐行对齐，两边从头到尾按顺序并排 */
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
  '.fold': {
    py: 0.5,
    pl: '52px',
    fontFamily: 'sans-serif',
    color: 'warning.main',
    bgcolor: 'action.hover',
    borderBottom: '1px dashed',
    borderColor: 'divider',
  },
  '.old': { bgcolor: 'rgba(244, 67, 54, 0.1)' },
  '.new': { bgcolor: 'rgba(76, 175, 80, 0.12)' },
  '.old mark, .new mark': {
    color: 'inherit',
    bgcolor: 'rgba(255, 193, 7, 0.5)',
  },
};

const Side = ({ row, side }: { row: ShownRow; side: 'old' | 'now' }) => {
  const line = row[side];
  if (!line) return <div className='line' />;
  const kind = row.same ? '' : side === 'old' ? ' old' : ' new';
  return (
    <div className={'line' + kind} data-no={line.no || '↳'}>
      {line.parts.map(([text, marked], i) =>
        marked ? <mark key={i}>{text}</mark> : text,
      )}
    </div>
  );
};

const Page = memo(({ page, two }: { page: SourcePage; two: boolean }) =>
  page.rows.map((row, i) => (
    <div className='row' key={i}>
      {two && <Side row={row} side='old' />}
      <Side row={row} side='now' />
    </div>
  )),
);
Page.displayName = 'Page';

/** 每次最多连续查这么久（毫秒），中间让页面响应点击 */
const SLICE = 50;

/** 新出现的外部地址；没查完时是 undefined */
function useNewAddresses(old: string, now: string, links?: string[]) {
  const search = useMemo(() => ({ old, now, links }), [old, now, links]);
  const [found, setFound] = useState<{ search: object; list: string[] }>();
  useEffect(() => {
    const { old, now, links } = search;
    const steps = findNewAddresses(old, now, links);
    let timer: ReturnType<typeof setTimeout>;
    const go = () => {
      const start = performance.now();
      while (performance.now() - start < SLICE) {
        const step = steps.next();
        if (step.done) {
          setFound({ search, list: step.value });
          return;
        }
      }
      timer = setTimeout(go);
    };
    timer = setTimeout(go);
    return () => clearTimeout(timer);
  }, [search]);
  return found?.search === search ? found.list : undefined;
}

const LISTED = 200;

const Addresses = ({ list }: { list: string[] }) => {
  const [listed, setListed] = useState(LISTED);
  return (
    <>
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
        {list.slice(0, listed).map(address => (
          <li key={address}>{address}</li>
        ))}
      </Box>
      {list.length > listed && (
        <Box sx={{ color: 'warning.main' }}>
          还有 {list.length - listed} 个地址没有列出{' '}
          <Button size='small' onClick={() => setListed(listed + 1000)}>
            再列出一些
          </Button>
        </Box>
      )}
    </>
  );
};

interface SourceDiffProps {
  /** 对照的旧内容；没有时只显示提交的内容 */
  old?: { title: string; content: string };
  now: { title: string; content: string };
  /** 编辑器从提交内容里读出的链接地址；还没查完时没有 */
  links?: string[];
  /**
   * 显示出来、外部地址也查完之后调用，点开更多内容后再次调用；hidden：还有没显示的内容。
   * 要重新查找外部地址时先用 null 调用
   */
  onShown: (state: { hidden: boolean } | null) => void;
}

/**
 * 原文对照：旧内容和提交内容的原始代码逐行并排，只作为文本显示，看不见的字符写成
 * ⟦U+200B⟧ 这样的标记。内容很长时先显示开头和前两处有改动的部分，否则光是排版就要几分钟；
 * 其余的在原来的位置写明有多少、有没有改动，由审核人点开，不会自动略过。
 */
const SourceDiff = ({ old, now, links, onShown }: SourceDiffProps) => {
  const from = old?.content;
  const { pages, tooMany } = useMemo(() => {
    const lines = sourceLines(now.content);
    const before = sourceLines(from ?? '');
    if (lines.length + before.length > MAX_ROWS) {
      const rows = Array.from(
        { length: Math.max(lines.length, before.length) },
        (_, i) => ({ old: before[i], now: lines[i], same: true }),
      );
      return { pages: sourcePages(rows), tooMany: true };
    }
    return {
      pages: sourcePages(
        from === undefined
          ? lines.map(line => ({ now: line, same: true }))
          : diffLines(before, lines),
      ),
      tooMany: false,
    };
  }, [from, now.content]);
  const addresses = useNewAddresses(from ?? '', now.content, links);
  const [asked, setAsked] = useState({ pages, shown: new Set<number>() });
  const shown = useMemo(
    () =>
      new Set([
        ...pagesShownFirst(pages),
        ...(asked.pages === pages ? asked.shown : []),
      ]),
    [pages, asked],
  );
  const show = (i: number) =>
    setAsked({ pages, shown: new Set([...shown, i]) });
  const hidden = pages.filter((_, i) => !shown.has(i));
  const isHidden = hidden.length > 0;
  const found = !!addresses;
  useEffect(
    () => onShown(found ? { hidden: isHidden } : null),
    [onShown, found, isHidden],
  );
  /** 有多少内容、有没有改动 */
  const amount = (parts: SourcePage[]) => {
    const sum = (key: 'chars' | 'changed') =>
      parts.reduce((total, part) => total + part[key], 0);
    const rows = parts.reduce((total, part) => total + part.rows.length, 0);
    const changed = sum('changed');
    return (
      `${rows} 行、约 ${sum('chars')} 字` +
      (!old || tooMany
        ? ''
        : changed > 0
          ? `，其中 ${changed} 行有改动`
          : '，没有改动')
    );
  };

  return (
    <>
      <Box sx={{ mb: 1, fontSize: 13 }}>
        提交内容里新出现的外部地址：
        {!addresses
          ? '正在查找…'
          : addresses.length === 0
            ? '没有'
            : `${addresses.length} 个`}
        {!!addresses?.length && <Addresses list={addresses} />}
      </Box>
      {isHidden && (
        <Box
          className='hidden-notice'
          sx={{ mb: 1, fontSize: 13, color: 'warning.main' }}
        >
          内容较长，下面还有 {hidden.length} 处没有显示（{amount(hidden)}
          ），请在对应位置点开查看。外部地址是按全部内容查找的。
        </Box>
      )}
      {tooMany && (
        <Box sx={{ mb: 1, fontSize: 13, color: 'warning.main' }}>
          行数太多，没有逐行比对，两边按行号并排。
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
        {pages.map((page, i) =>
          shown.has(i) ? (
            <Page key={i} page={page} two={!!old} />
          ) : (
            <div className='fold' key={i}>
              这里没有显示：{amount([page])}
              <Button size='small' onClick={() => show(i)}>
                显示
              </Button>
            </div>
          ),
        )}
      </Box>
    </>
  );
};

export default SourceDiff;
