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
interface Typed {
  type: { name: string };
  attrs: Record<string, unknown>;
}
interface DocNode extends Typed {
  marks: readonly Typed[];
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
  /**
   * 一段的字数；标题、列表项、单元格也是段，代码块里每一行算一段。显示出来的都算，包括链接的
   * 文字、图片说明、公式等（SHOWN）；单独成块的各算一段。Markdown 里链接和图片的地址不算，另有
   * 上限
   */
  paragraph: 2000,
  /**
   * 连续不断的一串字母，只管靠空格分词的文字（阿拉伯文、印地文、俄文等）：页面允许在词中间
   * 换行，每换一行都要把整个词重新排一遍
   */
  word: 100,
  /** Markdown 里一个链接或图片的地址的字数 */
  address: 2000,
  /** Markdown 源代码的一行，代码块里的不算：表格的一行有很多格时，编辑页的源代码很久才能显示 */
  line: 20_000,
  /** 一张表格的列数，跨列的按跨的列数算 */
  columns: 100,
  /** 段落、标题、列表项，加上单元格（合并的按展开后算） */
  blocks: 4000,
  /** 标题、链接、代码块、提示块 */
  parts: 1500,
  /**
   * 图片、公式、附件、流程图等，只能是原文里有的，但可以重复很多次；还有单独成块的链接、分栏和它的
   * 每一列，每个都比一段文字慢得多，分栏套分栏时更慢
   */
  objects: 300,
  /**
   * 所有流程图和公式的源代码一共的字数：新的不能加，但原文里很大的一个可以重复很多次，每次都要
   * 重新画
   */
  drawn: 10_000,
  /**
   * 带提示的文字，按编辑器分成的小段算：中间有粗体等其他格式时，一处提示分成好几小段，每小段
   * 都单独画，用时是小段数的平方
   */
  tips: 500,
  /** 引用、列表、表格等一层套一层的层数 */
  depth: 100,
};

type Key = keyof typeof LIMITS;

/** 逐个比较长度的几项，其余的比较总数 */
const EACH = ['paragraph', 'word', 'address', 'line'] as const;
type Each = (typeof EACH)[number];

interface Amount {
  n: number;
  /** 在哪里，直接给人看 */
  where?: string;
}
/** 超过上限的一段、一行代码、一个词或一个地址 */
interface Long {
  size: number;
  text: string;
  kind: 'text' | 'cell' | 'code' | 'other';
  where: string;
}
export type Measure = Partial<
  Record<Exclude<Key, Each>, Amount> & Record<Each, Long[]>
>;

const MESSAGES: {
  [K in Key]: (it: K extends Each ? Long : Amount) => string;
} = {
  length: it =>
    `正文太长：共 ${it.n} 字（包括格式的代码），最多 ${LIMITS.length} 字，请拆成多篇`,
  bytes: it =>
    `正文太长：共 ${Math.ceil(it.n / 1024)} KB（包括格式的代码），最多 ${LIMITS.bytes / 1024} KB，请拆成多篇`,
  paragraph: it =>
    `${it.where}太长：有 ${it.size} 字，` +
    {
      text: `一段最多 ${LIMITS.paragraph} 字，请分成几段`,
      cell: `一格最多 ${LIMITS.paragraph} 字，请精简，或者拆成几行`,
      code: `代码一行最多 ${LIMITS.paragraph} 字，请换行`,
      other: `最多 ${LIMITS.paragraph} 字，请精简`,
    }[it.kind],
  word: it =>
    `${it.where}有连续 ${it.size} 个字母没有空格，最多 ${LIMITS.word} 个，请加上空格或分开写`,
  address: it =>
    `${it.where}里有一个链接或图片的地址太长：有 ${it.size} 字，最多 ${LIMITS.address} 字，请换成短一些的地址`,
  line: it =>
    `${it.where}太长：有 ${it.size} 字，源代码一行最多 ${LIMITS.line} 字，请换行，表格可以拆成几张`,
  columns: it =>
    `${it.where}太宽：有 ${it.n} 列，最多 ${LIMITS.columns} 列（跨列的单元格按跨的列数算），请拆成几张表格`,
  blocks: it =>
    `段落、列表项和单元格太多：共 ${it.n} 个，最多 ${LIMITS.blocks} 个（合并的单元格按展开后算），请拆成多篇`,
  parts: it =>
    `标题、链接、代码块和提示块太多：共 ${it.n} 个，最多 ${LIMITS.parts} 个，请拆成多篇`,
  objects: it =>
    `图片、公式、附件、流程图、分栏和它的列、单独成块的链接等太多：共 ${it.n} 个，最多 ${LIMITS.objects} 个，请拆成多篇`,
  drawn: it =>
    `流程图和公式的源代码太多：共 ${it.n} 字，最多 ${LIMITS.drawn} 字，请减少一些，或者拆成多篇`,
  tips: it =>
    `带提示的文字太多或太零碎：共 ${it.n} 小段，最多 ${LIMITS.tips} 小段（中间有粗体等格式时算好几小段），请减少提示，或者去掉其中的格式`,
  depth: it =>
    `嵌套太深：有 ${it.n} 层，引用、列表、表格等最多套 ${LIMITS.depth} 层，请减少层数`,
};

/** 超过上限，message 可以直接给人看 */
export class ContributeLimitError extends Error {}

/** before 改成 now 加了或者去掉几个字，多的那个；只去掉连着的一段，不管多长都算一个。超过 most 时不再往下数 */
function changesIn(now: string, before: string, most: number) {
  let [end, stop, start] = [now.length, before.length, 0];
  while (start < end && start < stop && now[start] === before[start]) start++;
  while (end > start && stop > start && now[end - 1] === before[stop - 1]) {
    end--;
    stop--;
  }
  const between = end - start <= most ? Math.max(end - start, 1) : Infinity;
  // 一共加了、去掉了 n 个字时，在每条对角线（i - j = k）上最远能到哪里（Myers 的比较算法）
  const width = 2 * most + 1;
  const far = new Int32Array(2 * width + 1).fill(start);
  for (let n = 0; n <= 2 * most; n++) {
    for (let k = -n; k <= n; k += 2) {
      const [less, more] = [far[width + k - 1] + 1, far[width + k + 1]];
      let i =
        n === 0 ? start : k === -n || (k !== n && less <= more) ? more : less;
      while (i < end && i - k < stop && now[i] === before[i - k]) i++;
      far[width + k] = i;
      if (i >= end && i - k >= stop)
        return Math.min(between, (n + Math.abs(end - stop)) / 2);
    }
  }
  return between;
}

/**
 * 不是原文里有的、也不是只改了少量字的那一个；都是时没有。原文里的一个只能对应一个，所有的
 * 加起来最多改 most 个字
 */
function newIn(now: Long[], original: Long[], most: number) {
  const key = (it: Long) => (it.kind === 'code' ? 'code ' : 'text ') + it.text;
  const same = new Map<string, number>();
  const count = (it: Long, n: number) =>
    same.set(key(it), (same.get(key(it)) ?? 0) + n);
  for (const it of now) count(it, 1);
  const before = original.filter(it => {
    if (!same.get(key(it))) return true;
    count(it, -1);
    return false;
  });
  const left = now.filter(it => {
    if (!same.get(key(it))) return false;
    count(it, -1);
    return true;
  });
  if (before.length === 0)
    return left.reduce<Long | undefined>(
      (a, b) => (a && a.size >= b.size ? a : b),
      undefined,
    );
  let from = 0;
  for (const it of left) {
    const at = before.findIndex((old, i) => {
      if (i < from || (it.kind === 'code') !== (old.kind === 'code'))
        return false;
      const changes = changesIn(it.text, old.text, most);
      if (changes > most) return false;
      most -= changes;
      return true;
    });
    if (at === -1) return it;
    from = at + 1;
  }
}

/**
 * 超过上限时抛出 ContributeLimitError。原文本来就超过的，总数可以比原文再多上限的 5%；太长的
 * 段落要是原文里就有的，最多改这么多字，不能换成别的。这样改几个字不会被拒绝。original 只在
 * 超过时才用到
 */
export const refuseOver = (
  now: Measure,
  original: () => Measure,
  prefix = '',
) => {
  let had: Measure | undefined;
  const refuse = (message: string) => {
    throw new ContributeLimitError(prefix + message);
  };
  for (const key of Object.keys(LIMITS) as Key[]) {
    const more = LIMITS[key] * 0.05;
    if (isEach(key)) {
      const long = now[key];
      if (!long?.length) continue;
      had ??= original();
      const it = newIn(long, had[key] ?? [], more);
      if (it) refuse(MESSAGES[key](it));
      continue;
    }
    const it = now[key];
    if (!it || it.n <= LIMITS[key]) continue;
    had ??= original();
    const before = had[key]?.n ?? 0;
    if (before <= LIMITS[key] || it.n > before + more)
      refuse(MESSAGES[key](it));
  }
};
const isEach = (key: Key): key is Each => EACH.includes(key as Each);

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

/** 逐段看长度，记下超过上限的 */
class Paragraphs {
  private count = 0;
  readonly found: Record<Each, Long[]> = {
    paragraph: [],
    word: [],
    address: [],
    line: [],
  };
  /**
   * @param text 一段文字，或者一段代码
   * @param cell 在哪张表格的哪一行
   * @param shown 提示里写的开头，和 text 不同时才要
   */
  add(text: string, kind: Long['kind'], cell = '', shown = '') {
    this.count++;
    this.check(text, kind, cell || `第 ${this.count} 段`, shown);
  }
  /** 不在段落里的文字，比如附件名；流程图是代码。label 是给人看的名称 */
  addOther(text: string, label: string, kind: Long['kind'] = 'other') {
    this.check(text, kind, label);
  }
  private check(text: string, kind: Long['kind'], place: string, shown = '') {
    for (const line of kind === 'code' ? text.split('\n') : [text]) {
      this.over('paragraph', line.length, line, kind, place, shown);
      for (const [word] of line.matchAll(LONG_WORD))
        this.over('word', [...word].length, word, kind, place);
    }
  }
  /** Markdown 源代码的第几行 */
  addLine(line: string, number: number) {
    this.over('line', line.length, line, 'text', `源代码第 ${number} 行`);
  }
  /** Markdown 的一段：链接和图片的地址另外算 */
  addMarkdown(source: string, cell = '') {
    const { text, addresses } = withoutAddresses(source);
    this.add(text, cell ? 'cell' : 'text', cell, source);
    const place = cell || `第 ${this.count} 段`;
    for (const it of addresses)
      this.over('address', it.length, it, 'text', place);
  }
  private over(
    key: Each,
    size: number,
    text: string,
    kind: Long['kind'],
    place: string,
    shown = '',
  ) {
    if (size <= LIMITS[key]) return;
    const start = [...(shown || text).trim().replace(/\s+/g, ' ').slice(0, 40)]
      .slice(0, 20)
      .join('');
    const where =
      place +
      (kind === 'code' ? '代码里有一行' : '') +
      (start && `（开头是“${start}”）`);
    this.found[key].push({ size, text, kind, where });
  }
}

/** 地址里可以有的字。会成为其他格式的不算在内，看错了就当作正文 */
const IN_ADDRESS = '[^\\s()<>\\[\\]\\\\`*$^{}|]';
/** [文字](地址 或 ![说明](地址，后面是 ) 或者空格和标题 */
const ADDRESS = new RegExp(
  `(^|[^\\\\])\\[([^\\[\\]\\\\<>\`]*)\\]\\(((?:${IN_ADDRESS}|\\(${IN_ADDRESS}*\\))+)(?=[)\\s])`,
  'g',
);

/** 一段 Markdown 里链接和图片的地址，以及去掉它们以后的文字 */
function withoutAddresses(source: string) {
  const addresses: string[] = [];
  const take = (text: string) =>
    text.replace(ADDRESS, (all, before, label, address) => {
      if (/==|\+\+|~~/.test(address.slice(0, -1))) return all;
      addresses.push(address);
      return `${before}${label} `;
    });
  // 第二遍是图片外面的链接：[![说明](地址)](地址)
  return { text: take(take(source)), addresses };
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

const names = (list: Record<string, string>) =>
  new Set(
    Object.entries(list).flatMap(([type, attrs]) =>
      attrs.split(' ').map(attr => `${type}.${attr}`),
    ),
  );

const CELL =
  'colspan rowspan colwidth bgcolor verticalAlign fontSize fontWeight';
const LINK = 'target rel type download';
const PLAYER = 'src poster controls autoplay loop muted';
const UPLOAD = 'fileType progress tempId';
/**
 * 节点和标记里不会当作文字显示的属性：地址、编号、颜色、尺寸等；* 是所有类型。不在这里的都按
 * 显示的文字算长度，新增的节点忘了登记时不会漏掉
 */
const NOT_SHOWN = names({
  '*': 'indent textAlign',
  heading: 'id level',
  orderedList: 'start type',
  taskItem: 'checked',
  alert: 'id variant type',
  details: 'open',
  flipGridColumn: 'width',
  tableHeader: CELL,
  tableCell: CELL,
  inlineLink: LINK,
  blockLink: LINK,
  image: 'src width height',
  inlineAttachment: 'url size type',
  blockAttachment: 'url view height type',
  flow: 'class width align',
  iframe: 'class width height type align',
  youtube: 'start width height',
  video: `${PLAYER} width align`,
  audio: PLAYER,
  uploadProgress: UPLOAD,
  inlineUploadProgress: UPLOAD,
  textStyle:
    'backgroundColor color fontFamily fontSize lineHeight verticalAlign',
  highlight: 'color',
});

/** 会当作文字显示的，审核预览、编辑页、读者页有一处显示就算；值是提示里的名称 */
const SHOWN: Record<string, string> = {
  'inlineLink.title': '链接的文字',
  'inlineLink.href': '链接的地址', // 没有文字时
  'blockLink.title': '链接的文字',
  'blockLink.href': '链接的地址',
  'emoji.name': '表情', // 认不出来时
  'image.alt': '图片说明', // 图片打不开时
  'image.title': '图片说明',
  'inlineAttachment.title': '附件名',
  'blockAttachment.title': '附件名',
  'blockAttachment.size': '附件大小',
  'audio.title': '音频标题',
  'codeBlock.title': '代码块标题',
  'codeBlock.language': '代码语言',
  'flow.code': '流程图',
  'inlineMath.latex': '公式', // 写错时显示源代码
  'blockMath.latex': '公式',
  'iframe.src': '内嵌页面的地址', // 预览时
  'youtube.src': '内嵌页面的地址',
  'uploadProgress.fileName': '文件名',
  'inlineUploadProgress.fileName': '文件名',
  'tooltip.tooltip': '文字的提示', // 鼠标移上去时
};

/** 有没有登记过一个属性会不会显示；测试检查编辑器所有的属性都登记过 */
export const isListed = (type: string, attr: string) =>
  `${type}.${attr}` in SHOWN || isNotShown(type, attr);
const isNotShown = (type: string, attr: string) =>
  NOT_SHOWN.has(`${type}.${attr}`) || NOT_SHOWN.has(`*.${attr}`);

/** 一个节点或标记的属性里会显示的文字：[属性, 文字] */
const shownIn = ({ type: { name }, attrs }: Typed) =>
  Object.entries(attrs)
    .filter(
      ([attr, value]) =>
        (value ?? '') !== '' &&
        typeof value !== 'boolean' &&
        !isNotShown(name, attr) &&
        !(name === 'inlineLink' && attr === 'href' && attrs.title),
    )
    .map(([attr, value]) => [`${name}.${attr}`, String(value)]);

const TEXT_TYPES = new Set(['text', 'hardBreak', 'emoji', 'horizontalRule']);
const DRAWN = new Set(['flow', 'inlineMath', 'blockMath']);

/**
 * 用组件画的节点和标记（addNodeView、addMarkView），以及管住它们数量的上限。每一个都比普通文字
 * 慢得多，很多还要每加一个就把已有的过一遍，所以都要有数量上限。测试检查编辑器里所有这样的节点
 * 和标记都登记过，并且真的会算进去；新增组件时先量贴近上限时要多久，再登记
 */
export const COMPONENTS: Record<
  string,
  'blocks' | 'parts' | 'objects' | 'tips'
> = {
  tooltip: 'tips',
  codeBlock: 'parts',
  inlineLink: 'parts',
  blockLink: 'parts', // 也算在 objects 里
  alert: 'parts',
  flipGridColumn: 'objects',
  flipGrid: 'objects',
  image: 'objects',
  video: 'objects',
  audio: 'objects',
  iframe: 'objects',
  flow: 'objects',
  inlineMath: 'objects',
  blockMath: 'objects',
  inlineAttachment: 'objects',
  blockAttachment: 'objects',
  uploadProgress: 'objects',
  inlineUploadProgress: 'objects',
  excalidraw: 'objects',
  // 不用 React 画，但有自己的界面；里面至少有一段文字
  table: 'blocks',
  taskItem: 'blocks',
  details: 'blocks',
  detailsContent: 'blocks',
};

/** 没写完、没成为链接的 [a](b 也按链接算：Markdown 每次打开都要从它读到一段的末尾 */
const openLinks = (text: string) => text.split('](').length - 1;

const rowOf = (table: number, row: number) =>
  `第 ${table} 张表格第 ${row} 行的一格`;

/** 编辑器读出的文档有多少内容 */
export function measureDoc(doc: DocNode, markdown: boolean): Measure {
  let [blocks, parts, objects, drawn, depth, tables] = [0, 0, 0, 0, 0, 0];
  let tips = 0;
  const columns: Amount = { n: 0 };
  const paragraphs = new Paragraphs();
  const addOther = ([attr, text]: string[]) =>
    paragraphs.addOther(
      text,
      SHOWN[attr] ?? '一处内容',
      attr === 'flow.code' ? 'code' : 'other',
    );
  /** 一段的全部文字，包括里面的链接、公式等 */
  const textOf = (block: DocNode) => {
    let text = '';
    let last: string[] = [];
    for (let i = 0; i < block.childCount; i++) {
      const it = block.child(i);
      if (it.marks.some(mark => COMPONENTS[mark.type.name] === 'tips')) tips++;
      // 一个标记里的文字可以分成几个节点，只算一次
      const marked: string[] = [];
      for (const [attr, value] of it.marks.flatMap(shownIn)) {
        marked.push(attr + value);
        if (last.includes(attr + value)) continue;
        // 提示不在这一段里面，是单独显示的
        if (attr === 'tooltip.tooltip') addOther([attr, value]);
        else text += value;
      }
      last = marked;
      text +=
        it.text ??
        (shownIn(it)
          .map(([, value]) => value)
          .join(' ') ||
          ' ');
    }
    return text;
  };
  const visit = (node: DocNode, level: number, cell: string) => {
    const { name } = node.type;
    depth = Math.max(depth, level);
    if (name === 'heading' || COMPONENTS[name] === 'parts') parts++;
    if (
      COMPONENTS[name] === 'objects' ||
      (node.isLeaf && !TEXT_TYPES.has(name) && name !== 'inlineLink')
    )
      objects++;
    if (DRAWN.has(name))
      drawn += String(node.attrs.code ?? node.attrs.latex ?? '').length;
    const table = name === 'table' && ++tables;
    if (table) {
      const n = columnsOf(node);
      blocks += Math.max(n, 1) * node.childCount; // 没有格的表格也要画
      if (n > columns.n) {
        columns.n = n;
        columns.where = `第 ${table} 张表格`;
      }
    }
    if (node.isTextblock) {
      const text = textOf(node);
      const code = name === 'codeBlock';
      if (markdown && !code) parts += openLinks(text);
      paragraphs.add(text, code ? 'code' : cell ? 'cell' : 'text', cell);
    }
    // 段落里面的已经算在那一段里
    if (!node.isInline) shownIn(node).forEach(addOther);
    // 单元格里的第一段已经按格数过
    if (node.isTextblock || (node.isLeaf && !node.isInline)) blocks++;
    for (let i = 0; i < node.childCount; i++) {
      if (/^table(?:Cell|Header)$/.test(name) && i === 0) blocks--;
      visit(
        node.child(i),
        node.isTextblock ? level : level + 1,
        table ? rowOf(table, i + 1) : cell,
      );
    }
  };
  visit(doc, 0, '');
  return {
    ...paragraphs.found,
    columns,
    blocks: { n: blocks },
    parts: { n: parts },
    objects: { n: objects },
    drawn: { n: drawn },
    tips: { n: tips },
    depth: { n: depth },
  };
}

const FENCE = /^[ \t>]*(?:(?:[-*+]|\d{1,9}[.)])[ \t]+)*(`{3,}|~{3,})([^]*)$/;
/** 引用和列表的符号 */
const PREFIX = /^[ \t>]*(?:(?:[-*+]|\d{1,9}[.)])[ \t]+)*/;
/** 列表项、标题、提示块和公式块的开头，前面没有空行也是新的一段 */
const NEW_PARAGRAPH = /^[ \t>]*(?:(?:[-*+]|\d{1,9}[.)]|#{1,6})[ \t]|:::|\$\$)/;
/** --- 或 * * * */
const RULE = /^([-*_])(?:[ \t]*\1){2,}[ \t]*$/;
/** 表格第二行 |---|:-:| */
const DELIMITERS = /^\|? *:?-+:? *(?:\| *:?-+:? *)*\|? *$/;

const quotesOf = (prefix: string) => prefix.split('>').length;

/** 表格的一行有哪几格：\| 不分格，开头和结尾的 | 可以不写 */
function cellsOf(row: string) {
  const cells: string[] = [];
  let [from, escaped] = [0, false];
  const text = row.trim();
  for (let i = 0; i < text.length; i++) {
    if (text[i] === '|' && !escaped) {
      cells.push(text.slice(from, i));
      from = i + 1;
    }
    escaped = text[i] === '\\' && !escaped;
  }
  cells.push(text.slice(from));
  if (!cells[0].trim()) cells.shift();
  if (!cells[cells.length - 1]?.trim()) cells.pop();
  return cells;
}

/**
 * 读成文档之前先看一遍 Markdown：太长的一段、太宽的表格，编辑器读的时候就停不下来。只是先拦住
 * 常见的，看错了也没有关系：总长有限，读完还要按文档再数。HTML 段落（<table> 等）不看
 */
function scanMarkdown(source: string): Measure {
  const paragraphs = new Paragraphs();
  let fence = '';
  /** 正在读的一段；代码是各行 */
  let lines: string[] = [];
  /** 正在读的表格有几列，不在表格里是 0；读到第几行；行首的引用符号和空格 */
  let [columns, row, margin] = [0, 0, ''];
  /** 上一行的开头；所在列表项的文字从第几格开始；多缩进 4 格以上的是代码，不是表格 */
  let [last, base, afterBlank] = ['', 0, true];
  let isIndented = false;
  const wide: Amount = { n: 0 };
  let [cells, tables, links] = [0, 0, 0];
  const end = () => {
    const text = lines.join('\n');
    if (fence && lines.length > 0) paragraphs.add(text, 'code');
    else if (lines.length > 0) {
      links += openLinks(text);
      paragraphs.addMarkdown(text);
    }
    lines = [];
  };
  const addRow = (body: string) => {
    row++;
    cells += columns;
    links += openLinks(body);
    for (const cell of cellsOf(body))
      paragraphs.addMarkdown(cell, rowOf(tables, row));
  };
  const isHTML = () => /^<(?:!|[^>]*>)/.test(lines[0] ?? '');
  for (const [i, line] of source.split(/\r\n?|\n/).entries()) {
    const [, mark = '', rest = ''] = FENCE.exec(line) ?? [];
    if (fence) {
      if (mark.startsWith(fence) && !rest.trim()) {
        end();
        fence = '';
      } else lines.push(line);
      continue;
    }
    paragraphs.addLine(line, i + 1);
    const [prefix] = PREFIX.exec(line)!;
    const body = line.slice(prefix.length);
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
      afterBlank = true;
      continue;
    }
    const wasIndented = isIndented;
    const indent = prefix.replace(/\t/g, '    ').length;
    if (prefix.trim()) {
      isIndented = /(?: {5}|\t)[ \t]*$/.test(prefix);
      base = indent;
    } else {
      if (afterBlank) base = Math.min(base, indent);
      isIndented = indent >= base + 4;
    }
    afterBlank = false;
    const sameQuote = quotesOf(last) === quotesOf(prefix);
    last = prefix;
    if (isHTML()) continue;
    if (columns > 0) {
      const isRow =
        !NEW_PARAGRAPH.test(line) &&
        !/^</.test(body) &&
        !RULE.test(body) &&
        prefix.trim() === margin.trim() &&
        prefix.length < margin.length + 4;
      if (isRow) {
        addRow(body);
        continue;
      }
      columns = 0; // 表格到这里结束
    }
    const header = lines[lines.length - 1] ?? '';
    const titles = header.includes('|') && DELIMITERS.test(body);
    const isTable = titles && sameQuote && !wasIndented && !isIndented;
    if (isTable && cellsOf(header).length === cellsOf(body).length) {
      lines.pop();
      end();
      tables++;
      [columns, row, margin] = [cellsOf(body).length, 0, prefix];
      if (columns > wide.n) {
        wide.n = columns;
        wide.where = `第 ${tables} 张表格`;
      }
      addRow(header);
      continue;
    }
    if (NEW_PARAGRAPH.test(line)) end();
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
