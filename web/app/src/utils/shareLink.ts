// 对外分享链接的页面（/s#<标识>）用到的规则，见
// docs/adr/ADR-0002-external-share-links.md。标识放在地址的 # 后面：浏览器不会
// 把它发给服务器，也不会出现在访问日志和 Referer 里；接口请求放在请求头里。

/** 分享链接的标识：43 位 base64url。 */
const TOKEN_RE = /^[A-Za-z0-9_-]{43}$/;

/** 从地址的 # 部分取出标识，不像标识时返回空字符串。 */
export const readShareToken = (hash: string | null | undefined): string => {
  const raw = (hash || '').replace(/^#/, '').trim();
  return TOKEN_RE.test(raw) ? raw : '';
};

/** 后端返回的错误码（docs/share-links.md）。 */
export const SHARE_LINK_CODES = {
  notFound: 40460,
  expired: 40461,
  disabled: 40462,
  unavailable: 40463,
  outOfScope: 40464,
  needPassword: 40160,
  wrongPassword: 40161,
  tooMany: 42960,
} as const;

export interface ShareLinkProblem {
  title: string;
  desc: string;
}

/** 链接打不开时给访客看的话：只说明原因，不出现文档标题等任何内容。 */
export const shareLinkProblem = (code?: number | string): ShareLinkProblem => {
  switch (Number(code)) {
    case SHARE_LINK_CODES.notFound:
      return {
        title: '链接不存在或已被删除',
        desc: '请确认链接是否完整，或联系分享人重新获取。',
      };
    case SHARE_LINK_CODES.expired:
      return {
        title: '链接已过期',
        desc: '这个分享链接已超过有效期，请联系分享人重新分享。',
      };
    case SHARE_LINK_CODES.disabled:
      return {
        title: '链接已停用',
        desc: '这个分享链接已被停用，请联系分享人。',
      };
    case SHARE_LINK_CODES.unavailable:
      return {
        title: '分享的内容已不可见',
        desc: '分享的文档已删除、取消发布或不再对外公开。',
      };
    case SHARE_LINK_CODES.outOfScope:
      return {
        title: '这篇文档不在分享范围内',
        desc: '只能查看分享给你的目录或文档。',
      };
    default:
      return {
        title: '暂时无法打开',
        desc: '请检查网络后刷新重试。',
      };
  }
};

export interface ShareTreeNode {
  id: string;
  name: string;
  type: number; // 1 目录，2 文档
  emoji?: string;
  children?: ShareTreeNode[];
}

/** 目录树里按显示顺序的第一篇文档。 */
export const firstShareDoc = (
  nodes: ShareTreeNode[] | undefined,
): ShareTreeNode | undefined => {
  for (const n of nodes || []) {
    if (n.type === 2) return n;
    const found = firstShareDoc(n.children);
    if (found) return found;
  }
  return undefined;
};

/** 分享范围内全部节点的 id（不含根）。 */
export const shareTreeIds = (
  nodes: ShareTreeNode[] | undefined,
  out: Set<string> = new Set(),
): Set<string> => {
  for (const n of nodes || []) {
    out.add(n.id);
    shareTreeIds(n.children, out);
  }
  return out;
};

/** 从根到 id 的目录（用来展开左侧树），不在树里时为空。 */
export const shareTreePath = (
  nodes: ShareTreeNode[] | undefined,
  id: string,
): string[] => {
  for (const n of nodes || []) {
    if (n.id === id) return [n.id];
    const below = shareTreePath(n.children, id);
    if (below.length) return [n.id, ...below];
  }
  return [];
};

/**
 * 正文里的链接指向本站哪篇文档（/node/<id>，可带知识库的基础路径）；不是本站
 * 文档时返回空字符串，照常打开。
 */
export const linkedNodeId = (
  href: string | null | undefined,
  origin: string,
  basePath: string,
): string => {
  if (!href) return '';
  let url: URL;
  try {
    url = new URL(href, origin);
  } catch {
    return '';
  }
  if (url.origin !== origin) return '';
  let path = url.pathname;
  if (basePath && path.startsWith(`${basePath}/`)) {
    path = path.slice(basePath.length);
  }
  const m = /^\/node\/([^/?#]+)\/?$/.exec(path);
  return m ? decodeURIComponent(m[1]) : '';
};

/** 文档在分享页里的地址：?doc=<id>，# 后面仍是标识。 */
export const shareDocHref = (
  pathname: string,
  docId: string,
  token: string,
): string =>
  `${pathname}${docId ? `?doc=${encodeURIComponent(docId)}` : ''}#${token}`;

/** 分享页地址（后台复制用）：<前台地址>/s#<标识>。 */
export const shareLinkUrl = (siteUrl: string, token: string): string =>
  `${siteUrl.replace(/\/+$/, '')}/s#${token}`;

/**
 * 前台中间件给分享页（/s）请求加的请求头。根布局见到它就不输出知识库的标题、
 * 简介、关键词、图标，也只把分享页用得到的设置交给浏览器（shareKbDetail）。
 * 别的页面带上它只会让自己少拿设置，不会多拿。
 */
export const SHARE_PAGE_HEADER = 'x-pw-share-page';

/** 分享页的中性标题：预览卡片和标签页里不出现知识库名称。 */
export const SHARE_PAGE_TITLE = '分享的文档';

interface SiteInfo {
  base_url?: string;
  settings?: {
    watermark_content?: unknown;
    watermark_setting?: unknown;
    copy_setting?: unknown;
  } | null;
}

/**
 * 分享页要的站点设置：基础路径（拼地址、取附件）、水印、复制限制。其余设置
 * （标题、简介、导航、页脚、统计代码、问答设置等）不进页面源码。
 */
export const shareKbDetail = (kb: SiteInfo | null | undefined) =>
  kb
    ? {
        name: '',
        base_url: kb.base_url,
        settings: {
          watermark_content: kb.settings?.watermark_content,
          watermark_setting: kb.settings?.watermark_setting,
          copy_setting: kb.settings?.copy_setting,
        },
      }
    : undefined;
