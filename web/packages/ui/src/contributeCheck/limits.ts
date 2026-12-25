/**
 * 一篇投稿最多能有多少内容。超过以后，审核页、预览、编辑页或读者页打开时会很久没有反应，所以
 * 不能提交，也不能采纳；原文本来就超过的，只要不比原文更多就可以。
 *
 * 这里按编辑器读出的文档数，是准的；提交接口（backend/usecase/contribute_limits.go）没有编辑器，
 * 按源代码估算，上限和 scanMarkdown 都要和这里一致，两边用同一批样例测试
 * （backend/usecase/testdata/contribute_limits.json）。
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
  descendants: (visit: (node: DocNode) => boolean | void) => void;
}

export const LIMITS = {
  /** 控制字符和看不见的字符，表情里的和正常连接字母的不算 */
  hidden: 5000,
  /** 一个单元格跨的行数或列数，列宽的个数也算 */
  span: 100,
  /** 一张表格一行合计的列数 */
  columns: 300,
  /** 全部表格的格数，合并的单元格按展开后算 */
  cells: 10_000,
  headings: 1500,
  links: 3000,
  codeBlocks: 1500,
  /** 分栏 */
  grids: 300,
  flowcharts: 100,
  /** 图片、公式、附件等，只能是原文里有的，但可以重复很多次 */
  objects: 500,
  /** 段落、列表项等 */
  blocks: 40_000,
  /** 各段的“字数 × 中文和其他文字交替的次数”之和，浏览器排版用时和它成正比 */
  mixed: 1_000_000_000,
  /** 各段里粗体、链接、换行等的个数的平方和 */
  inline: 1_000_000_000,
  /** Markdown 各段里 * 和 _ 个数的平方和 */
  emphasis: 16_000_000,
  /** Markdown 各段里 ]( 个数的平方和 */
  brackets: 1_000_000,
  /** Markdown 各段里可能是语法的符号个数的平方和 */
  syntax: 1_000_000_000,
  /** Markdown 里的 HTML 标签，HTML 段落（<table>、<div> 等开头）里的不算 */
  tags: 1000,
};

export type Measure = Record<keyof typeof LIMITS, number>;

const SPLIT = '请拆成多篇';
const MESSAGES: Record<keyof Measure, string> = {
  hidden: `正文里看不见的字符超过 ${LIMITS.hidden} 个，请删除`,
  span: `表格里一个单元格最多跨 ${LIMITS.span} 行或 ${LIMITS.span} 列`,
  columns: `表格一行合计最多 ${LIMITS.columns} 列`,
  cells: `表格太大：合并的单元格展开后，全部表格合计最多 ${LIMITS.cells} 格，${SPLIT}`,
  headings: `标题超过 ${LIMITS.headings} 个，${SPLIT}`,
  links: `链接超过 ${LIMITS.links} 个，${SPLIT}`,
  codeBlocks: `代码块超过 ${LIMITS.codeBlocks} 个，${SPLIT}`,
  grids: `分栏超过 ${LIMITS.grids} 个，${SPLIT}`,
  flowcharts: `流程图超过 ${LIMITS.flowcharts} 个，${SPLIT}`,
  objects: `图片、公式、附件等超过 ${LIMITS.objects} 个，${SPLIT}`,
  blocks: `段落和列表项超过 ${LIMITS.blocks} 个，${SPLIT}`,
  mixed: '有的段落太长，请分成几段',
  inline: '有的段落里粗体、链接、换行等太多，请分成几段',
  emphasis: '有的段落里 * 或 _ 太多，请分成几段，或者放进 ``` 代码块',
  brackets: '有的段落里链接太多，请分成几段',
  syntax: '有的段落里 \\ ` [ : 等符号太多，请分成几段，或者放进 ``` 代码块',
  tags: `HTML 标签超过 ${LIMITS.tags} 个，请放进 \`\`\` 代码块，或者拆成多篇`,
};

/** 超过上限，message 可以直接给人看 */
export class ContributeLimitError extends Error {}

const nothing = (): Measure =>
  Object.fromEntries(Object.keys(LIMITS).map(key => [key, 0])) as Measure;

/** 超过上限、并且比原文还多时抛出 ContributeLimitError；original 只在超过时才用到 */
export const refuseOver = (
  now: Partial<Measure>,
  original: () => Partial<Measure>,
) => {
  const over = (Object.keys(LIMITS) as (keyof Measure)[]).filter(
    key => (now[key] ?? 0) > LIMITS[key],
  );
  if (over.length === 0) return;
  const had = original();
  for (const key of over)
    if (now[key]! > (had[key] ?? 0))
      throw new ContributeLimitError(MESSAGES[key]);
};

// 零宽连接符、非连接符、变体选择符：跟在看得见的字符后面是正常写法（表情、波斯文等）
const HIDDEN =
  // eslint-disable-next-line no-control-regex, no-misleading-character-class
  /[\0-\x08\x0b\x0e-\x1f\x7f-\x9f\xad\u034f\u061c\u115f\u1160\u17b4\u17b5\u180b-\u180f\u200b-\u200f\u2028-\u202e\u2060-\u206f\u2800\u3164\ufe00-\ufe0f\ufeff\uffa0\ufff0-\ufffb\u{e0000}-\u{e0fff}]+/gu;
const JOINED = /^(?:[\ufe00-\ufe0f]\u200d?|[\u200c\u200d])/;

const countHidden = (text: string) => {
  let count = 0;
  for (const { 0: run, index } of text.matchAll(HIDDEN)) {
    count += [...run].length;
    if (index > 0) count -= JOINED.exec(run)?.[0].length ?? 0;
  }
  return count;
};

/** 0 西文，1 中日韩文字和标点，2 其他文字和符号；空白没有 */
const scriptOf = (code: number) =>
  code <= 0x20
    ? -1
    : code < 0x250
      ? 0
      : (code >= 0x2e80 && code < 0xa000) ||
          (code >= 0xf900 && code < 0xfb00) ||
          (code >= 0xff00 && code < 0xfff0)
        ? 1
        : 2;

/** 一段文字的“字数 × 交替次数” */
class Mixed {
  private length = 0;
  private switches = 0;
  private last = -1;
  add(text: string) {
    this.length += text.length;
    for (let i = 0; i < text.length; i++) {
      const script = scriptOf(text.charCodeAt(i));
      if (script < 0 || script === this.last) continue;
      if (this.last >= 0) this.switches++;
      this.last = script;
    }
  }
  get cost() {
    return this.length * this.switches;
  }
}

/** 单元格跨几行几列；编辑器留着认不出来的写法，按循环时会当成的数算 */
const spanOf = (value: unknown) =>
  Math.max(1, Number(value) || 0, parseInt(String(value), 10) || 0);

/** 一张表格的列数和展开后的格数，和编辑器补齐单元格时的算法一样 */
function measureTable(table: DocNode, out: Measure) {
  const rows = table.childCount;
  /** 每行开始、结束时，从上面跨下来的列数的变化 */
  const change = new Float64Array(rows + 1);
  let hanging = 0;
  let width = 0;
  for (let i = 0; i < rows; i++) {
    hanging += change[i];
    const row = table.child(i);
    let own = 0;
    for (let j = 0; j < row.childCount; j++) {
      const { colspan, rowspan, colwidth } = row.child(j).attrs;
      const [columns, down] = [spanOf(colspan), spanOf(rowspan)];
      own += columns;
      if (down > 1 && i + 1 < rows) {
        change[i + 1] += columns;
        change[Math.min(rows, i + down)] -= columns;
      }
      const widths = Array.isArray(colwidth) ? colwidth.length : 0;
      out.span = Math.max(out.span, columns, down, widths);
    }
    width = Math.max(width, own + hanging);
  }
  out.columns = Math.max(out.columns, width);
  out.cells += width * rows;
}

const TEXT_TYPES = new Set(['text', 'hardBreak', 'emoji', 'horizontalRule']);
const COUNTED: Record<string, keyof Measure> = {
  heading: 'headings',
  inlineLink: 'links',
  blockLink: 'links',
  codeBlock: 'codeBlocks',
  flipGrid: 'grids',
  flow: 'flowcharts',
};

/** 编辑器读出的文档有多少内容 */
export function measureDoc(doc: DocNode): Measure {
  const out = nothing();
  doc.descendants(node => {
    const { name } = node.type;
    const counted = COUNTED[name];
    if (counted) out[counted]++;
    else if (node.isLeaf && !TEXT_TYPES.has(name)) out.objects++;
    if (name === 'table') measureTable(node, out);
    if (node.isTextblock || (node.isLeaf && !node.isInline)) out.blocks++;
    if (!node.isTextblock) return;
    out.inline += node.childCount ** 2;
    let mixed = new Mixed();
    for (let i = 0; i < node.childCount; i++) {
      const text = node.child(i).text ?? '';
      // 代码里的换行就是换行
      const lines = name === 'codeBlock' ? text.split('\n') : [text];
      lines.forEach((line, n) => {
        if (n > 0) {
          out.mixed += mixed.cost;
          mixed = new Mixed();
        }
        mixed.add(line);
      });
    }
    out.mixed += mixed.cost;
  });
  return out;
}

const FENCE = /^[ \t>]*(?:(?:[-*+]|\d{1,9}[.)])[ \t]+)*(`{3,}|~{3,})([^]*)$/;
const QUOTE = /^(?: {0,3}>[ \t]?)+/;
const PREFIX = /^[ \t>]*(?:(?:[-*+]|\d{1,9}[.)])[ \t]+)*/;
const ITEM = /^([ \t]*)(?:[-*+]|(\d{1,9})[.)])(?:[ \t]|$)/;
const HEADING = /^#{1,6}(?:[ \t]|$)/;
/** 上一行是标题 */
const UNDERLINE = /^(?:=+|-+)[ \t]*$/;
/** 表格第二行 |---|:-:| */
const DELIMITERS = /^[|: \t-]*-[|: \t-]*$/;
/** 这样开头的一段到空行为止都是 HTML，一次读完，里面的标签不慢 */
const HTML_BLOCK =
  /^<\/?(?:address|article|aside|blockquote|center|details|div|dl|dt|dd|fieldset|figure|footer|form|h[1-6]|header|hr|li|main|nav|ol|p|section|summary|table|tbody|td|tfoot|th|thead|tr|ul)(?:[ \t>]|\/>|$)/i;
/** 可能跨过空行的写法：在它后面的 ``` 编辑器不一定当作代码块的开头 */
const SPANNING = /<(?:[!?]|pre|script|style|textarea)|\$\$|\\\[|^[ \t>]*:::/i;
const LINKS = [
  /\]\(/g,
  /:\/\//g,
  /www\./gi,
  /[\w.+-]@[\w-]+\./g,
  /<a[ \t\n]/gi,
];

const count = (text: string, pattern: RegExp) =>
  text.match(pattern)?.length ?? 0;

/** 去掉在一行里开始和结束的 `代码`；前面有反斜杠的 ` 不是开头 */
function withoutCodeSpans(line: string) {
  const runs = [...line.matchAll(/`+/g)];
  /** 每一串 ` 后面，下一串同样长的 */
  const next: number[] = [];
  const seen = new Map<number, number>();
  for (let i = runs.length - 1; i >= 0; i--) {
    next[i] = seen.get(runs[i][0].length) ?? -1;
    seen.set(runs[i][0].length, i);
  }
  let out = '';
  let from = 0;
  for (let i = 0; i < runs.length; i++) {
    const { 0: mark, index } = runs[i];
    if (next[i] < 0 || line[index - 1] === '\\') continue;
    out += line.slice(from, index) + ' ';
    i = next[i];
    from = runs[i].index + mark.length;
  }
  return out + line.slice(from);
}

/**
 * 按源代码估算一篇 Markdown，读成文档之前用：有的写法编辑器要读几分钟，中途停不下来。
 * 分不清是不是新的一段时，算作同一段。``` 代码块里的不算；分不清是不是代码块时，会让编辑器
 * 停不下来的符号还是算。和后端的 scanContributeMarkdown 一致
 */
function scanMarkdown(source: string): Partial<Measure> {
  const out = nothing();
  let fence = '';
  let text = ''; // 代码块以外的全部文字
  /** 正在读的一段 */
  let [stars, links, syntax, lines] = [0, 0, 0, 0];
  let mixed = new Mixed();
  let [inList, inHTML, raw] = [false, false, false];
  /** 从这里开始，``` 不一定是代码块 */
  let unsure = source.startsWith('---');
  const addSymbols = (line: string) => {
    stars += count(line, /[*_]/g);
    links += count(line, /\]\(/g);
    syntax +=
      count(line, /[\\`[\]!:~^=$<]/g) +
      count(line, /</g) + // 每个都要往后找一遍标签的结尾
      (/(?: {2}|\\)$/.test(line) ? 2 : 0);
  };
  /** 正在读的表格的列数，0 表示不在表格里 */
  let columns = 0;
  let previous = '';
  const endOfParagraph = () => {
    out.emphasis += stars ** 2;
    out.brackets += links ** 2;
    out.syntax += syntax ** 2;
    out.mixed += mixed.cost;
    if (lines > 0) out.blocks++;
    stars = links = syntax = lines = 0;
    mixed = new Mixed();
  };
  const endOfBlock = () => {
    endOfParagraph();
    columns = 0;
    previous = '';
    inList = inHTML = raw = false;
  };
  for (const line of source.split(/\r\n?|\n/)) {
    const [, mark = '', rest = ''] = FENCE.exec(line) ?? [];
    if (fence) {
      if (
        mark.startsWith(fence) &&
        !rest.trim() &&
        (unsure || /^ {0,3}[`~]/.test(line))
      ) {
        endOfParagraph();
        fence = '';
        continue;
      }
      if (unsure && line.trim()) addSymbols(line);
      else endOfParagraph();
      const code = new Mixed();
      code.add(line);
      out.mixed += code.cost;
      continue;
    }
    if (mark && !(mark[0] === '`' && rest.includes('`'))) {
      unsure ||= raw || !/^ {0,3}[`~]/.test(line);
      endOfBlock();
      fence = mark;
      out.codeBlocks++;
      continue;
    }
    const quoted = line.replace(QUOTE, '');
    const body = line.replace(PREFIX, '');
    if (!quoted.trim()) {
      endOfBlock();
      continue;
    }
    // 列表项：前面是普通的一段时，缩进 4 格的、不从 1 开始的不算
    const [item, indent = '', number = '1'] = ITEM.exec(quoted) ?? [];
    const isItem =
      item !== undefined &&
      (lines === 0 ||
        inList ||
        (indent.length < 4 && !indent.includes('\t') && Number(number) === 1));
    if (isItem) {
      endOfBlock();
      inList = true;
    }
    if (HEADING.test(body)) {
      out.headings++;
      if (/^ {0,3}#/.test(quoted)) endOfBlock();
    } else if (previous && UNDERLINE.test(body)) out.headings++;
    if (columns > 0) {
      endOfParagraph();
      out.cells += columns;
      out.blocks += columns;
    } else if (previous.includes('|') && DELIMITERS.test(body)) {
      const inner = body.trim().replace(/^\||\|$/g, '');
      columns = inner.split('|').length;
      out.columns = Math.max(out.columns, columns);
      out.cells += columns; // 标题行
    }
    unsure ||= SPANNING.test(line);
    if (lines === 0) [inHTML, raw] = [HTML_BLOCK.test(body), body[0] === '<'];
    if (!inHTML)
      out.tags += count(raw ? body : withoutCodeSpans(body), /<[a-z/]/gi);
    else if (lines === 0) out.tags++;
    lines++;
    previous = body;
    addSymbols(body);
    mixed.add(body);
    text += line + '\n';
  }
  endOfBlock();
  out.links = Math.max(...LINKS.map(pattern => count(text, pattern)));
  return out;
}

/** 不用编辑器就能数的 */
export const measureSource = (
  source: string,
  markdown: boolean,
): Partial<Measure> => ({
  // 一百万个 <td> 光是读成文档就要很久
  ...(markdown
    ? scanMarkdown(source)
    : { cells: count(source, /<t[dh][ \t\n>]/gi) }),
  hidden: countHidden(source),
});
