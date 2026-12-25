import { ConstsLicenseEdition } from '@/request/types';

import freeVersion from '@/assets/images/free-version.png';
import proVersion from '@/assets/images/pro-version.png';
import businessVersion from '@/assets/images/business-version.png';
import enterpriseVersion from '@/assets/images/enterprise-version.png';

export const PROFESSION_VERSION_PERMISSION = [
  ConstsLicenseEdition.LicenseEditionProfession,
  ConstsLicenseEdition.LicenseEditionBusiness,
  ConstsLicenseEdition.LicenseEditionEnterprise,
];

export const BUSINESS_VERSION_PERMISSION = [
  ConstsLicenseEdition.LicenseEditionBusiness,
  ConstsLicenseEdition.LicenseEditionEnterprise,
];

export const ENTERPRISE_VERSION_PERMISSION = [
  ConstsLicenseEdition.LicenseEditionEnterprise,
];

export const VersionInfoMap = {
  [ConstsLicenseEdition.LicenseEditionFree]: {
    permission: ConstsLicenseEdition.LicenseEditionFree,
    label: '开源版',
    image: freeVersion,
    bgColor: '#8E9DAC',
  },
  [ConstsLicenseEdition.LicenseEditionProfession]: {
    permission: ConstsLicenseEdition.LicenseEditionProfession,
    label: '专业版',
    image: proVersion,
    bgColor: '#0933BA',
  },
  [ConstsLicenseEdition.LicenseEditionBusiness]: {
    permission: ConstsLicenseEdition.LicenseEditionBusiness,
    label: '商业版',
    image: businessVersion,
    bgColor: '#382A79',
  },
  [ConstsLicenseEdition.LicenseEditionEnterprise]: {
    permission: ConstsLicenseEdition.LicenseEditionEnterprise,
    label: '企业版',
    image: enterpriseVersion,
    bgColor: '#21222D',
  },
};

/**
 * 功能支持状态
 */
export enum FeatureStatus {
  /** 不支持 */
  NOT_SUPPORTED = 'not_supported',
  /** 支持 */
  SUPPORTED = 'supported',
  /** 基础配置 */
  BASIC = 'basic',
  /** 高级配置 */
  ADVANCED = 'advanced',
}

/**
 * 版本信息配置
 */
export interface VersionInfo {
  /** 版本名称 */
  label: string;
  /** 功能特性 */
  features: {
    /** Wiki 站点数量 */
    wikiCount: number;
    /** 每个 Wiki 的文档数量 */
    docCountPerWiki: number;
    /** 管理员数量 */
    adminCount: number;
    /** 管理员分权控制 */
    adminPermissionControl: FeatureStatus;
    /** SEO 配置 */
    seoConfig: FeatureStatus;
    /** 多语言支持 */
    multiLanguage: FeatureStatus;
    /** 自定义版权信息 */
    customCopyright: FeatureStatus;
    /** 访问流量分析 */
    trafficAnalysis: FeatureStatus;
    /** 自定义 AI 提示词 */
    customAIPrompt: FeatureStatus;
    /** SSO 登录 */
    ssoLogin: number;
    /** 访客权限控制 */
    visitorPermissionControl: FeatureStatus;
    /** 页面水印 */
    pageWatermark: FeatureStatus;
    /** 内容不可复制 */
    contentNoCopy: FeatureStatus;
    /** 敏感内容过滤 */
    sensitiveContentFilter: FeatureStatus;
    /** 网页挂件机器人 */
    webWidgetRobot: FeatureStatus;
    /** 飞书问答机器人 */
    feishuQARobot: FeatureStatus;
    /** 钉钉问答机器人 */
    dingtalkQARobot: FeatureStatus;
    /** 企业微信问答机器人 */
    wecomQARobot: FeatureStatus;
    /** 企业微信客服机器人 */
    wecomServiceRobot: FeatureStatus;
    /** Discord 问答机器人 */
    discordQARobot: FeatureStatus;
    /** 文档历史版本管理 */
    docVersionHistory: FeatureStatus;
    /** API 调用 */
    apiCall: FeatureStatus;
    /** 项目源码 */
    sourceCode: FeatureStatus;
  };
}

/**
 * 版本信息映射
 */
export const VERSION_INFO: Record<ConstsLicenseEdition, VersionInfo> = {
  [ConstsLicenseEdition.LicenseEditionFree]: {
    label: '开源版',
    features: {
      // 本 fork 去掉了开源版的数量上限（后端 domain/license.go 默认值同步放开）
      wikiCount: Infinity,
      docCountPerWiki: Infinity,
      adminCount: Infinity,
      adminPermissionControl: FeatureStatus.NOT_SUPPORTED,
      seoConfig: FeatureStatus.BASIC,
      multiLanguage: FeatureStatus.NOT_SUPPORTED,
      customCopyright: FeatureStatus.NOT_SUPPORTED,
      trafficAnalysis: FeatureStatus.BASIC,
      customAIPrompt: FeatureStatus.NOT_SUPPORTED,
      ssoLogin: 0,
      visitorPermissionControl: FeatureStatus.NOT_SUPPORTED,
      pageWatermark: FeatureStatus.NOT_SUPPORTED,
      contentNoCopy: FeatureStatus.NOT_SUPPORTED,
      sensitiveContentFilter: FeatureStatus.NOT_SUPPORTED,
      webWidgetRobot: FeatureStatus.BASIC,
      feishuQARobot: FeatureStatus.BASIC,
      dingtalkQARobot: FeatureStatus.BASIC,
      wecomQARobot: FeatureStatus.BASIC,
      wecomServiceRobot: FeatureStatus.BASIC,
      discordQARobot: FeatureStatus.BASIC,
      docVersionHistory: FeatureStatus.NOT_SUPPORTED,
      apiCall: FeatureStatus.NOT_SUPPORTED,
      sourceCode: FeatureStatus.SUPPORTED,
    },
  },
  [ConstsLicenseEdition.LicenseEditionProfession]: {
    label: '专业版',
    features: {
      wikiCount: 10,
      docCountPerWiki: 10000,
      adminCount: 20,
      adminPermissionControl: FeatureStatus.SUPPORTED,
      seoConfig: FeatureStatus.ADVANCED,
      multiLanguage: FeatureStatus.SUPPORTED,
      customCopyright: FeatureStatus.SUPPORTED,
      trafficAnalysis: FeatureStatus.ADVANCED,
      customAIPrompt: FeatureStatus.SUPPORTED,
      ssoLogin: 0,
      visitorPermissionControl: FeatureStatus.NOT_SUPPORTED,
      pageWatermark: FeatureStatus.NOT_SUPPORTED,
      contentNoCopy: FeatureStatus.NOT_SUPPORTED,
      sensitiveContentFilter: FeatureStatus.NOT_SUPPORTED,
      webWidgetRobot: FeatureStatus.ADVANCED,
      feishuQARobot: FeatureStatus.ADVANCED,
      dingtalkQARobot: FeatureStatus.ADVANCED,
      wecomQARobot: FeatureStatus.ADVANCED,
      wecomServiceRobot: FeatureStatus.ADVANCED,
      discordQARobot: FeatureStatus.ADVANCED,
      docVersionHistory: FeatureStatus.NOT_SUPPORTED,
      apiCall: FeatureStatus.NOT_SUPPORTED,
      sourceCode: FeatureStatus.NOT_SUPPORTED,
    },
  },
  [ConstsLicenseEdition.LicenseEditionBusiness]: {
    label: '商业版',
    features: {
      wikiCount: 20,
      docCountPerWiki: 10000,
      adminCount: 50,
      adminPermissionControl: FeatureStatus.SUPPORTED,
      seoConfig: FeatureStatus.ADVANCED,
      multiLanguage: FeatureStatus.SUPPORTED,
      customCopyright: FeatureStatus.SUPPORTED,
      trafficAnalysis: FeatureStatus.ADVANCED,
      customAIPrompt: FeatureStatus.SUPPORTED,
      ssoLogin: 2000,
      visitorPermissionControl: FeatureStatus.SUPPORTED,
      pageWatermark: FeatureStatus.SUPPORTED,
      contentNoCopy: FeatureStatus.SUPPORTED,
      sensitiveContentFilter: FeatureStatus.SUPPORTED,
      webWidgetRobot: FeatureStatus.ADVANCED,
      feishuQARobot: FeatureStatus.ADVANCED,
      dingtalkQARobot: FeatureStatus.ADVANCED,
      wecomQARobot: FeatureStatus.ADVANCED,
      wecomServiceRobot: FeatureStatus.ADVANCED,
      discordQARobot: FeatureStatus.ADVANCED,
      docVersionHistory: FeatureStatus.SUPPORTED,
      apiCall: FeatureStatus.SUPPORTED,
      sourceCode: FeatureStatus.NOT_SUPPORTED,
    },
  },
  [ConstsLicenseEdition.LicenseEditionEnterprise]: {
    label: '企业版',
    features: {
      wikiCount: Infinity,
      docCountPerWiki: Infinity,
      adminCount: Infinity,
      adminPermissionControl: FeatureStatus.SUPPORTED,
      seoConfig: FeatureStatus.ADVANCED,
      multiLanguage: FeatureStatus.SUPPORTED,
      customCopyright: FeatureStatus.SUPPORTED,
      trafficAnalysis: FeatureStatus.ADVANCED,
      customAIPrompt: FeatureStatus.SUPPORTED,
      ssoLogin: Infinity,
      visitorPermissionControl: FeatureStatus.SUPPORTED,
      pageWatermark: FeatureStatus.SUPPORTED,
      contentNoCopy: FeatureStatus.SUPPORTED,
      sensitiveContentFilter: FeatureStatus.SUPPORTED,
      webWidgetRobot: FeatureStatus.ADVANCED,
      feishuQARobot: FeatureStatus.ADVANCED,
      dingtalkQARobot: FeatureStatus.ADVANCED,
      wecomQARobot: FeatureStatus.ADVANCED,
      wecomServiceRobot: FeatureStatus.ADVANCED,
      discordQARobot: FeatureStatus.ADVANCED,
      docVersionHistory: FeatureStatus.SUPPORTED,
      apiCall: FeatureStatus.SUPPORTED,
      sourceCode: FeatureStatus.SUPPORTED,
    },
  },
};

/**
 * 功能特性标签映射
 */
export const FEATURE_LABELS: Record<string, string> = {
  wikiCount: 'Wiki 站点数量',
  docCountPerWiki: '每个 Wiki 的文档数量',
  adminCount: '管理员数量',
  adminPermissionControl: '管理员分权控制',
  seoConfig: 'SEO 配置',
  multiLanguage: '多语言支持',
  customCopyright: '自定义版权信息',
  trafficAnalysis: '访问流量分析',
  customAIPrompt: '自定义 AI 提示词',
  ssoLogin: 'SSO 登录',
  visitorPermissionControl: '访客权限控制',
  pageWatermark: '页面水印',
  contentNoCopy: '内容不可复制',
  sensitiveContentFilter: '敏感内容过滤',
  webWidgetRobot: '网页挂件机器人',
  feishuQARobot: '飞书问答机器人',
  dingtalkQARobot: '钉钉问答机器人',
  wecomQARobot: '企业微信问答机器人',
  wecomServiceRobot: '企业微信客服机器人',
  discordQARobot: 'Discord 问答机器人',
  docVersionHistory: '文档历史版本管理',
  apiCall: 'API 调用',
  sourceCode: '项目源码',
};

/**
 * 功能状态显示文本映射
 */
export const FEATURE_STATUS_LABELS: Record<FeatureStatus, string> = {
  [FeatureStatus.NOT_SUPPORTED]: '不支持',
  [FeatureStatus.SUPPORTED]: '支持',
  [FeatureStatus.BASIC]: '基础配置',
  [FeatureStatus.ADVANCED]: '高级配置',
};

/**
 * 本仓库自己实现、不依赖 license.edition 就放开的功能。
 *
 * 入口按这份清单逐项放开：做完一项加一项，不要扩大
 * PROFESSION_VERSION_PERMISSION / BUSINESS_VERSION_PERMISSION，那样会把没做完的
 * 功能一起放开。后端对应的能力开关在 backend/domain/license.go 的
 * baseEditionLimitationDefault。历史版本、水印等做完后也加到这里。
 */
export const IMPLEMENTED_FEATURES: ReadonlyArray<
  keyof VersionInfo['features'] | ForkFeature
> = [
  // 文档历史版本：已发布版本的列表、查看、对比和还原到草稿
  'docVersionHistory',
  // 前台页面水印、限制复制（只作用于正文和 AI 回答）
  'pageWatermark',
  'contentNoCopy',
  // 知识库成员的三档权限：完全控制、文档管理、数据运营
  'adminPermissionControl',
  // 访客用户组（手工组的增删改、层级、成员）和文档、目录的访问权限
  'visitorPermissionControl',
  // AI 问答的敏感词（提问和回答），不过滤搜索、评论和文档
  'sensitiveContentFilter',
  // 智能问答和智能摘要的提示词
  'customAIPrompt',
  // 近 7、30、90 天的统计和文档浏览量
  'trafficAnalysis',
  // 我的 MCP 密钥（后端总开关 MCP_ENABLED 关闭时入口仍会隐藏）
  'mcpToken',
  // 文档贡献：前台提交、后台审核（每个知识库的开关默认关闭）
  'contribute',
  // 文档评论审核：开关、待审状态、通过和拒绝
  'commentAudit',
  // 文档反馈（读者对文档提的意见，不是 AI 回答的评价）
  'documentFeedback',
  // 企业微信部门自动同步为访客用户组
  'authGroupSync',
  // 问答机器人 API（每个知识库默认关闭）和 API Token
  'apiCall',
  // 附件访问控制：受限文档里的图片和附件不能凭链接打开
  'fileAccess',
  // AI 问答的免责声明：前台、网页挂件、企业微信机器人的回答页面
  'aiDisclaimer',
  // 网页挂件和企业微信机器人的高级配置（不含版权信息）
  'webWidgetRobot',
  'wecomQARobot',
  'wecomServiceRobot',
  // 认证方式里的 GitHub 登录
  'githubLogin',
];

/**
 * 本仓库新增、商业版没有对应项的功能入口，同样由 IMPLEMENTED_FEATURES 控制。
 * - mcpToken：侧边栏个人区域的“我的 MCP 密钥”。入口另外跟随后端总开关
 *   （GET /api/v1/mcp_token/service 的 enabled）：关闭时隐藏；页面 /mcp-keys
 *   本身一直可以打开。
 * - commentAudit：反馈设置里的“评论审核”和评论列表的状态、通过、拒绝。
 * - documentFeedback：反馈设置里的“文档反馈”开关和反馈页的“文档反馈”。
 * - authGroupSync：认证设置里的“企业微信部门”（部门同步为访客用户组）。
 * - fileAccess：安全设置里的“附件访问控制”。默认关闭，按知识库开启。
 * - aiDisclaimer：反馈设置里的“免责声明”。
 * - contribute：侧边栏的“贡献”和反馈设置里的“文档贡献”。默认关闭，按知识库开启。
 *   商业版从专业版起提供，但不在上面的版本功能表里，所以也放在这里。
 * - githubLogin：认证方式里的 GitHub（钉钉、飞书、OAuth、CAS、LDAP 登录没有
 *   实现，不在这里，也不显示）。
 *
 * 版权信息（“本网站由 PandaWiki 提供技术支持”等上游署名）始终保留，不提供隐藏
 * 或替换的入口，不要加到这里。
 */
export type ForkFeature =
  | 'mcpToken'
  | 'authGroupSync'
  | 'commentAudit'
  | 'documentFeedback'
  | 'fileAccess'
  | 'aiDisclaimer'
  | 'contribute'
  | 'githubLogin';

export const isFeatureImplemented = (
  key: keyof VersionInfo['features'] | ForkFeature,
) => IMPLEMENTED_FEATURES.includes(key);

/**
 * 获取功能特性值。本仓库已实现的功能（IMPLEMENTED_FEATURES）在任何版本都视为
 * “支持”；分基础、高级两档的视为“高级配置”。
 */
export function getFeatureValue<K extends keyof VersionInfo['features']>(
  edition: ConstsLicenseEdition,
  key: K,
): VersionInfo['features'][K] {
  const value = (
    VERSION_INFO[edition] ||
    VERSION_INFO[ConstsLicenseEdition.LicenseEditionFree]
  ).features[key];
  if (isFeatureImplemented(key) && value === FeatureStatus.NOT_SUPPORTED) {
    return FeatureStatus.SUPPORTED as VersionInfo['features'][K];
  }
  if (isFeatureImplemented(key) && value === FeatureStatus.BASIC) {
    return FeatureStatus.ADVANCED as VersionInfo['features'][K];
  }
  return value;
}
