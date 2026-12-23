import DOMPurify, { type Config } from 'dompurify';

/**
 * mermaid 的渲染结果会按 HTML 插入页面，插入前用 DOMPurify 按白名单清理
 * （与 mermaid 依赖的是同一版本，不另装一份）。只保留：
 * - SVG 图形和滤镜（DOMPurify 的 svg、svgFilters 白名单，本身不含 script、
 *   set、animate、foreignObject）；
 * - 节点文字用到的少量 HTML（foreignObject 里的 div、span、p、br 和加粗、
 *   斜体等）；
 * - 链接的 target，以及文字对齐用的 dominant-baseline、无障碍用的 role。
 * 事件属性、iframe、object 等一律去掉；链接地址按 DOMPurify 的默认规则检查：
 * http(s)、mailto、tel 等常见协议和站内地址保留，javascript:、data: 等去掉。
 * 按 HTML 解析，所以节点文字里的 <br> 能正常换行，不会因为不是合法 XML
 * 而整张图空白。
 */
const MERMAID_SVG_PURIFY_CONFIG: Config = {
  USE_PROFILES: { svg: true, svgFilters: true },
  ADD_TAGS: [
    'foreignObject',
    'div',
    'span',
    'p',
    'br',
    'b',
    'strong',
    'i',
    'em',
    'u',
    's',
    'del',
    'sub',
    'sup',
    'code',
    'small',
  ],
  ADD_ATTR: ['target', 'dominant-baseline', 'role'],
  // 只有 foreignObject 里的 HTML 才算合法（DOMPurify 默认只认 MathML 的 annotation-xml）
  HTML_INTEGRATION_POINTS: { foreignobject: true },
};

let purifier: ReturnType<typeof DOMPurify> | null = null;

/** 返回可以插入页面的 SVG 字符串；没有浏览器环境时返回空字符串。 */
export const sanitizeMermaidSvg = (svg: string): string => {
  if (!svg || typeof window === 'undefined') return '';
  if (!purifier) purifier = DOMPurify(window);
  if (!purifier.isSupported) return '';
  return purifier.sanitize(svg, MERMAID_SVG_PURIFY_CONFIG);
};
