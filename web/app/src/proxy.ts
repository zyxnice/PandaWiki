import type { NextRequest } from 'next/server';
import { NextResponse } from 'next/server';
import { v4 as uuidv4 } from 'uuid';
import { getShareV1AppWidgetInfo } from './request/ShareApp';

import { getBasePath, parsePathname } from '@/utils';
import { postShareV1StatPage } from '@/request/ShareStat';
import { getShareV1NodeList } from '@/request/ShareNode';
import { getShareV1AppWebInfo } from '@/request/ShareApp';
import {
  filterEmptyFolders,
  convertToTree,
  parseNodeListResponse,
} from '@/utils/tree';
import { deepSearchFirstNode } from '@/utils';
import { SHARE_PAGE_HEADER } from '@/utils/shareLink';

const StatPage = {
  welcome: 1,
  node: 2,
  chat: 3,
  auth: 4,
} as const;

const getFirstNode = async () => {
  const nodeListResult: any = await getShareV1NodeList();
  const { isGrouped, navDataMap, defaultNavId } = parseNodeListResponse(
    nodeListResult || [],
  );
  const nodeListForTree = isGrouped
    ? (navDataMap[defaultNavId || ''] ?? navDataMap[Object.keys(navDataMap)[0]])
    : nodeListResult || [];
  const tree = filterEmptyFolders(
    convertToTree(Array.isArray(nodeListForTree) ? nodeListForTree : []),
  );
  return deepSearchFirstNode(tree);
};

const getHomePath = async () => {
  const info = await getShareV1AppWebInfo();
  return info?.settings?.home_page_setting;
};

const stripBasePath = (pathname: string, basePath: string) => {
  if (!basePath) return pathname;
  if (pathname === basePath) return '/';
  if (pathname.startsWith(`${basePath}/`)) {
    return pathname.slice(basePath.length) || '/';
  }
  return pathname;
};

// 浏览器只是预先下载、还没有打开的页面（<link> 的 prefetch，例如扩展加的），真正打开时会
// 重新请求。浏览器为马上要打开的页面提前发的请求（Sec-Fetch-Mode 是 navigate，例如地址栏
// 的预渲染）打开时直接使用，不会再请求，所以不算在内，照常计一次访问
const isPrefetch = (request: NextRequest) =>
  request.headers.get('sec-purpose')?.startsWith('prefetch') &&
  request.headers.get('sec-fetch-mode') !== 'navigate';

const homeProxy = async (
  request: NextRequest,
  headers: Record<string, string>,
  session: string,
  pathname?: string,
) => {
  const url = request.nextUrl.clone();
  if (pathname) {
    url.pathname = pathname;
  }
  const { page, id } = parsePathname(url.pathname);
  try {
    // 获取节点列表
    if (url.pathname === '/') {
      const homePath = await getHomePath();
      if (homePath === 'custom') {
        return NextResponse.rewrite(new URL('/home', request.url));
      } else {
        const [firstNode] = await Promise.all([getFirstNode(), getHomePath()]);
        if (firstNode) {
          return NextResponse.rewrite(
            new URL(`/node/${firstNode.id}`, request.url),
          );
        }
        return NextResponse.rewrite(new URL('/node', request.url));
      }
    }

    // 页面上报。next/link 默认的预先加载在这里分不出来：Next 去掉了请求头里的
    // next-router-prefetch，会算成一次访问。所以站内链接都写 prefetch={false}
    // （tests/no-prefetch.test.mjs）
    const pages = Object.keys(StatPage);
    if ((pages.includes(page) || pages.includes(id)) && !isPrefetch(request)) {
      postShareV1StatPage(
        {
          scene: StatPage[page as keyof typeof StatPage],
          node_id: id || '',
        },
        {
          headers: {
            'x-pw-session-id': session,
            ...headers,
          },
        },
      );
    }

    if (pathname && pathname !== request.nextUrl.pathname) {
      return NextResponse.rewrite(
        new URL(`${url.pathname}${url.search}`, request.url),
      );
    }
    return NextResponse.next();
  } catch (error) {
    if (
      typeof error === 'object' &&
      error !== null &&
      'message' in error &&
      error.message === 'NEXT_REDIRECT'
    ) {
      return NextResponse.redirect(
        new URL(
          `/auth/login?redirect=${encodeURIComponent(url.pathname + url.search)}`,
          request.url,
        ),
      );
    }
  }

  if (pathname && pathname !== request.nextUrl.pathname) {
    return NextResponse.rewrite(
      new URL(`${url.pathname}${url.search}`, request.url),
    );
  }
  return NextResponse.next();
};

// 对外分享页：去掉基础路径，并加上 SHARE_PAGE_HEADER 让根布局只输出分享页要的
// 东西。不计访问（标识在 # 后面，服务端拿不到）
const shareLinkPage = (request: NextRequest, pathname: string) => {
  const headers = new Headers(request.headers);
  headers.set(SHARE_PAGE_HEADER, '1');
  if (pathname !== request.nextUrl.pathname) {
    const url = request.nextUrl.clone();
    url.pathname = pathname;
    return NextResponse.rewrite(url, { request: { headers } });
  }
  return NextResponse.next({ request: { headers } });
};

// 正式环境也走这里：Caddy 只把 /share/v1/chat/message 等几个地址直接转给 api，
// 其余 /share/*（包括评论、文档反馈）都先到前台。请求头和响应头要原样转发，
// 少了 Idempotency-Key 或 Idempotency-Supported，访客提交就没有防重复保护
const proxyShare = async (request: NextRequest, pathname?: string) => {
  // 转发到 process.env.TARGET
  const kb_id = request.headers.get('x-kb-id') || process.env.DEV_KB_ID || '';

  const targetOrigin = process.env.TARGET!;
  const targetUrl = new URL(
    (pathname || request.nextUrl.pathname) + request.nextUrl.search,
    targetOrigin,
  );
  // 构造 fetch 选项
  const fetchHeaders = new Headers(request.headers);
  fetchHeaders.set('x-kb-id', kb_id);

  const hasBody = !['GET', 'HEAD'].includes(request.method);
  const fetchOptions: RequestInit = {
    method: request.method,
    headers: fetchHeaders,
    body: hasBody ? request.body : undefined,
    redirect: 'manual',
    // 访客停止或断开时一并取消：后端的请求随之取消，提问不再记下、不再调用模型
    signal: request.signal,
    ...(hasBody && { duplex: 'half' as const }),
  };
  let proxyRes: Response;
  try {
    proxyRes = await fetch(targetUrl.toString(), fetchOptions);
  } catch (error) {
    // 后端还没回话访客就走了：没有人收这个响应，不算出错
    if (request.signal.aborted) return new NextResponse(null, { status: 499 });
    throw error;
  }
  const nextRes = new NextResponse(proxyRes.body, {
    status: proxyRes.status,
    headers: proxyRes.headers,
    statusText: proxyRes.statusText,
  });
  return nextRes;
};

export async function proxy(request: NextRequest) {
  const url = request.nextUrl.clone();
  const pathname = url.pathname;
  const kbDetail = await getShareV1AppWebInfo();
  const basePath = getBasePath(kbDetail?.base_url || '');
  const appPathname = stripBasePath(pathname, basePath);

  if (appPathname.startsWith('/widget')) {
    const widgetInfo: any = await getShareV1AppWidgetInfo();
    if (widgetInfo) {
      if (!widgetInfo?.settings?.widget_bot_settings?.is_open) {
        return NextResponse.rewrite(new URL('/not-found', request.url));
      }
    }
    return;
  }

  const headers: Record<string, string> = {};
  for (const [key, value] of request.headers.entries()) {
    headers[key] = value;
  }

  let sessionId = request.cookies.get('x-pw-session-id')?.value || '';
  let needSetSessionId = false;

  if (!sessionId) {
    sessionId = uuidv4();
    needSetSessionId = true;
  }

  let response: NextResponse;

  if (appPathname.startsWith('/share/')) {
    response = await proxyShare(request, appPathname);
  } else if (appPathname === '/s') {
    response = shareLinkPage(request, appPathname);
  } else {
    response = await homeProxy(request, headers, sessionId, appPathname);
  }

  if (needSetSessionId) {
    response.cookies.set('x-pw-session-id', sessionId, {
      httpOnly: true,
      maxAge: 60 * 60 * 24 * 365, // 1 年
    });
  }
  if (!appPathname.startsWith('/share')) {
    response.headers.set('x-current-path', appPathname);
    response.headers.set('x-current-search', url.search);
  }
  return response;
}

// 新增会把访客请求头转给 api 的路径时，同时改 backend/repo/pg/caddy_proxy_mark.go
// 的 markedPages：不在里面的路径，转给 api 的请求会被拒绝（404）。判断的是去掉
// 基础路径之后的部分，改 stripBasePath 或 getBasePath 时同时改 frontEndBasePath。
// 路径里有 %2F、%2E、%5C、\、//、. 或 .. 段时同样会被拒绝，这类内容要放进查询参数。
export const config = {
  matcher: [
    '/',
    '/home',
    '/:basePath/home',
    '/share/:path*',
    '/:basePath/share/:path*',
    '/chat/:path*',
    '/:basePath/chat/:path*',
    '/widget',
    '/:basePath/widget',
    '/welcome',
    '/:basePath/welcome',
    '/auth/login',
    '/:basePath/auth/login',
    '/node/:path*',
    '/:basePath/node/:path*',
    '/node',
    '/:basePath/node',
    '/editor',
    '/:basePath/editor',
    '/editor/:path*',
    '/:basePath/editor/:path*',
    // 对外分享页：见 shareLinkPage
    '/s',
    '/:basePath/s',
  ],
};
