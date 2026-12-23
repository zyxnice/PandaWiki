/**
 * 投稿新增了什么。前台提交前和后台审核共用。
 *
 * 只有真实编辑器知道一篇正文会显示成什么，所以这里不猜：用和读者页相同的编辑器扩展
 * 把投稿内容和原文各解析成文档，再逐个节点比对。默认拒绝：下面两张表以外的节点
 * （图片、音视频、附件、内嵌页面、流程图、以后新增的类型）和属性，必须原文里已有一模一样的。
 *
 * 解析时不创建编辑器视图（element: null），HTML 由 DOMParser 读成没有窗口的文档，
 * 所以不加载任何地址，也不执行任何内容。
 */
import { getExtensions, type UseTiptapReturn } from '@ctzhian/tiptap';
import { isSafeLinkUrl } from '@ctzhian/tiptap/dist/util/safeUrl';

type Editor = NonNullable<UseTiptapReturn['editor']>;
type Attrs = Record<string, unknown>;
interface DocNode {
  type: string;
  attrs?: Attrs;
  text?: string;
  marks?: { type: string; attrs?: Attrs }[];
  content?: DocNode[];
}

export interface ContributeBody {
  content: string;
  markdown: boolean;
}

export interface ContributeAddition {
  /** 图片、流程图、站内文件…… */
  kind: string;
  /** 地址、流程图代码或属性值 */
  content: string;
  /** 它前面最近的文字，用来找到是哪一处 */
  near: string;
}

/** 只有文字和排版的节点 */
const TEXT_NODES = new Set(
  `doc paragraph text hardBreak heading blockquote horizontalRule
  bulletList orderedList listItem taskList taskItem
  table tableRow tableHeader tableCell
  codeBlock yamlFormat inlineMath blockMath emoji inlineLink blockLink
  alert details detailsSummary detailsContent flipGrid flipGridColumn`.split(
    /\s+/,
  ),
);

/** 其余节点的名称；不在这里的显示类型名 */
const KINDS: Record<string, string> = {
  image: '图片',
  emoji: '图片',
  video: '视频',
  audio: '音频',
  inlineAttachment: '附件',
  blockAttachment: '附件',
  iframe: '内嵌页面',
  youtube: '内嵌页面',
  flow: '流程图',
};

const STYLE_FUNCTIONS =
  /^(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color|color-mix|light-dark|var|calc|min|max|clamp)$/i;

// 编辑器会把这些值原样拼进 style：不能带出别的样式，也不能加载地址
const isStyle = (value: unknown) =>
  !/[;{}\\]|\/\*|.{500}/.test(String(value)) &&
  [...String(value).matchAll(/([\w-]*)\s*\(/g)].every(([, name]) =>
    STYLE_FUNCTIONS.test(name),
  );
const isSize = (value: unknown) =>
  [value].flat().every(it => /^\d{0,5}(\.\d+)?(px|%)?$/.test(String(it ?? '')));
const isFlag = (value: unknown) => /^(true|false)$/.test(String(value));
const isWord = (value: unknown) => /^[\p{L}\p{N}\s_:.-]*$/u.test(String(value));
// 只作为文字显示，或者交给 KaTeX（不加载地址）
const isText = () => true;

/** 可以自由改动的属性，以及它的值必须是什么样 */
const FREE_ATTRS = new Map(
  (
    [
      ['title alt tooltip latex language name size', isText],
      ['id type variant target rel', isWord],
      ['href', isSafeLinkUrl],
      ['open checked controls loop muted', isFlag],
      ['indent level start colspan rowspan colwidth width height', isSize],
      [
        'textAlign align verticalAlign lineHeight fontFamily fontSize fontWeight color backgroundColor bgcolor',
        isStyle,
      ],
    ] as [string, (value: unknown) => boolean][]
  ).flatMap(([names, test]) =>
    names.split(' ').map(name => [name, test] as const),
  ),
);

/** 站内文件带不带访问路径前缀都是同一个文件 */
const withoutBasePath = (value: unknown) =>
  typeof value === 'string'
    ? value.replace(/^(?:\/[\w.~-]+)*(?=\/static-file\/)/, '')
    : value;

/**
 * 用一个新的编辑器实例解析：实例会记住以前文档里的链接定义。
 *
 * marked 是全局的，页面上每个编辑器都往里加自己的语法（可编辑的比读者页多），所以先
 * 恢复成初始状态，解析完再放回去；这中间都是同步的。
 */
function parse(
  anyEditor: Editor,
  { content, markdown }: ContributeBody,
  deadline: number,
) {
  const marked = (anyEditor as any).markdown.instance;
  const NewEditor = anyEditor.constructor as new (options: object) => Editor;
  const inTime = () => {
    if (performance.now() > deadline) throw new Error('timeout');
  };
  const saved = marked.defaults;
  marked.setOptions(marked.getDefaults());
  // 不认任何语法，只借 marked 每读一段都会问一遍的机会，让写得很慢的正文停下来
  marked.use({
    extensions: ['block', 'inline'].map(level => ({
      name: `deadline-${level}`,
      level,
      tokenizer: inTime,
    })),
  });
  try {
    const editor = new NewEditor({
      element: null,
      editable: false,
      extensions: getExtensions({ editable: false }),
      content: markdown ? '' : content,
    });
    if (!markdown) {
      inTime();
      return { editor, docs: [editor.getJSON() as DocNode] };
    }
    // 自己转成文档：编辑器遇到转不了的内容会悄悄显示成空白
    const manager = (editor as any).markdown;
    // 正文里的每个 HTML 标签都要单独转换，也很慢
    const convert = manager.parseHTMLToken;
    manager.parseHTMLToken = (token: unknown) => {
      inTime();
      return convert.call(manager, token);
    };
    const read = () =>
      editor.schema.nodeFromJSON(manager.parse(content)).toJSON() as DocNode;
    const docs = [read()];
    // 读者页用同一个实例解析两遍（创建时一遍，setContent 又一遍），第二遍里才认得的
    // 链接定义也算
    const { links } = manager.lexer.tokens;
    if (Object.keys(links).length > 0) docs.push(read());
    return { editor, docs };
  } finally {
    marked.setOptions(saved);
  }
}

/** 正文里要在原文里找得到的内容：标识 -> 说明 */
function collect(anyEditor: Editor, body: ContributeBody, deadline: number) {
  const { editor, docs } = parse(anyEditor, body, deadline);
  const found = new Map<string, ContributeAddition>();
  // 站内文件的可见范围按正文里写到的文件名计算，写在链接、文字或代码里都算
  const texts = [body.content, decodeEntities(body.content)];
  let near = '';
  const add = (kind: string, id: unknown[], content: unknown) => {
    const key = JSON.stringify([kind, ...id]);
    if (!found.has(key))
      found.set(key, { kind, content: String(content), near });
  };
  // 没有对应字符的表情显示成一张图片
  const pictures = new Set(
    (editor.storage as any).emoji.emojis
      .filter((it: any) => !it.emoji)
      .flatMap((it: any) => [it.name, ...it.shortcodes]),
  );
  /** 不能自由改动的属性 */
  const fixed = (attrs: Attrs = {}, type: { spec: { attrs?: any } }) =>
    Object.entries(attrs)
      .map(([name, value]) => [name, withoutBasePath(value)] as const)
      .filter(
        ([name, value]) =>
          (value ?? '') !== '' &&
          value !== type.spec.attrs?.[name]?.default &&
          !FREE_ATTRS.get(name)?.(value),
      );
  const addAttrs = (type: string, attrs: (readonly [string, unknown])[]) =>
    attrs.forEach(([name, value]) =>
      add(name === 'href' ? '链接' : '样式', [type, name, value], value),
    );
  const visit = ({ type, attrs = {}, text = '', marks, content }: DocNode) => {
    // 浏览器会去掉地址里的换行和制表符
    texts.push(
      text,
      ...Object.values(attrs).map(it => String(it).replace(/[\t\n\r]/g, '')),
    );
    near = text.trim().slice(-20) || near;
    const values = fixed(attrs, editor.schema.nodes[type]);
    if (type === 'emoji' && pictures.has(attrs.name)) {
      add(KINDS.emoji, [type, attrs.name], `:${attrs.name}:`);
    } else if (TEXT_NODES.has(type)) {
      addAttrs(type, values);
    } else {
      add(
        KINDS[type] ?? `其他内容（${type}）`,
        [type, ...values],
        values.map(([, value]) => value).join(' ') || (attrs.title ?? ''),
      );
    }
    marks?.forEach(it =>
      addAttrs(it.type, fixed(it.attrs, editor.schema.marks[it.type])),
    );
    content?.forEach(visit);
  };
  docs.forEach(visit);
  near = '';
  for (const name of fileNames(texts)) add('站内文件', [name], name);
  return found;
}

const decodeEntities = (text: string) => {
  const box = document.createElement('textarea');
  box.innerHTML = text;
  return box.value;
};

/** 写到的站内文件，包括百分号编码过的 */
function fileNames(texts: string[]) {
  const names = new Set<string>();
  let text = texts.join('\n');
  for (let layer = 0; layer < 6; layer++) {
    for (const [, name] of text.matchAll(
      /static-file[\\/]+([^\s"'`<>()[\]{}?#，。；、！？：“”‘’（）《》【】]{1,1024})/gi,
    ))
      names.add('/static-file/' + name.replace(/[.,;:!*_~|\\/]+$/, ''));
    const next = text.replace(/%([0-7][\da-f])/gi, (_, hex) =>
      String.fromCharCode(parseInt(hex, 16)),
    );
    if (next === text) break;
    text = next;
  }
  return names;
}

/**
 * 投稿内容里有、原文里没有的图片、流程图等，按出现的顺序；空数组表示没有。
 * 投稿内容解析不了或者超时时抛出错误，不能当作没有。
 * @param editor 页面上任意一个编辑器实例，只用来取得编辑器的类
 * @param before 投稿时的原文；新文档为空
 * @param limit 最多用多少毫秒，期间页面没有反应；读者打开这篇文档至少也要这么久
 */
export function contributeAdditions(
  editor: Editor,
  before: ContributeBody,
  now: ContributeBody,
  limit = 30_000,
): ContributeAddition[] {
  const deadline = performance.now() + limit;
  const added = collect(editor, now, deadline);
  if (added.size === 0 || !before.content) return [...added.values()];
  let known = new Map<string, ContributeAddition>();
  try {
    known = collect(editor, before, deadline);
  } catch (error) {
    if (performance.now() > deadline) throw error;
    // 原文本来就显示不出来，当作里面什么都没有
  }
  return [...added].filter(([key]) => !known.has(key)).map(([, it]) => it);
}

/** 说明一处新增：类型、内容和位置 */
export const additionLabel = ({ kind, content, near }: ContributeAddition) =>
  kind +
  (content &&
    `：${content.length > 200 ? `${content.slice(0, 200)}…` : content}`) +
  (near && `（“${near}”附近）`);
