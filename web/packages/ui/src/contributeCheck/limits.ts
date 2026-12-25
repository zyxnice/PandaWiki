/**
 * 一篇投稿最多能有多少内容。超过以后，审核页、预览、编辑页或读者页打开时会很久没有反应，所以
 * 不能提交，也不能采纳；原文本来就超过的，不比原文多出多少就可以。
 *
 * 主要靠总长和每段的长度，和用什么文字、什么符号无关：很多写法的用时是一段长度的平方，段短了
 * 就都不慢；总长有限，各种写法叠加起来也不慢。其余几项是很短的写法就能让页面显示很多东西的。
 *
 * 这里按编辑器读出的文档数，是准的；提交接口（backend/usecase/contribute_limits.go）没有编辑器，
 * 按源代码估算。两边的上限要一致，用同一批样例测试（backend/usecase/testdata/contribute_limits.json）。
 */
interface DocNode {
  type: { name: string };
  attrs: Record<string, unknown>;
  text?: string;
  isTextblock: boolean;
  isInline: boolean;
  isLeaf: boolean;
  childCount: number;
  child: (index: number) => DocNode;
}

export const LIMITS = {
  /** 整篇源代码的字数，包括标签和 Markdown 符号 */
  length: 140_000,
  /** 整篇源代码的 UTF-8 字节数。排版慢的文字每个占 2 到 3 个字节 */
  bytes: 240 * 1024,
  /** 一段的字数；标题、列表项、单元格也是段，代码块里每一行算一段 */
  paragraph: 2000,
  /**
   * 连续不断的一串字母，只管靠空格分词的文字（阿拉伯文、印地文、俄文等）：页面允许在词中间
   * 换行，每换一行都要把整个词重新排一遍
   */
  word: 100,
  /** 一张表格的列数，跨列的按跨的列数算 */
  columns: 100,
  /** 段落、标题、列表项，加上单元格（合并的按展开后算） */
  blocks: 4000,
  /** 标题、链接、代码块 */
  parts: 1500,
  /** 图片、公式、附件、流程图、分栏等，只能是原文里有的，但可以重复很多次 */
  objects: 300,
  /** 引用、列表、表格等一层套一层的层数 */
  depth: 100,
};

type Key = keyof typeof LIMITS;

interface Amount {
  /** 有多少。EXCESS 里的几项是所有超过上限的部分之和，没有超过时是 0 */
  n: number;
  /** EXCESS 里的几项：最长的那个有多长 */
  longest?: number;
  /** 最长的那一段是代码里的一行 */
  code?: boolean;
  /** 在哪里，直接给人看 */
  where?: string;
}
export type Measure = Partial<Record<Key, Amount>>;

const EXCESS = ['paragraph', 'word'] as const;
type Excess = (typeof EXCESS)[number];

const MESSAGES: Record<Key, (it: Amount) => string> = {
  length: it =>
    `正文太长：共 ${it.n} 字（包括格式的代码），最多 ${LIMITS.length} 字，请拆成多篇`,
  bytes: it =>
    `正文太长：共 ${Math.ceil(it.n / 1024)} KB（包括格式的代码），最多 ${LIMITS.bytes / 1024} KB，请拆成多篇`,
  paragraph: it =>
    `${it.where}太长：有 ${it.longest} 字，` +
    (it.code
      ? `代码一行最多 ${LIMITS.paragraph} 字，请换行`
      : `一段最多 ${LIMITS.paragraph} 字，请分成几段`),
  word: it =>
    `${it.where}有连续 ${it.longest} 个字母没有空格，最多 ${LIMITS.word} 个，请加上空格或分开写`,
  columns: it =>
    `${it.where}太宽：有 ${it.n} 列，最多 ${LIMITS.columns} 列（跨列的单元格按跨的列数算），请拆成几张表格`,
  blocks: it =>
    `段落、列表项和单元格太多：共 ${it.n} 个，最多 ${LIMITS.blocks} 个（合并的单元格按展开后算），请拆成多篇`,
  parts: it =>
    `标题、链接和代码块太多：共 ${it.n} 个，最多 ${LIMITS.parts} 个，请拆成多篇`,
  objects: it =>
    `图片、公式、附件、流程图、分栏等太多：共 ${it.n} 个，最多 ${LIMITS.objects} 个，请拆成多篇`,
  depth: it =>
    `嵌套太深：有 ${it.n} 层，引用、列表、表格等最多套 ${LIMITS.depth} 层，请减少层数`,
};

/** 超过上限，message 可以直接给人看 */
export class ContributeLimitError extends Error {}

/**
 * 超过上限时抛出 ContributeLimitError。原文本来就超过的，可以比原文再多上限的 5%，这样改几个字
 * 不会被拒绝；original 只在超过时才用到
 */
export const refuseOver = (
  now: Measure,
  original: () => Measure,
  prefix = '',
) => {
  let had: Measure | undefined;
  for (const key of Object.keys(LIMITS) as Key[]) {
    const it = now[key];
    const limit = EXCESS.includes(key as Excess) ? 0 : LIMITS[key];
    if (!it || it.n <= limit) continue;
    had ??= original();
    const before = had[key]?.n ?? 0;
    if (before <= limit || it.n > before + LIMITS[key] * 0.05)
      throw new ContributeLimitError(prefix + MESSAGES[key](it));
  }
};

/** 整篇的长度。原文已经太长时，新写的部分也不能超过上限，不能把它整篇换成别的 */
export function refuseLong(now: string, original: string) {
  const length = measureLength(now);
  refuseOver(length, () => measureLength(original));
  if (length.length!.n <= LIMITS.length && length.bytes!.n <= LIMITS.bytes)
    return;
  const pieces = (text: string) => text.split(/\n|(?<=>)/);
  const had = new Set(pieces(original));
  const added = pieces(now)
    .filter(it => !had.has(it))
    .join('');
  refuseOver(
    measureLength(added),
    () => ({}),
    '原文已经太长，新写的部分要少一些。',
  );
}

const measureLength = (source: string): Measure => ({
  length: { n: source.length },
  bytes: { n: new TextEncoder().encode(source).length },
});

/** 不靠空格分词的：西文（网址、编码很长是正常的）、中日韩文、泰文、老挝文、缅甸文、高棉文等 */
const UNSPACED =
  '\\0-\\u024f\\u0e00-\\u0eff\\u1000-\\u109f\\u1780-\\u17ff\\u1950-\\u19df\\u1a00-\\u1aaf\\u2e80-\\ua4cf\\ua960-\\uaadf\\uac00-\\ud7ff\\uf900-\\ufaff\\uff00-\\uffef\\u{20000}-\\u{3ffff}';
const LONG_WORD = new RegExp(
  `(?:(?![${UNSPACED}])[\\p{L}\\p{M}\\u200c\\u200d]){${LIMITS.word + 1},}`,
  'gu',
);

/** 逐段看长度，记下最长的一段、最长的词在哪里 */
class Paragraphs {
  private count = 0;
  readonly found: Measure = {
    paragraph: { n: 0 },
    word: { n: 0 },
  };
  /** lines：一段文字，或者一段代码的各行 */
  add(lines: string[], code: boolean) {
    this.count++;
    for (const line of lines) {
      this.over('paragraph', line.length, line, code);
      for (const [word] of line.matchAll(LONG_WORD))
        this.over('word', [...word].length, word, code);
    }
  }
  private over(key: Excess, size: number, text: string, code: boolean) {
    if (size <= LIMITS[key]) return;
    const it = this.found[key]!;
    it.n += size - LIMITS[key];
    if (size <= (it.longest ?? 0)) return;
    it.longest = size;
    it.code = code;
    const start = [...text.trim().replace(/\s+/g, ' ').slice(0, 40)]
      .slice(0, 20)
      .join('');
    it.where =
      `第 ${this.count} 段${code ? '代码里有一行' : ''}` +
      (start && `（开头是“${start}”）`);
  }
}

/** 单元格跨几行几列；编辑器留着认不出来的写法，按循环时会当成的数算 */
const spanOf = (value: unknown) =>
  Math.max(1, Number(value) || 0, parseInt(String(value), 10) || 0);

/** 一张表格的列数，和编辑器补齐单元格时的算法一样 */
function columnsOf(table: DocNode) {
  const rows = table.childCount;
  /** 每行开始时，从上面跨下来的列数的变化 */
  const change = new Float64Array(rows + 1);
  let hanging = 0;
  let columns = 0;
  for (let i = 0; i < rows; i++) {
    hanging += change[i];
    const row = table.child(i);
    let own = 0;
    for (let j = 0; j < row.childCount; j++) {
      const { colspan, rowspan, colwidth } = row.child(j).attrs;
      const [across, down] = [spanOf(colspan), spanOf(rowspan)];
      own += across;
      if (down > 1 && i + 1 < rows) {
        change[i + 1] += across;
        change[Math.min(rows, i + down)] -= across;
      }
      if (Array.isArray(colwidth)) columns = Math.max(columns, colwidth.length);
    }
    columns = Math.max(columns, own + hanging);
  }
  return columns;
}

const TEXT_TYPES = new Set(['text', 'hardBreak', 'emoji', 'horizontalRule']);
const PARTS = new Set(['heading', 'inlineLink', 'blockLink', 'codeBlock']);

/** 没写完、没成为链接的 [a](b 也按链接算：Markdown 每次打开都要从它读到一段的末尾 */
const openLinks = (text: string) => text.split('](').length - 1;

/** 编辑器读出的文档有多少内容 */
export function measureDoc(doc: DocNode, markdown: boolean): Measure {
  let [blocks, parts, objects, depth, tables] = [0, 0, 0, 0, 0];
  const columns: Amount = { n: 0 };
  const paragraphs = new Paragraphs();
  const visit = (node: DocNode, level: number) => {
    const { name } = node.type;
    depth = Math.max(depth, level);
    if (PARTS.has(name)) parts++;
    else if (name === 'flipGrid' || (node.isLeaf && !TEXT_TYPES.has(name)))
      objects++;
    if (name === 'table') {
      tables++;
      const n = columnsOf(node);
      blocks += n * node.childCount;
      if (n > columns.n) {
        columns.n = n;
        columns.where = `第 ${tables} 张表格`;
      }
    }
    if (node.isTextblock) {
      let text = '';
      for (let i = 0; i < node.childCount; i++)
        text += node.child(i).text ?? ' ';
      const code = name === 'codeBlock';
      if (markdown && !code) parts += openLinks(text);
      paragraphs.add(code ? text.split('\n') : [text], code);
    }
    // 单元格里的第一段已经按格数过
    if (node.isTextblock || (node.isLeaf && !node.isInline)) blocks++;
    for (let i = 0; i < node.childCount; i++) {
      if (/^table(?:Cell|Header)$/.test(name) && i === 0) blocks--;
      visit(node.child(i), node.isTextblock ? level : level + 1);
    }
  };
  visit(doc, 0);
  return {
    ...paragraphs.found,
    columns,
    blocks: { n: blocks },
    parts: { n: parts },
    objects: { n: objects },
    depth: { n: depth },
  };
}

const FENCE = /^[ \t>]*(?:(?:[-*+]|\d{1,9}[.)])[ \t]+)*(`{3,}|~{3,})([^]*)$/;
/** 引用和列表的符号 */
const PREFIX = /^[ \t>]*(?:(?:[-*+]|\d{1,9}[.)])[ \t]+)*/;
/** 列表项、标题、提示块和公式块的开头，前面没有空行也是新的一段 */
const NEW_PARAGRAPH = /^[ \t>]*(?:(?:[-*+]|\d{1,9}[.)]|#{1,6})[ \t]|:::|\$\$)/;
/** 表格第二行 |---|:-:| */
const DELIMITERS = /^[|: \t-]*-[|: \t-]*$/;

/**
 * 读成文档之前先看一遍 Markdown：太长的一段、太宽的表格，编辑器读的时候就停不下来。只是先拦住
 * 常见的，看错了也没有关系：总长有限，读完还要按文档再数。HTML 段落（<table> 等）不看
 */
function scanMarkdown(source: string): Measure {
  const paragraphs = new Paragraphs();
  let fence = '';
  /** 正在读的一段；代码是各行 */
  let lines: string[] = [];
  let columns = 0;
  const wide: Amount = { n: 0 };
  let [cells, tables, links] = [0, 0, 0];
  const end = () => {
    if (lines.length > 0) {
      const text = lines.join('\n');
      if (!fence) links += openLinks(text);
      paragraphs.add(fence ? lines : [text], !!fence);
    }
    lines = [];
  };
  const isHTML = () => /^<(?:!|[^>]*>)/.test(lines[0] ?? '');
  for (const line of source.split(/\r\n?|\n/)) {
    const [, mark = '', rest = ''] = FENCE.exec(line) ?? [];
    if (fence) {
      if (mark.startsWith(fence) && !rest.trim()) {
        end();
        fence = '';
      } else lines.push(line);
      continue;
    }
    const body = line.replace(PREFIX, '');
    if (mark && !(mark[0] === '`' && rest.includes('`'))) {
      if (!isHTML()) end();
      lines = [];
      fence = mark;
      columns = 0;
      continue;
    }
    if (!body.trim()) {
      if (!isHTML()) end();
      lines = [];
      columns = 0;
      continue;
    }
    if (isHTML()) continue;
    if (columns > 0) {
      end();
      cells += columns;
    } else if (
      lines[lines.length - 1]?.includes('|') &&
      DELIMITERS.test(body)
    ) {
      columns = body
        .trim()
        .replace(/^\||\|$/g, '')
        .split('|').length;
      cells += columns;
      tables++;
      if (columns > wide.n) {
        wide.n = columns;
        wide.where = `第 ${tables} 张表格`;
      }
    } else if (NEW_PARAGRAPH.test(line)) end();
    lines.push(body);
  }
  if (!isHTML()) end();
  return {
    ...paragraphs.found,
    columns: wide,
    blocks: { n: cells },
    parts: { n: links },
  };
}

const TAG = /<(\/?)([a-z][^\s/>'"<]*)(?:"[^"]*"|'[^']*'|[^'"<>])*>/gi;
/** 没有结尾的标签，和可以不写结尾、下一个开始时自动结束的 */
const UNCLOSED =
  /^(?:area|base|br|col|embed|hr|img|input|link|meta|source|track|wbr|p|li|td|th|tr|thead|tbody|tfoot|dt|dd)$/i;

/** HTML 标签套得很深时，浏览器读一遍就要很久 */
function scanHTML(source: string): Measure {
  let [level, depth] = [0, 0];
  for (const [, slash, name] of source.matchAll(TAG)) {
    if (UNCLOSED.test(name)) continue;
    level = Math.max(0, level + (slash ? -1 : 1));
    depth = Math.max(depth, level);
  }
  return { depth: { n: depth } };
}

/** 读成文档之前就能数的 */
export const measureSource = (source: string, markdown: boolean): Measure =>
  markdown ? scanMarkdown(source) : scanHTML(source);
