/**
 * 投稿新增了什么。前台提交前和后台审核共用。
 *
 * 只有真实编辑器知道一篇正文会显示成什么，所以这里不猜：用读者页和后台编辑页的编辑器
 * 参数，把投稿内容和原文各解析成文档，按页面打开后的样子自动改写完，再逐个节点比对；
 * 两个页面都没有新增才算没有。默认拒绝：下面两张表以外的节点（图片、音视频、附件、内嵌
 * 页面、流程图、公式、以后新增的类型）和属性，必须原文里已有一模一样的。
 *
 * 解析时不创建编辑器视图（element: null），HTML 由 DOMParser 读成没有窗口的文档，
 * 所以不加载任何地址，也不执行任何内容。
 */
import { getExtensions, type UseTiptapReturn } from '@ctzhian/tiptap';
import {
  assignHeadingIds,
  DOMSerializer,
  EditorState,
  migrateMathStrings,
  Transform,
} from '@ctzhian/tiptap/dist/util/autoChange';
import { isSafeLinkUrl } from '@ctzhian/tiptap/dist/util/safeUrl';
import {
  measureDoc,
  measureSource,
  refuseLong,
  refuseOver,
  type Measure,
} from './limits';

export {
  COMPONENTS,
  ContributeLimitError,
  isListed,
  LIMITS,
  measureDoc,
} from './limits';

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
  /** 图片、流程图、公式、站内文件…… */
  kind: string;
  /** 地址、流程图或公式的代码、属性值 */
  content: string;
  /** 它前面最近的文字，用来找到是哪一处 */
  near: string;
}

/** 只有文字和排版的节点 */
const TEXT_NODES = new Set(
  `doc paragraph text hardBreak heading blockquote horizontalRule
  bulletList orderedList listItem taskList taskItem
  table tableRow tableHeader tableCell
  codeBlock yamlFormat emoji inlineLink blockLink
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
  // 能画到自己的位置以外，盖住别的正文
  inlineMath: '公式',
  blockMath: '公式',
};

const STYLE_FUNCTIONS =
  /^(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color|color-mix|light-dark|var|calc|min|max|clamp)$/i;

// 编辑器会把这些值原样拼进 style：不能带出别的样式，也不能加载地址
const isStyle = (value: unknown) =>
  !/[;{}\\]|\/\*|.{500}/.test(String(value)) &&
  [...String(value).matchAll(/([\w-]*)\s*\(/g)].every(([, name]) =>
    STYLE_FUNCTIONS.test(name),
  );

/** 折算成像素，相对值按 16px 的正文算；认不出来的是 NaN */
const pixels = (value: unknown) => {
  const [, number = NaN, unit = ''] =
    /^(\d{0,4}(?:\.\d{1,20})?)(px|pt|r?em|%|)$/.exec(String(value)) ?? [];
  return +number * ({ px: 1, pt: 4 / 3, '%': 0.16 }[unit] ?? 16);
};
const isRelative = (value: unknown) => /(?:[\d.]|\dem|%)$/.test(String(value));

// 字号、行高不受限制时，一个看不见的链接就能盖住整个正文区
const isFontSize = (value: unknown, attrs: Attrs) =>
  /^(?:normal|inherit|initial|unset|medium|smaller|(?:xx?-)?small|(?:x{1,3}-)?large)$/.test(
    String(value),
  ) ||
  // 表格可以套表格，单元格里的相对字号会逐层放大
  pixels(value) <= ('colspan' in attrs && isRelative(value) ? 16 : 100);
// 行高小于字号时，文字会叠到上下文上
const isLineHeight = (value: unknown, { fontSize }: Attrs) => {
  if (/^(?:normal|inherit|initial|unset)$/.test(String(value))) return true;
  const height = pixels(value);
  const least = isRelative(value) ? 16 : pixels(fontSize) || 12;
  return height >= least && height <= 1000;
};

const isSize = (value: unknown) =>
  [value].flat().every(it => /^\d{0,5}(\.\d+)?(px|%)?$/.test(String(it ?? '')));
const isIndent = (value: unknown) => /^1?\d$/.test(String(value));
const isFlag = (value: unknown) => /^(true|false)$/.test(String(value));
const isWord = (value: unknown) => /^[\p{L}\p{N}\s_:.-]*$/u.test(String(value));
// 只作为文字显示；type 编辑器只认自己的几个取值，网页里粘贴来的 application/pdf 等不起作用
const isText = () => true;
// ftp、file、vscode 这类地址读者页不给点，只有会执行内容的不行
const isHref = (value: unknown) =>
  isSafeLinkUrl(value) ||
  !/^[^a-z]*(?:javascript|vbscript|data|blob):/i.test(
    String(value).replace(/[\t\n\r]/g, ''),
  );

/** 可以自由改动的属性，以及它的值必须是什么样 */
const FREE_ATTRS = new Map(
  (
    [
      ['title alt tooltip language name size type', isText],
      ['id variant target rel', isWord],
      ['href', isHref],
      ['indent', isIndent],
      ['fontSize', isFontSize],
      ['lineHeight', isLineHeight],
      ['open checked controls loop muted', isFlag],
      ['level start colspan rowspan colwidth width height', isSize],
      [
        'textAlign align verticalAlign fontFamily fontWeight color backgroundColor bgcolor',
        isStyle,
      ],
    ] as [string, (value: unknown, attrs: Attrs) => boolean][]
  ).flatMap(([names, test]) =>
    names.split(' ').map(name => [name, test] as const),
  ),
);

/** 站内文件带不带访问路径前缀都是同一个文件 */
const withoutBasePath = (value: unknown) =>
  typeof value === 'string'
    ? value.replace(/^(?:\/[\w.~-]+)*(?=\/static-file\/)/, '')
    : value;

/** 浏览器会去掉地址里的换行和制表符 */
const asAddress = (value: unknown) => String(value).replace(/[\t\n\r]/g, '');

const CHUNK = 8192;

const isValid = (doc: Editor['state']['doc']) => {
  try {
    doc.check();
    return true;
  } catch {
    return false;
  }
};

const hasTable = (node: Editor['state']['doc']) => {
  let found = node.type.name === 'table';
  node.descendants(it => !(found ||= it.type.name === 'table'));
  return found;
};

type Page = typeof readerPage | typeof editPage;

/** 读者页怎样创建编辑器；页面本身也用它，两边才不会不一样 */
export const readerPage = (markdown: boolean) => ({
  editable: false,
  contentType: contentType(markdown),
});

/** 后台编辑页怎样创建编辑器；页面本身也用它 */
export const editPage = (markdown: boolean) => ({
  editable: !markdown, // Markdown 在旁边的源码框里改，这里只是预览
  contentType: contentType(markdown),
  exclude: ['invisibleCharacters', 'youtube', 'mention'] as (
    | 'invisibleCharacters'
    | 'youtube'
    | 'mention'
  )[],
});

/** 两种文档的列表项结构不同 */
const contentType = (markdown: boolean) => (markdown ? 'markdown' : 'html');

/** 编辑器读出的文档，页面还没有改写过。每次用新的编辑器实例解析，结果只由正文决定 */
function parsedIn(
  anyEditor: Editor,
  page: Page,
  { content, markdown }: ContributeBody,
  deadline: number,
) {
  const NewEditor = anyEditor.constructor as new (options: object) => Editor;
  const inTime = (left = 0) => {
    if (performance.now() + left > deadline) throw new Error('timeout');
  };
  // 标签套得很深时，浏览器自己读 HTML 就要几分钟，中途停不下来：先一段一段读一遍看要
  // 多久，读的结果不用。这个文档没有窗口，和 DOMParser 一样不加载也不执行任何内容
  const tryHTML = (html: string) => {
    if (html.length <= CHUNK) return;
    const start = performance.now();
    const page = document.implementation.createHTMLDocument();
    page.open();
    for (let i = 0; i < html.length; i += CHUNK) {
      page.write(html.slice(i, i + CHUNK));
      inTime(performance.now() - start); // 真正解析时还要这么久
    }
    page.close();
  };
  if (!markdown) tryHTML(content);
  const { editable, ...options } = page(markdown);
  const editor = new NewEditor({
    element: null,
    editable,
    extensions: getExtensions({ editable, ...options }),
    content: markdown ? '' : content,
    // 不认任何标签，只借每读一个都会问一遍的机会，让很慢的正文停下来
    parseOptions: { ruleFromNode: () => inTime() },
  });
  let { doc } = editor.state;
  if (markdown) {
    // 自己转成文档：编辑器遇到转不了的内容会悄悄显示成空白
    const manager = (editor as any).markdown;
    // 同样只为了能停下来
    manager.instance.use({
      extensions: ['block', 'inline'].map(level => ({
        name: `deadline-${level}`,
        level,
        tokenizer: () => inTime(),
      })),
    });
    // 正文里的每个 HTML 标签都要单独转换，也很慢
    const convert = manager.parseHTMLToken;
    manager.parseHTMLToken = (token: { text?: string; raw?: string }) => {
      inTime();
      tryHTML(token.text || token.raw || '');
      return convert.call(manager, token);
    };
    doc = editor.schema.nodeFromJSON(manager.parse(content));
  }
  return { editor, doc, inTime };
}

/** 正文在一个页面里打开后的内容。allow：读出来以后、改写之前调用，太多时抛出错误 */
export function openedIn(
  anyEditor: Editor,
  page: Page,
  body: ContributeBody,
  deadline: number,
  allow?: (doc: Editor['state']['doc']) => void,
) {
  const { editor, doc, inTime } = parsedIn(anyEditor, page, body, deadline);
  // 跨很多列的单元格，修正表格的插件会逐格处理，要在它之前
  allow?.(doc);
  // 扩展在内容变化时要做的（更新目录等）都要有视图
  editor.removeAllListeners();
  // 不会改内容的插件不用，代码高亮等很慢
  const plugins = editor.extensionManager.plugins.filter(
    ({ spec }) => spec.appendTransaction || spec.filterTransaction,
  );
  editor.view.updateState(
    EditorState.create({ doc: withHeadingIds(doc), plugins }),
  );
  autoChange(editor, page, inTime);
  return editor;
}

/**
 * 页面给每个没有 id 的标题逐个生成 id，几千个标题要十几秒。id 不影响比对，标题很多时先把后面
 * 的填好，只留前面的给页面的函数去做
 */
function withHeadingIds(doc: Editor['state']['doc']) {
  const json: DocNode = doc.toJSON();
  const seen = new Set<unknown>();
  let count = 0;
  const visit = ({ type, attrs, content }: DocNode) => {
    if (type === 'heading' && attrs && ++count > 50) {
      if (!attrs.id || seen.has(attrs.id)) attrs.id = `heading-${count}`;
      seen.add(attrs.id);
    }
    content?.forEach(visit);
  };
  visit(json);
  return count > 50 ? doc.type.schema.nodeFromJSON(json) : doc;
}

type Step = Parameters<Transform['step']>[0] & { from?: number };

/**
 * 编辑器创建后不等用户操作就会改写正文，读者看到的、后台保存的是改写后的内容。这里不另写
 * 规则：用页面自己的函数和插件（appendTransaction：文字表情转成节点、修正表格、末尾补空段落、
 * 开头的分隔线加二级标题转成 yaml）做一遍。不用做的只有节点视图里的两处，它们不加内容：
 * 图片没有宽度时填上原图的（单独一张时外面补一个段落），分栏宽度之和不对时重新分配（分栏里的
 * 表格随之修正：去掉没有单元格的，补上缺的空单元格）。
 */
function autoChange(editor: Editor, page: Page, inTime: () => void) {
  // 改写的地方很多时会很慢：每改一处看一次时间。改过的每个版本都会留着，改完以后插件还要算
  // 改动的范围，用时是处数的平方，中途停不下来，所以处数和版本的大小也有上限。都是同步执行，
  // 不影响页面上别的编辑器
  const { step } = Transform.prototype;
  let used = 0;
  Transform.prototype.step = function (it: Step) {
    inTime();
    const at = this.doc.resolve(it.from ?? 0);
    used += 5000;
    for (let i = 0; i <= at.depth; i++) used += at.node(i).childCount;
    if (used > 100_000_000) throw new Error('timeout');
    return step.call(this, it);
  };
  try {
    if (page === readerPage) {
      // 读者页会把同一份内容再设置一次，出错时保留原来的
      const { doc, tr } = editor.state;
      if (isValid(doc)) {
        // 内容不变，只是表格要换成新的节点，修正表格的插件才会去看；用 setContent 会逐个
        // 试着放进去，十几万段要几十秒
        const nodes = doc.children.map(it =>
          hasTable(it) ? editor.schema.nodeFromJSON(it.toJSON()) : it,
        );
        editor.view.dispatch(tr.replaceWith(0, doc.content.size, nodes));
      } else {
        // 不合结构的地方在这时改正，比如给单独的文字、图片外面补段落。中途停不下来
        if (doc.childCount > 120_000) throw new Error('timeout');
        try {
          editor.commands.setContent(doc.toJSON());
        } catch {
          inTime();
        }
      }
    }
    assignHeadingIds(editor);
    inTime();
    migrateMathStrings(editor);
  } finally {
    Transform.prototype.step = step;
  }
}

/** 正文里要在原文里找得到的内容：标识 -> 说明 */
function collect(editor: Editor, body: ContributeBody) {
  const found = new Map<string, ContributeAddition>();
  const links = new Set<string>();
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
          !FREE_ATTRS.get(name)?.(value, attrs),
      );
  const addAttrs = (type: string, attrs: (readonly [string, unknown])[]) =>
    attrs.forEach(([name, value]) =>
      add(name === 'href' ? '链接' : '样式', [type, name, value], value),
    );
  const visit = ({ type, attrs = {}, text = '', marks, content }: DocNode) => {
    texts.push(text, ...Object.values(attrs).map(asAddress));
    if (attrs.href) links.add(asAddress(attrs.href));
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
  visit(editor.getJSON() as DocNode);
  near = '';
  for (const name of fileNames(texts)) add('站内文件', [name], name);
  return { found, links };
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
 * added：投稿内容里有、原文里没有的图片、流程图、公式等，按出现的顺序；空数组表示没有。
 * links：投稿内容里所有链接的地址，按浏览器实际打开的样子。
 * 投稿内容解析不了或者超时时抛出错误，不能当作没有；内容太多时抛出 ContributeLimitError。
 * @param editor 页面上任意一个编辑器实例，只用来取得编辑器的类
 * @param before 投稿时的原文；新文档为空
 * @param limit 最多用多少毫秒，期间页面没有反应；读者打开这篇文档至少也要这么久
 */
export function contributeAdditions(
  editor: Editor,
  before: ContributeBody,
  now: ContributeBody,
  limit = 30_000,
): { added: ContributeAddition[]; links: string[] } {
  const deadline = performance.now() + limit;
  const added = new Map<string, ContributeAddition>();
  const allLinks = new Set<string>();
  refuseLong(now.content, before.content);
  refuseOver(measureSource(now.content, now.markdown), () =>
    measureSource(before.content, before.markdown),
  );
  for (const page of [readerPage, editPage]) {
    const measureOriginal = (): Measure => {
      if (!before.content) return {};
      try {
        return measureDoc(
          parsedIn(editor, page, before, deadline).doc,
          before.markdown,
        );
      } catch (error) {
        if (/timeout/.test(String(error))) throw error;
        return {}; // 原文本来就显示不出来
      }
    };
    const opened = openedIn(editor, page, now, deadline, doc =>
      refuseOver(measureDoc(doc, now.markdown), measureOriginal),
    );
    // 页面显示、后台保存时都要转成 HTML，转不了就打不开、存不了。放进没有窗口的文档，不加载
    // 任何地址
    DOMSerializer.fromSchema(opened.schema).serializeFragment(
      opened.state.doc.content,
      { document: document.implementation.createHTMLDocument() },
    );
    const { found, links } = collect(opened, now);
    links.forEach(it => allLinks.add(it));
    if (found.size > 0 && before.content) {
      try {
        const original = openedIn(editor, page, before, deadline);
        for (const key of collect(original, before).found.keys())
          found.delete(key);
      } catch (error) {
        if (/timeout/.test(String(error))) throw error;
        // 原文本来就显示不出来，当作里面什么都没有
      }
    }
    found.forEach((it, key) => added.has(key) || added.set(key, it));
  }
  return { added: [...added.values()], links: [...allLinks] };
}

/** 说明一处新增：类型、内容和位置 */
export const additionLabel = ({ kind, content, near }: ContributeAddition) =>
  kind +
  (content &&
    `：${content.length > 200 ? `${content.slice(0, 200)}…` : content}`) +
  (near && `（“${near}”附近）`);
