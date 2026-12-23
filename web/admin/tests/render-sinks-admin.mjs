// Inventory of the places in the admin console's source (src/)
// that set an address (href, src, action, location, window.open, clicking a
// DOM link), insert HTML or set attributes. Each entry says whether the value
// comes from document content and how it is checked. Checked against the
// source by tests/render-sinks.test.mjs: a new place fails the test
// until it is reviewed and listed here; a listed place that no longer exists
// fails too.

const NOTE = {
  ROUTER: '路由对象，只读取当前路径。',
  NAV_FIXED: '跳到固定的站内页面。',
  TYPE: '类型、参数名或接口字段，不是地址。',
  IMG: '图片 src（头像、图标、上传的图片等）：浏览器不会把图片地址当脚本执行，不需要检查。',
  READLOC: '读取当前页面地址（拼接站内地址或作默认值），不写入。',
  STATIC_IMG: '打包进来的静态图片，不来自文档。',
  KBURL:
    '知识库前台地址：用管理员配置的域名、端口和当前主机名拼出 http(s):// 开头的地址，再加文档 id，不来自文档内容。',
  CONST: '固定值或空值，不来自文档。',
  CONFIG_EDIT: '管理员在设置里填写的链接，只保存，不在后台打开。',
  SITE_PATH: '站内固定路径加文档 id（接口返回的 id），不来自文档内容。',
  MD_RAW:
    'AI 回答等 Markdown：允许原始 HTML，随后由 rehype-sanitize 按白名单（含协议白名单）清理。',
  CONST_URL: '代码里写死的官网、文档地址，不来自文档。',
  VERSION_IMG: '版本标识图片：来自代码里的常量表，不来自文档。',
  FILEINPUT: '点击隐藏的文件选择框，不涉及地址。',
  IMGLOAD:
    '本地读取图片：地址是 FileReader 得到的 data: 结果，只作为 Image().src。',
  CAPTCHA: '加载固定的第三方验证码脚本，地址写死，不来自文档。',
  CSS: '加载站内固定的样式文件（basename + /panda-wiki.css）。',
  AI_SOURCE:
    'AI 问答引用的来源链接：来自接口；React 19 会拦截 javascript: href，顶层页面打开 data: 会被浏览器拦截。',
  BLOB_EXPORT:
    '导出文档：Blob 生成的 blob: 地址加 download 属性，下载而不是打开。',
  LOGIN_SAFE: '登录后跳转：new URL 解析后比较 origin，只允许本站路径。',
  CAP_WASM: '人机验证组件的 wasm 地址：当前 origin 加站内固定路径。',
  LOGIN_THIRD:
    '后端返回的第三方登录地址（企业微信等 OAuth 入口），不来自文档。',
  COMMENT: '注释。',
  MCP: '读取当前主机名拼出显示用的 MCP 地址文本。',
  LINK_MORE: '设置卡片的“了解更多”链接：调用方传入写死的文档地址。',
  NAV_LOGIN: '登录失效时跳到站内登录页，redirect 是编码后的当前地址。',
  LINKFIX:
    '文本处理：把文档里的链接补成完整地址，只改字符串；结果作为文档内容保存，显示时按文档内容检查。',
  MAPSCRIPT:
    '加载地图数据脚本：只由 MapChart 调用，地址是站内固定路径（basename + 固定文件名）。',
};

// [file, the code on that line (trimmed; its first 100 characters for longer lines), note]
export const ADMIN_SINKS = [
  ['App.tsx', 'const location = useLocation();', NOTE.ROUTER],
  ['App.tsx', 'const { pathname } = location;', NOTE.ROUTER],
  [
    'App.tsx',
    "window.location.href = window.__BASENAME__ + '/login';",
    NOTE.NAV_FIXED,
  ],
  ['api/type.ts', 'action: NodeAction;', NOTE.TYPE],
  ['components/Avatar/index.tsx', 'src={src}', NOTE.IMG],
  ['components/Avatar/index.tsx', 'src={src || Logo}', NOTE.IMG],
  [
    'components/CreateWikiModal/index.tsx',
    'const location = useLocation();',
    NOTE.ROUTER,
  ],
  [
    'components/CreateWikiModal/index.tsx',
    "if (location.pathname === '/') {",
    NOTE.ROUTER,
  ],
  [
    'components/CreateWikiModal/steps/Step2Config.tsx',
    'domain: window.location.hostname,',
    NOTE.READLOC,
  ],
  [
    'components/CreateWikiModal/steps/Step3Import.tsx',
    "<Box component='img' src={importDoc} sx={{ width: '100%' }}></Box>",
    NOTE.STATIC_IMG,
  ],
  [
    'components/CreateWikiModal/steps/Step4Publish.tsx',
    "<Box component='img' src={publish} sx={{ width: '100%' }}></Box>",
    NOTE.STATIC_IMG,
  ],
  [
    'components/CreateWikiModal/steps/Step5Test.tsx',
    "<Box component='img' src={test} sx={{ width: '100%' }}></Box>",
    NOTE.STATIC_IMG,
  ],
  [
    'components/CreateWikiModal/steps/Step6Decorate.tsx',
    "<Box component='img' src={decorate} sx={{ width: '100%' }}></Box>",
    NOTE.STATIC_IMG,
  ],
  [
    'components/CreateWikiModal/steps/Step7Complete.tsx',
    "<Box component='img' src={complete} sx={{ width: 274 }}></Box>",
    NOTE.STATIC_IMG,
  ],
  [
    'components/CreateWikiModal/steps/Step7Complete.tsx',
    "window.open(wikiUrl, '_blank');",
    NOTE.KBURL,
  ],
  ['components/CreateWikiModal/steps/initData.ts', "href: '',", NOTE.CONST],
  [
    'components/CreateWikiModal/steps/initData.ts',
    "href: 'https://pandawiki.qa.baizhi.cloud',",
    NOTE.CONST,
  ],
  ['components/CustomImage/index.tsx', 'src: string;', NOTE.TYPE],
  ['components/CustomImage/index.tsx', 'src={src}', NOTE.IMG],
  ['components/CustomImage/index.tsx', 'src={src}', NOTE.IMG],
  [
    'components/CustomModal/components/config/BannerConfig/Item.tsx',
    'href: string;',
    NOTE.TYPE,
  ],
  [
    'components/CustomModal/components/config/BannerConfig/Item.tsx',
    'const updatedItem = { ...item, href: e.target.value };',
    NOTE.CONFIG_EDIT,
  ],
  [
    'components/CustomModal/components/config/BannerConfig/index.tsx',
    "{ id: nextId, text: '', type: 'contained', href: '' },",
    NOTE.CONST,
  ],
  [
    'components/CustomModal/components/config/NavDocConfig/AddNavContent.tsx',
    "<img src={Nodata} alt='empty' style={{ width: 100, height: 100 }} />",
    NOTE.STATIC_IMG,
  ],
  ['components/CustomModal/constants.tsx', 'href: string;', NOTE.TYPE],
  [
    'components/Drag/DragTree/TreeItem.tsx',
    "window.open(`/doc/editor/${item.id}`, '_blank');",
    NOTE.SITE_PATH,
  ],
  [
    'components/EmptyState/index.tsx',
    "<img src={NoData} width={imageWidth} alt='' />",
    NOTE.STATIC_IMG,
  ],
  [
    'components/Header/index.tsx',
    "window.open(wikiUrl, '_blank');",
    NOTE.KBURL,
  ],
  [
    'components/KB/KBCreate.tsx',
    'const location = useLocation();',
    NOTE.ROUTER,
  ],
  ['components/KB/KBCreate.tsx', 'const { pathname } = location;', NOTE.ROUTER],
  [
    'components/KB/KBCreate.tsx',
    'domain: window.location.hostname,',
    NOTE.ROUTER,
  ],
  ['components/KB/KBCreate.tsx', 'href={', NOTE.KBURL],
  ['components/KB/KBCreate.tsx', 'href={', NOTE.KBURL],
  [
    'components/KB/KBSelect.tsx',
    'const location = useLocation();',
    NOTE.ROUTER,
  ],
  [
    'components/KB/KBSelect.tsx',
    "const resetPagination = location.pathname.includes('/conversation');",
    NOTE.ROUTER,
  ],
  ['components/LottieIcon/index.tsx', 'src: any;', NOTE.TYPE],
  [
    'components/MapChart/index.tsx',
    'new URL(pathname, window.location.origin).toString();',
    NOTE.READLOC,
  ],
  [
    'components/MarkDown/index.tsx',
    "import rehypeRaw from 'rehype-raw';",
    NOTE.MD_RAW,
  ],
  ['components/MarkDown/index.tsx', "src={getBasePath(src || '')}", NOTE.IMG],
  [
    'components/Sidebar/AuthTypeModal.tsx',
    "src={latestVersion === '' ? HelpCenter : IconUpgrade}",
    NOTE.STATIC_IMG,
  ],
  ['components/Sidebar/AuthTypeModal.tsx', 'window.open(', NOTE.CONST_URL],
  ['components/Sidebar/AuthTypeModal.tsx', 'src={Takeoff}', NOTE.STATIC_IMG],
  ['components/Sidebar/AuthTypeModal.tsx', 'src={HelpCenter}', NOTE.STATIC_IMG],
  [
    'components/Sidebar/AuthTypeModal.tsx',
    "window.open('https://baizhi.cloud/consult');",
    NOTE.CONST_URL,
  ],
  ['components/Sidebar/AuthTypeModal.tsx', 'src={Takeoff}', NOTE.STATIC_IMG],
  ['components/Sidebar/AuthTypeModal.tsx', 'src={error}', NOTE.STATIC_IMG],
  ['components/Sidebar/AuthTypeModal.tsx', 'src={HelpCenter}', NOTE.STATIC_IMG],
  [
    'components/Sidebar/AuthTypeModal.tsx',
    "window.open('https://baizhi.cloud/consult');",
    NOTE.CONST_URL,
  ],
  [
    'components/Sidebar/Version.tsx',
    '<img src={versionInfo.image} style={{ height: 13, marginTop: -1 }} />',
    NOTE.VERSION_IMG,
  ],
  [
    'components/Sidebar/Version.tsx',
    "src={latestVersion === '' ? HelpCenter : IconUpgrade}",
    NOTE.STATIC_IMG,
  ],
  [
    'components/Sidebar/index.tsx',
    '<Avatar src={Logo} sx={{ width: 30, height: 30 }} />',
    NOTE.STATIC_IMG,
  ],
  [
    'components/Sidebar/index.tsx',
    "window.open('https://pandawiki.docs.baizhi.cloud/', '_blank')",
    NOTE.CONST_URL,
  ],
  [
    'components/Sidebar/index.tsx',
    "window.open('https://github.com/chaitin/PandaWiki', '_blank')",
    NOTE.CONST_URL,
  ],
  ['components/Sidebar/index.tsx', 'src={Qrcode}', NOTE.STATIC_IMG],
  ['components/Sidebar/index.tsx', 'window.open(', NOTE.CONST_URL],
  [
    'components/System/component/Member.tsx',
    '<img src={NoData} width={150} />',
    NOTE.STATIC_IMG,
  ],
  [
    'components/System/component/MemberAdd.tsx',
    "if (location.pathname.startsWith('/setting')) {",
    NOTE.ROUTER,
  ],
  [
    'components/System/component/ModelConfig.tsx',
    'src={ErrorJSON}',
    NOTE.STATIC_IMG,
  ],
  [
    'components/System/component/ModelConfig.tsx',
    'src={ErrorJSON}',
    NOTE.STATIC_IMG,
  ],
  [
    'components/System/component/ModelConfig.tsx',
    'src={ErrorJSON}',
    NOTE.STATIC_IMG,
  ],
  [
    'components/System/component/ModelConfig.tsx',
    'src={ErrorJSON}',
    NOTE.STATIC_IMG,
  ],
  [
    'components/UploadFile/Drag.tsx',
    'onClick={() => fileInputRef.current?.click()}',
    NOTE.FILEINPUT,
  ],
  [
    'components/UploadFile/Drag.tsx',
    'onClick={() => fileInputRef.current?.click()}',
    NOTE.FILEINPUT,
  ],
  [
    'components/UploadFile/FileText.tsx',
    'onClick={() => fileInputRef.current?.click()}',
    NOTE.FILEINPUT,
  ],
  ['components/UploadFile/index.tsx', 'src={getBasePath(preview)}', NOTE.IMG],
  [
    'components/UploadFile/index.tsx',
    'img.src = event.target?.result as string;',
    NOTE.IMGLOAD,
  ],
  [
    'components/VersionMask/index.tsx',
    'src={nextVersionInfo.image}',
    NOTE.VERSION_IMG,
  ],
  [
    'components/VersionMask/index.tsx',
    'src={nextVersionInfo.image}',
    NOTE.VERSION_IMG,
  ],
  [
    'components/VersionMask/index.tsx',
    'src={nextVersionInfo.image}',
    NOTE.VERSION_IMG,
  ],
  ['hooks/useBindCaptcha.ts', "action: 'pow',", NOTE.TYPE],
  ['hooks/useBindCaptcha.ts', '(action: any, data: any) => {', NOTE.TYPE],
  ['hooks/useBindCaptcha.ts', 'script.src =', NOTE.CAPTCHA],
  ['main.tsx', 'const loadCSS = (href: string) => {', NOTE.CSS],
  ['main.tsx', 'link.href = href;', NOTE.CSS],
  [
    'pages/401/index.tsx',
    "<StyledImage src={NoPermissionImg} alt='no-permission' />",
    NOTE.STATIC_IMG,
  ],
  [
    'pages/contribution/index.tsx',
    '<img src={record?.avatar || Logo} width={16} />',
    NOTE.IMG,
  ],
  ['pages/conversation/Detail.tsx', 'src={item.favicon}', NOTE.IMG],
  ['pages/conversation/Detail.tsx', 'href={item.url}', NOTE.AI_SOURCE],
  ['pages/conversation/Detail.tsx', 'src={getBasePath(url)}', NOTE.IMG],
  [
    'pages/conversation/index.tsx',
    '<img src={user?.avatar || Logo} width={16} />',
    NOTE.IMG,
  ],
  [
    'pages/conversation/index.tsx',
    '<img src={NoData} width={174} />',
    NOTE.STATIC_IMG,
  ],
  [
    'pages/document/component/AddDocByType/FormSubmit/index.tsx',
    'href={TYPE_CONFIG[type].usage}',
    NOTE.CONST_URL,
  ],
  [
    'pages/document/component/DocAddByCustomText.tsx',
    "window.open(`/doc/editor/${id}`, '_blank');",
    NOTE.SITE_PATH,
  ],
  ['pages/document/component/DocDelete.tsx', "action: 'delete',", NOTE.TYPE],
  ['pages/document/component/DocStatus.tsx', 'action: status,', NOTE.TYPE],
  [
    'pages/document/editor/component/LeaveBlockedDialog.tsx',
    'const run = async (action: () => Promise<void>) => {',
    NOTE.TYPE,
  ],
  [
    'pages/document/editor/edit/AIGenerate.tsx',
    "action: 'rephrase',",
    NOTE.TYPE,
  ],
  [
    'pages/document/editor/edit/Header.tsx',
    "window.open(`/doc/editor/${value.id}`, '_blank');",
    NOTE.SITE_PATH,
  ],
  ['pages/document/editor/edit/Header.tsx', 'window.open(', NOTE.KBURL],
  ['pages/document/editor/edit/Wrap.tsx', 'a.href = url;', NOTE.BLOB_EXPORT],
  ['pages/document/editor/edit/Wrap.tsx', 'a.click();', NOTE.BLOB_EXPORT],
  [
    'pages/document/layout/DocPageList/DocPageListContainer.tsx',
    "window.open(`${wikiUrl}/node/${id}`, '_blank');",
    NOTE.KBURL,
  ],
  [
    'pages/feedback/Comments.tsx',
    "window.open(`${baseUrl}/node/${record.node_id}`, '_blank');",
    NOTE.KBURL,
  ],
  [
    'pages/feedback/Comments.tsx',
    '<img src={NoData} width={174} />',
    NOTE.STATIC_IMG,
  ],
  ['pages/feedback/Comments.tsx', 'src={getBasePath(url)}', NOTE.IMG],
  [
    'pages/feedback/DocumentFeedback.tsx',
    "window.open(`${siteUrl}/node/${record.node_id}`, '_blank');",
    NOTE.KBURL,
  ],
  [
    'pages/feedback/DocumentFeedback.tsx',
    "<img src={NoData} width={174} alt='' />",
    NOTE.STATIC_IMG,
  ],
  [
    'pages/feedback/Evaluate.tsx',
    '<img src={user?.avatar || Logo} width={16} />',
    NOTE.IMG,
  ],
  [
    'pages/feedback/Evaluate.tsx',
    '<img src={NoData} width={174} />',
    NOTE.STATIC_IMG,
  ],
  [
    'pages/login/index.tsx',
    'const url = new URL(target, window.location.origin);',
    NOTE.LOGIN_SAFE,
  ],
  [
    'pages/login/index.tsx',
    "if (url.origin !== window.location.origin) return '/';",
    NOTE.LOGIN_SAFE,
  ],
  ['pages/login/index.tsx', 'window.location.origin +', NOTE.CAP_WASM],
  [
    'pages/login/index.tsx',
    'const params = new URLSearchParams(window.location.search);',
    NOTE.READLOC,
  ],
  [
    'pages/login/index.tsx',
    "window.history.replaceState(null, '', window.location.pathname);",
    NOTE.READLOC,
  ],
  [
    'pages/login/index.tsx',
    "window.history.replaceState(null, '', window.location.pathname);",
    NOTE.READLOC,
  ],
  [
    'pages/login/index.tsx',
    'window.location.href = res.url;',
    NOTE.LOGIN_THIRD,
  ],
  [
    'pages/login/index.tsx',
    '<Avatar src={Logo} sx={{ width: 64, height: 64, mb: 1 }} />',
    NOTE.STATIC_IMG,
  ],
  [
    'pages/mcpKeys/index.tsx',
    '<img src={NoData} width={140} />',
    NOTE.STATIC_IMG,
  ],
  ['pages/mcpKeys/index.tsx', 'window.location.origin,', NOTE.READLOC],
  [
    'pages/release/components/VersionDelete.tsx',
    "// updateNodeAction({ ids: data.map(item => item.id), kb_id, action: 'delete' }).then(() => {",
    NOTE.COMMENT,
  ],
  [
    'pages/release/components/VersionReset.tsx',
    "// updateNodeAction({ ids: data.map(item => item.id), kb_id, action: 'delete' }).then(() => {",
    NOTE.COMMENT,
  ],
  [
    'pages/release/index.tsx',
    '<img src={NoData} width={174} />',
    NOTE.STATIC_IMG,
  ],
  [
    'pages/setting/component/AddRecommendContent.tsx',
    "<img src={Nodata} alt='empty' style={{ width: 100, height: 100 }} />",
    NOTE.STATIC_IMG,
  ],
  [
    'pages/setting/component/AddRole.tsx',
    '<img src={NoData} width={150} />',
    NOTE.STATIC_IMG,
  ],
  ['pages/setting/component/CardAuth.tsx', 'src={record.avatar_url}', NOTE.IMG],
  [
    'pages/setting/component/CardAuth.tsx',
    "href: 'https://pandawiki.docs.baizhi.cloud/node/01986040-602c-736c-b99f-0b3cb9bb89e5',",
    NOTE.CONST_URL,
  ],
  [
    'pages/setting/component/CardAuth.tsx',
    '<img src={NoData} width={124} />',
    NOTE.STATIC_IMG,
  ],
  [
    'pages/setting/component/CardCustom.tsx',
    "<img src={documentPng} width={200} height={115.28} alt='全屏' />",
    NOTE.STATIC_IMG,
  ],
  [
    'pages/setting/component/CardCustom.tsx',
    'src={welcomePng}',
    NOTE.STATIC_IMG,
  ],
  [
    'pages/setting/component/CardKB.tsx',
    '<img src={NoData} width={104} />',
    NOTE.STATIC_IMG,
  ],
  [
    'pages/setting/component/CardMCP.tsx',
    'const hostRaw = kb?.access_settings?.hosts?.[0] || window.location.hostname;',
    NOTE.MCP,
  ],
  [
    'pages/setting/component/CardMCP.tsx',
    "const host = hostRaw === '*' ? window.location.hostname : hostRaw;",
    NOTE.MCP,
  ],
  [
    'pages/setting/component/CardMCP.tsx',
    "return `${protocol}://${window.location.hostname}${isHttps ? '' : `:${window.location.port}`}/mcp`;",
    NOTE.MCP,
  ],
  [
    'pages/setting/component/CardMCP.tsx',
    "href: 'https://pandawiki.docs.baizhi.cloud/node/019aa45c-90c1-7e6f-b17a-74ab1b200153',",
    NOTE.CONST_URL,
  ],
  [
    'pages/setting/component/CardRobotDing.tsx',
    "href: 'https://pandawiki.docs.baizhi.cloud/node/01971b5f-258e-7c3d-b26a-42e96aea068b',",
    NOTE.CONST_URL,
  ],
  [
    'pages/setting/component/CardRobotDiscord.tsx',
    "href: 'https://pandawiki.docs.baizhi.cloud/node/0197d4e2-b5d9-7903-b12b-66e12cf2f715',",
    NOTE.CONST_URL,
  ],
  [
    'pages/setting/component/CardRobotFeishu.tsx',
    "href: 'https://pandawiki.docs.baizhi.cloud/node/01971b5f-4520-7c4b-8b4e-683ec5235adc',",
    NOTE.CONST_URL,
  ],
  [
    'pages/setting/component/CardRobotLark.tsx',
    "href: 'https://pandawiki.docs.baizhi.cloud/node/019a0131-8ad5-7653-89aa-60f75da44d14',",
    NOTE.CONST_URL,
  ],
  [
    'pages/setting/component/CardRobotWechatOfficeAccount.tsx',
    "href: 'https://pandawiki.docs.baizhi.cloud/node/01983a6a-62f2-7ecf-b7c9-606d88683f9e',",
    NOTE.CONST_URL,
  ],
  [
    'pages/setting/component/CardRobotWecom.tsx',
    "href: 'https://pandawiki.docs.baizhi.cloud/node/01971b5f-67e1-73c8-8582-82ccac49cc96',",
    NOTE.CONST_URL,
  ],
  [
    'pages/setting/component/CardRobotWecomAIBot.tsx',
    "href: 'https://pandawiki.docs.baizhi.cloud/node/0199f02c-d0c2-78f0-b89d-09065e72d4e9',",
    NOTE.CONST_URL,
  ],
  [
    'pages/setting/component/CardRobotWecomService.tsx',
    "href: 'https://pandawiki.docs.baizhi.cloud/node/01980888-bb0c-77d6-bc45-4636249b0d96',",
    NOTE.CONST_URL,
  ],
  [
    'pages/setting/component/CardStyle.tsx',
    "<img src={doc_width_full} width={200} alt='全屏' />",
    NOTE.STATIC_IMG,
  ],
  [
    'pages/setting/component/CardStyle.tsx',
    "<img src={doc_width_wide} width={200} alt='超宽' />",
    NOTE.STATIC_IMG,
  ],
  [
    'pages/setting/component/CardStyle.tsx',
    "<img src={doc_width_normal} width={200} alt='常规' />",
    NOTE.STATIC_IMG,
  ],
  ['pages/setting/component/Common.tsx', 'href: string;', NOTE.TYPE],
  ['pages/setting/component/Common.tsx', 'href: string;', NOTE.TYPE],
  [
    'pages/setting/component/Common.tsx',
    'href={linkMore.href}',
    NOTE.LINK_MORE,
  ],
  ['pages/setting/component/ConfigKB.tsx', 'window.open(', NOTE.KBURL],
  [
    'pages/setting/component/ConfigKB.tsx',
    '`http://${window.location.hostname}:${kb.access_settings.ports[0]}`,',
    NOTE.KBURL,
  ],
  ['pages/setting/component/ConfigKB.tsx', 'window.open(', NOTE.KBURL],
  [
    'pages/setting/component/ConfigKB.tsx',
    ">{`http://${kb.access_settings.hosts[0] === '*' ? window.location.hostname : kb.access_settings.host",
    NOTE.KBURL,
  ],
  ['pages/setting/component/ConfigKB.tsx', 'window.open(', NOTE.KBURL],
  [
    'pages/setting/component/ConfigKB.tsx',
    '`https://${window.location.hostname}:${kb.access_settings.ssl_ports[0]}`,',
    NOTE.KBURL,
  ],
  ['pages/setting/component/ConfigKB.tsx', 'window.open(', NOTE.KBURL],
  [
    'pages/setting/component/ConfigKB.tsx',
    ">{`https://${kb.access_settings.hosts[0] === '*' ? window.location.hostname : kb.access_settings.hos",
    NOTE.KBURL,
  ],
  [
    'pages/setting/component/UserGroup/GroupTree.tsx',
    'src={record.avatar_url}',
    NOTE.IMG,
  ],
  [
    'pages/setting/component/UserGroup/GroupTree.tsx',
    '<img src={NoData} width={124} />',
    NOTE.STATIC_IMG,
  ],
  [
    'pages/setting/component/UserGroupModal.tsx',
    '<img src={NoData} width={150} />',
    NOTE.STATIC_IMG,
  ],
  [
    'pages/stat/Statistic/AreaMap.tsx',
    '<img src={Nodata} width={100} />',
    NOTE.STATIC_IMG,
  ],
  [
    'pages/stat/Statistic/ClientStat.tsx',
    '<img src={Nodata} width={100} />',
    NOTE.STATIC_IMG,
  ],
  [
    'pages/stat/Statistic/HostReferer.tsx',
    '<img src={Nodata} width={100} />',
    NOTE.STATIC_IMG,
  ],
  [
    'pages/stat/Statistic/HotDocs.tsx',
    '<img src={Nodata} width={100} />',
    NOTE.STATIC_IMG,
  ],
  [
    'pages/stat/Statistic/QAReferer.tsx',
    '<img src={Nodata} width={100} />',
    NOTE.STATIC_IMG,
  ],
  [
    'pages/stat/Statistic/RTVisitor.tsx',
    "<Box component={'img'} src={ClockIcon} width={12} />",
    NOTE.STATIC_IMG,
  ],
  [
    'pages/stat/Statistic/RTVisitor.tsx',
    'src={it?.info?.avatar_url || Logo}',
    NOTE.IMG,
  ],
  [
    'pages/stat/Statistic/RTVisitor.tsx',
    '<img src={Nodata} width={100} />',
    NOTE.STATIC_IMG,
  ],
  ['request/Node.ts', 'action: DomainNodeActionReq,', NOTE.TYPE],
  [
    'request/httpClient.ts',
    'const redirectAfterLogin = encodeURIComponent(location.href);',
    NOTE.NAV_LOGIN,
  ],
  [
    'request/httpClient.ts',
    'const pathname = location.pathname.startsWith("/user")',
    NOTE.NAV_LOGIN,
  ],
  [
    'request/httpClient.ts',
    'window.location.href = `${pathname}?${search}`;',
    NOTE.NAV_LOGIN,
  ],
  [
    'request/pro/httpClient.ts',
    'const redirectAfterLogin = encodeURIComponent(location.href);',
    NOTE.NAV_LOGIN,
  ],
  [
    'request/pro/httpClient.ts',
    'const pathname = location.pathname.startsWith("/user")',
    NOTE.NAV_LOGIN,
  ],
  [
    'request/pro/httpClient.ts',
    'window.location.href = `${pathname}?${search}`;',
    NOTE.NAV_LOGIN,
  ],
  ['request/types.ts', 'action: "delete";', NOTE.TYPE],
  [
    'request/types.ts',
    '/** action: improve, summary, extend, shorten, etc. */',
    NOTE.TYPE,
  ],
  [
    'utils/authRedirect.ts',
    "window.location.href = window.__BASENAME__ + '/login';",
    NOTE.NAV_FIXED,
  ],
  [
    'utils/draftBackup.ts',
    'action: (store: IDBObjectStore) => IDBRequest<T>,',
    NOTE.TYPE,
  ],
  [
    'utils/getBasename.ts',
    'const basename = getBasename(window.location.pathname);',
    NOTE.READLOC,
  ],
  [
    'utils/index.ts',
    'const isNotHttps = !/^https:\\/\\//.test(window.location.origin);',
    NOTE.READLOC,
  ],
  [
    'utils/index.ts',
    '* - 相对/根路径/上级路径 将基于 window.location.href 解析为绝对地址',
    NOTE.LINKFIX,
  ],
  [
    'utils/index.ts',
    "typeof window !== 'undefined' && window.location",
    NOTE.LINKFIX,
  ],
  ['utils/index.ts', '? window.location.href', NOTE.LINKFIX],
  [
    'utils/index.ts',
    "typeof window !== 'undefined' && window.location",
    NOTE.LINKFIX,
  ],
  ['utils/index.ts', '? window.location.protocol', NOTE.LINKFIX],
  ['utils/index.ts', 'const isProtocolLike = (href: string) =>', NOTE.LINKFIX],
  [
    'utils/index.ts',
    "const isHash = (href: string) => href.startsWith('#');",
    NOTE.LINKFIX,
  ],
  [
    'utils/index.ts',
    "const isSchemaRelative = (href: string) => href.startsWith('//');",
    NOTE.LINKFIX,
  ],
  ['utils/index.ts', 'const isBareDomain = (href: string) => {', NOTE.LINKFIX],
  [
    'utils/index.ts',
    'const resolveHref = (href: string): string => {',
    NOTE.LINKFIX,
  ],
  [
    'utils/index.ts',
    'text = text.replace(mdRe, (_m, label: string, href: string) => {',
    NOTE.LINKFIX,
  ],
  ['utils/index.ts', 'href: string,', NOTE.LINKFIX],
  ['utils/index.ts', 'src: string,', NOTE.LINKFIX],
  ['utils/loadScript.ts', 'script.src = url;', NOTE.MAPSCRIPT],
];
