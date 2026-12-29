// Inventory of the places in the front end's source (src/)
// that set an address (href, src, action, location, window.open, clicking a
// DOM link), insert HTML or set attributes. Each entry says whether the value
// comes from document content and how it is checked. Checked against the
// source by tests/render-sinks.test.mjs: a new place fails the test
// until it is reviewed and listed here; a listed place that no longer exists
// fails too.

const NOTE = {
  SHARE_LINKED:
    '对外分享页正文里的链接：用 new URL 解析，只认同源的 /node/<id>，取出 id 在分享范围内切换文档，范围外只提示；不按它跳转。',
  SHARE_DOC_HREF:
    '对外分享页切换文档：当前路径加 ?doc=<文档 id>（encodeURIComponent）和原来的标识，pushState 到同一页，不来自文档内容。',
  CUSTOM_HTML:
    '管理员在“自定义代码”里配置的 head/body 代码，按设计原样注入；需要知识库设置权限，不属于文档内容。',
  STATIC_IMG: '打包进来的静态图片，不来自文档。',
  FONT: '本地字体文件路径，不来自文档。',
  BASEPATH: '基础路径脚本：basePathScript 按 JSON 字符串输出并转义 <。',
  IMG: '图片 src（头像、图标、上传的图片等）：浏览器不会把图片地址当脚本执行，不需要检查。',
  CAP_WASM: '人机验证组件的 wasm 地址：当前 origin 加站内固定路径。',
  READLOC: '读取当前页面地址（拼接站内地址或作默认值），不写入。',
  NAV_LOGIN: '登录失效时跳到站内登录页，redirect 是编码后的当前地址。',
  SITE_PATH: '站内固定路径加文档 id（接口返回的 id），不来自文档内容。',
  FILEINPUT: '点击隐藏的文件选择框，不涉及地址。',
  COPY_READ:
    '复制时读取当前页面地址，附在复制内容后面（写入剪贴板，不写入页面）；分享页去掉 # 后的标识（copySourceHref）。',
  RELOAD: '重新打开当前页面，地址不变。',
  NAV_FIXED: '跳到固定的站内页面。',
  UNUSED_MD:
    '旧的 Markdown 组件，目前没有地方引用；允许原始 HTML，随后由 rehype-sanitize 清理。',
  UNUSED_MERMAID:
    '旧的流程图组件，目前没有地方引用；插入的是 sanitizeMermaidSvg 清理后的 SVG，错误信息按文本插入。',
  MD2_IMG:
    'Markdown 里的图片：先下载成 blob: 再显示，原地址只放在 data-original-src；只作为图片。',
  MD2_READ: '读取已渲染的 HTML 或元素，不写入。',
  MD2_HTML:
    'Markdown 渲染结果（AI 回答）：markdown-it 输出，非白名单 HTML 转义、链接经 validateLink 检查（见 markdown-security 测试）。',
  MD2_ERR: '固定的错误提示。',
  MERMAID:
    '流程图：mermaid 严格模式渲染后经 sanitizeMermaidSvg（DOMPurify）清理。',
  SOURCE_CODE:
    '源码链接：SOURCE_CODE_URL 环境变量经 resolveSourceCodeUrl 检查，只用 http(s)。',
  HASH: '把标题文字编码后写入地址的 # 部分，只用于定位。',
  COMMENT: '注释。',
  TYPE: '类型、参数名或接口字段，不是地址。',
  COPY_HTML: '生成写入剪贴板的 HTML：地址经 escapeHtml 转义，不写入页面。',
  LOGIN_REDIRECT:
    '登录后跳转：resolveLoginRedirect（new URL 解析后比较 origin，只允许本站）。',
  LOGIN_THIRD:
    '后端返回的第三方登录地址（企业微信等 OAuth 入口），不来自文档。',
  EDITOR_CLOSE: '关闭当前页或回到站内首页。',
  HOME_NAV:
    '首页导航：管理员在首页设置里配置的地址；React 19 会拦截 javascript: href。',
};

// [file, the code on that line (trimmed; its first 100 characters for longer lines), note]
export const APP_SINKS = [
  [
    'app/(pages)/layout.tsx',
    "import parse, { DOMNode, domToReact } from 'html-react-parser';",
    NOTE.CUSTOM_HTML,
  ],
  [
    'app/(pages)/not-found.tsx',
    "<Image src={notFound} alt='404' width={380} height={200} />",
    NOTE.STATIC_IMG,
  ],
  ['app/global-error.tsx', 'src={ErrorPng}', NOTE.STATIC_IMG],
  ['app/layout.tsx', 'src: [', NOTE.FONT],
  ['app/layout.tsx', 'dangerouslySetInnerHTML={{', NOTE.BASEPATH],
  [
    'app/not-found.tsx',
    "<Image src={notFound} alt='404' width={380} height={200} />",
    NOTE.STATIC_IMG,
  ],
  ['components/QaModal/AiQaContent.tsx', 'src={aiLoading}', NOTE.IMG],
  [
    'components/QaModal/AiQaContent.tsx',
    'const current = window.location;',
    NOTE.READLOC,
  ],
  [
    'components/QaModal/AiQaContent.tsx',
    'window.location.href = `${basePath}/auth/login?redirect=${encodeURIComponent(current.pathname + curr',
    NOTE.NAV_LOGIN,
  ],
  [
    'components/QaModal/AiQaContent.tsx',
    'const currentUrl = new URL(window.location.href);',
    NOTE.READLOC,
  ],
  [
    'components/QaModal/AiQaContent.tsx',
    'const currentUrl = new URL(window.location.href);',
    NOTE.READLOC,
  ],
  [
    'components/QaModal/AiQaContent.tsx',
    'src={getImagePath(kbDetail?.settings?.icon || Logo.src, basePath)}',
    NOTE.IMG,
  ],
  [
    'components/QaModal/AiQaContent.tsx',
    'src={getImagePath(url, basePath)}',
    NOTE.IMG,
  ],
  ['components/QaModal/AiQaContent.tsx', 'window.open(', NOTE.SITE_PATH],
  ['components/QaModal/AiQaContent.tsx', 'src={aiLoading}', NOTE.IMG],
  ['components/QaModal/AiQaContent.tsx', 'src={image.url}', NOTE.IMG],
  [
    'components/QaModal/AiQaContent.tsx',
    'onClick={() => fileInputRef.current?.click()}',
    NOTE.FILEINPUT,
  ],
  [
    'components/QaModal/SearchDocContent.tsx',
    "window.open(`${basePath}/node/${result.node_id}`, '_blank');",
    NOTE.SITE_PATH,
  ],
  [
    'components/QaModal/SearchDocContent.tsx',
    'src={getImagePath(kbDetail?.settings?.icon || Logo.src, basePath)}',
    NOTE.IMG,
  ],
  [
    'components/QaModal/SearchDocContent.tsx',
    "<Image src={noDocImage} alt='暂无结果' width={250} />",
    NOTE.STATIC_IMG,
  ],
  [
    'components/commentInput/index.tsx',
    'fileInputRef.current?.click();',
    NOTE.FILEINPUT,
  ],
  ['components/commentInput/index.tsx', 'src={image.url}', NOTE.IMG],
  [
    'components/copyProtection/index.tsx',
    'copySourceHref(window.location.href),',
    NOTE.COPY_READ,
  ],
  [
    'components/copyProtection/index.tsx',
    'handleCodeCopyClick(e, mode, copySourceHref(window.location.href), text =>',
    NOTE.COPY_READ,
  ],
  ['components/docFab/index.tsx', 'window.open(', NOTE.SITE_PATH],
  [
    'components/docFab/index.tsx',
    "window.open(`${basePath}/editor/${docId}`, '_blank');",
    NOTE.SITE_PATH,
  ],
  [
    'components/emptyDocPlaceholder/index.tsx',
    "<Image src={noDocImage} alt='暂无文档' width={mobile ? 280 : 380} />",
    NOTE.STATIC_IMG,
  ],
  ['components/error/index.tsx', 'src={errorInfo.img.src}', NOTE.STATIC_IMG],
  [
    'components/header/index.tsx',
    'const protocol = window.location.protocol;',
    NOTE.READLOC,
  ],
  [
    'components/header/index.tsx',
    'const host = window.location.host;',
    NOTE.READLOC,
  ],
  [
    'components/header/index.tsx',
    'window.location.href = `${protocol}//${host}/auth/login`;',
    NOTE.NAV_FIXED,
  ],
  [
    'components/markdown/index.tsx',
    "import rehypeRaw from 'rehype-raw';",
    NOTE.UNUSED_MD,
  ],
  ['components/markdown/index.tsx', "src={src || ''}", NOTE.UNUSED_MD],
  ['components/markdown/index.tsx', 'src={previewImgSrc}', NOTE.UNUSED_MD],
  [
    'components/markdown/mermaid.tsx',
    "containerRef.current.innerHTML = '';",
    NOTE.UNUSED_MERMAID,
  ],
  [
    'components/markdown/mermaid.tsx',
    'containerRef.current.innerHTML = safeSvg;',
    NOTE.UNUSED_MERMAID,
  ],
  ['components/markdown2/imageRenderer.tsx', 'src: string,', NOTE.MD2_IMG],
  ['components/markdown2/imageRenderer.tsx', 'src: string;', NOTE.MD2_IMG],
  [
    'components/markdown2/imageRenderer.tsx',
    'onLoad(imageIndex, containerDom.outerHTML);',
    NOTE.MD2_READ,
  ],
  [
    'components/markdown2/imageRenderer.tsx',
    'onError(imageIndex, containerDom.outerHTML);',
    NOTE.MD2_READ,
  ],
  ['components/markdown2/imageRenderer.tsx', 'src={blobUrl}', NOTE.MD2_IMG],
  [
    'components/markdown2/imageRenderer.tsx',
    'data-original-src={src}',
    NOTE.MD2_IMG,
  ],
  ['components/markdown2/imageRenderer.tsx', 'src: string,', NOTE.MD2_IMG],
  ['components/markdown2/imageRenderer.tsx', 'src={src}', NOTE.MD2_IMG],
  [
    'components/markdown2/incrementalRenderer.tsx',
    'const oldHtml = container.innerHTML;',
    NOTE.MD2_READ,
  ],
  [
    'components/markdown2/incrementalRenderer.tsx',
    'tempDiv.innerHTML = diff.newHtml;',
    NOTE.MD2_HTML,
  ],
  [
    'components/markdown2/incrementalRenderer.tsx',
    'container.innerHTML = newHtml;',
    NOTE.MD2_HTML,
  ],
  [
    'components/markdown2/incrementalRenderer.tsx',
    'container.innerHTML = newHtml;',
    NOTE.MD2_HTML,
  ],
  ['components/markdown2/index.tsx', 'src: string;', NOTE.MD2_IMG],
  [
    'components/markdown2/index.tsx',
    "containerRef.current.innerHTML = '<div>Markdown 渲染错误</div>';",
    NOTE.MD2_ERR,
  ],
  ['components/markdown2/index.tsx', 'src={previewImgBlobUrl}', NOTE.MD2_IMG],
  [
    'components/markdown2/mermaidRenderer.tsx',
    'mermaidContainer.innerHTML = safeSvg;',
    NOTE.MERMAID,
  ],
  [
    'components/markdown2/thinkingRenderer.tsx',
    'const html = container.innerHTML;',
    NOTE.MD2_READ,
  ],
  [
    'components/readerMcp/ReaderMcpDialog.tsx',
    '? readerMcpUrl(window.location.origin, data.host_served, kbDetail?.base_url)',
    NOTE.READLOC,
  ],
  ['components/readerMcp/ReaderMcpDialog.tsx', 'action={', NOTE.TYPE],
  [
    'components/readerMcp/ReaderMcpDialog.tsx',
    "<Button size='small' onClick={() => window.location.reload()}>",
    NOTE.RELOAD,
  ],
  [
    'components/sourceCodeLink/index.tsx',
    'href={sourceCodeUrl || DEFAULT_SOURCE_CODE_URL}',
    NOTE.SOURCE_CODE,
  ],
  [
    'hooks/useCopyProtection.ts',
    'copySourceHref(window.location.href),',
    NOTE.COPY_READ,
  ],
  [
    'hooks/useScroll.ts',
    'location.hash = encodeURIComponent(targetHeading.textContent);',
    NOTE.HASH,
  ],
  [
    'hooks/useScroll.ts',
    'const hash = decodeURIComponent(location.hash).slice(1);',
    NOTE.HASH,
  ],
  [
    'request/httpClient.ts',
    'const { pathname: path, search: query, hash } = location;',
    NOTE.NAV_LOGIN,
  ],
  [
    'request/httpClient.ts',
    'window.location.href = [pathname, search]?.join("?");',
    NOTE.NAV_LOGIN,
  ],
  [
    'request/httpClient.ts',
    'if (!pathnameWhiteList.includes(window.location.pathname)) {',
    NOTE.READLOC,
  ],
  [
    'request/httpClient.ts',
    '//     const pathname = window.location.pathname;',
    NOTE.COMMENT,
  ],
  [
    'request/httpClient.ts',
    '//       window.location.href = "/block";',
    NOTE.COMMENT,
  ],
  [
    'request/pro/httpClient.ts',
    'location.href.replace(location.origin, ""),',
    NOTE.NAV_LOGIN,
  ],
  [
    'request/pro/httpClient.ts',
    'window.location.href = [pathname, search]?.join("?");',
    NOTE.NAV_LOGIN,
  ],
  [
    'request/pro/httpClient.ts',
    'if (!pathnameWhiteList.includes(window.location.pathname)) {',
    NOTE.READLOC,
  ],
  [
    'request/pro/httpClient.ts',
    '//     const pathname = window.location.pathname;',
    NOTE.COMMENT,
  ],
  [
    'request/pro/httpClient.ts',
    '//       window.location.href = "/block";',
    NOTE.COMMENT,
  ],
  ['request/types.ts', 'action: "delete";', NOTE.TYPE],
  [
    'request/types.ts',
    '/** action: improve, summary, extend, shorten, etc. */',
    NOTE.TYPE,
  ],
  [
    'utils/captcha.ts',
    'window.location.origin + `${basePath}/cap@0.0.6/cap_wasm.min.js`;',
    NOTE.CAP_WASM,
  ],
  [
    'utils/copyProtection.ts',
    'export function copySourceHref(href: string): string {',
    NOTE.TYPE,
  ],
  [
    'utils/copyProtection.ts',
    'export function copySourceSuffix(href: string): string {',
    NOTE.TYPE,
  ],
  ['utils/copyProtection.ts', 'href: string,', NOTE.TYPE],
  ['utils/copyProtection.ts', 'innerHTML: string;', NOTE.TYPE],
  ['utils/copyProtection.ts', 'href: string,', NOTE.TYPE],
  [
    'utils/copyProtection.ts',
    '`${box.innerHTML}<p>-----------------------------------------<br>内容来自 ${escapeHtml(href)}</p>`,',
    NOTE.COPY_HTML,
  ],
  ['utils/copyProtection.ts', 'href: string,', NOTE.TYPE],
  [
    'utils/loginRedirect.ts',
    'return target.origin === origin ? target.href : fallback;',
    NOTE.LOGIN_REDIRECT,
  ],
  ['views/auth/login.tsx', 'window.location.origin,', NOTE.LOGIN_REDIRECT],
  [
    'views/auth/login.tsx',
    "window.open(redirectUrl, '_self');",
    NOTE.LOGIN_REDIRECT,
  ],
  [
    'views/auth/login.tsx',
    "window.location.href = res.url || '/';",
    NOTE.LOGIN_THIRD,
  ],
  [
    'views/auth/login.tsx',
    "window.location.href = res.url || '/';",
    NOTE.LOGIN_THIRD,
  ],
  [
    'views/auth/login.tsx',
    "window.location.href = res.url || '/';",
    NOTE.LOGIN_THIRD,
  ],
  [
    'views/auth/login.tsx',
    "window.location.href = res.url || '/';",
    NOTE.LOGIN_THIRD,
  ],
  [
    'views/auth/login.tsx',
    "window.location.href = res.url || '/';",
    NOTE.LOGIN_THIRD,
  ],
  [
    'views/auth/login.tsx',
    "window.location.href = res.url || '/';",
    NOTE.LOGIN_THIRD,
  ],
  [
    'views/auth/login.tsx',
    "window.location.href = res.url || '/';",
    NOTE.LOGIN_THIRD,
  ],
  [
    'views/auth/login.tsx',
    "window.open(redirectUrl, '_self');",
    NOTE.LOGIN_REDIRECT,
  ],
  [
    'views/auth/login.tsx',
    "window.open(redirectUrl, '_self');",
    NOTE.LOGIN_REDIRECT,
  ],
  [
    'views/auth/login.tsx',
    'src={getImagePath(kbDetail?.settings?.icon, basePath)}',
    NOTE.IMG,
  ],
  [
    'views/auth/login.tsx',
    "<Image src={Logo.src} width={40} height={40} alt='logo' />",
    NOTE.IMG,
  ],
  ['views/chat/ChatLoading.tsx', 'src={LoadingIcon.src}', NOTE.STATIC_IMG],
  ['views/editor/edit/AIGenerate.tsx', "action: 'rephrase',", NOTE.TYPE],
  ['views/editor/index.tsx', "window.open('', '_self');", NOTE.EDITOR_CLOSE],
  ['views/editor/index.tsx', "window.location.href = '/';", NOTE.EDITOR_CLOSE],
  [
    'views/feedback/index.tsx',
    "<Image src={feedback.src} alt='success' width={300} height={300} />",
    NOTE.STATIC_IMG,
  ],
  ['views/h5Chat/index.tsx', 'src={LoadingIcon.src}', NOTE.STATIC_IMG],
  [
    'views/home/index.tsx',
    "href: getImagePath(item.href || '/node', basePath),",
    NOTE.HOME_NAV,
  ],
  [
    'views/node/CatalogFolder.tsx',
    '<Link href={`${basePath}/node/${item.id}`} prefetch={false}>',
    NOTE.SITE_PATH,
  ],
  [
    'views/node/CatalogFolder.tsx',
    'href={`${basePath}/node/${item.id}`}',
    NOTE.SITE_PATH,
  ],
  [
    'views/node/DocAnchor.tsx',
    'location.hash = encodeURIComponent(heading.textContent);',
    NOTE.HASH,
  ],
  ['views/node/NoPermission.tsx', 'src={NoPermissionImg.src}', NOTE.STATIC_IMG],
  [
    'views/node/components/AdjacentDocNav.tsx',
    'href={`${basePath}/node/${prev.id}`}',
    NOTE.SITE_PATH,
  ],
  [
    'views/node/components/AdjacentDocNav.tsx',
    'href={`${basePath}/node/${next.id}`}',
    NOTE.SITE_PATH,
  ],
  [
    'views/node/components/CommentSection.tsx',
    'src={getImagePath(url, basePath)}',
    NOTE.IMG,
  ],
  [
    'views/node/folderList.tsx',
    'href={`${basePath}/node/${item.id}`}',
    NOTE.SITE_PATH,
  ],
  [
    'views/widget/AiQaContent.tsx',
    "<Image src={aiLoading} alt='ai-loading' width={20} height={20} />",
    NOTE.STATIC_IMG,
  ],
  [
    'views/widget/AiQaContent.tsx',
    'const currentUrl = new URL(window.location.href);',
    NOTE.READLOC,
  ],
  [
    'views/widget/AiQaContent.tsx',
    'const currentUrl = new URL(window.location.href);',
    NOTE.READLOC,
  ],
  [
    'views/widget/AiQaContent.tsx',
    'src={getImagePath(kbDetail?.settings?.icon || Logo.src, basePath)}',
    NOTE.IMG,
  ],
  ['views/widget/AiQaContent.tsx', 'window.open(', NOTE.SITE_PATH],
  ['views/widget/AiQaContent.tsx', 'src={aiLoading}', NOTE.STATIC_IMG],
  ['views/widget/AiQaContent.tsx', 'src={image.url}', NOTE.IMG],
  [
    'views/widget/AiQaContent.tsx',
    '// onClick={() => fileInputRef.current?.click()}',
    NOTE.COMMENT,
  ],
  [
    'views/widget/SearchDocContent.tsx',
    "window.open(`${basePath}/node/${result.node_id}`, '_blank');",
    NOTE.SITE_PATH,
  ],
  [
    'views/widget/SearchDocContent.tsx',
    'src={getImagePath(kbDetail?.settings?.icon || Logo.src, basePath)}',
    NOTE.IMG,
  ],
  [
    'views/widget/SearchDocContent.tsx',
    "<Image src={noDocImage} alt='暂无结果' width={250} />",
    NOTE.STATIC_IMG,
  ],
  ['utils/shareLink.ts', 'href: string | null | undefined,', NOTE.SHARE_LINKED],
  [
    'views/shareLink/index.tsx',
    'setToken(readShareToken(window.location.hash));',
    NOTE.READLOC,
  ],
  [
    'views/shareLink/index.tsx',
    "setDocId(new URLSearchParams(window.location.search).get('doc') || '');",
    NOTE.READLOC,
  ],
  [
    'views/shareLink/index.tsx',
    'window.location.pathname,',
    NOTE.SHARE_DOC_HREF,
  ],
  ['views/shareLink/index.tsx', 'window.location.origin,', NOTE.SHARE_LINKED],
];
