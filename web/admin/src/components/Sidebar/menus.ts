import { isFeatureImplemented } from '@/constant/version';
import { ConstsUserKBPermission } from '@/request/types';
import {
  IconNeirongguanli,
  IconTongjifenxi1,
  IconJushou,
  IconGongxian,
  IconPaperFull,
  IconDuihualishi1,
  IconChilun,
  IconLianjiezu1,
} from '@panda-wiki/icons';

export const MENUS = [
  {
    label: '文档',
    value: '/',
    pathname: 'document',
    icon: IconNeirongguanli,
    show: true,
    perms: [
      ConstsUserKBPermission.UserKBPermissionFullControl,
      ConstsUserKBPermission.UserKBPermissionDocManage,
    ],
  },
  {
    label: '统计',
    value: '/stat',
    pathname: 'stat',
    icon: IconTongjifenxi1,
    show: true,
    perms: [
      ConstsUserKBPermission.UserKBPermissionFullControl,
      ConstsUserKBPermission.UserKBPermissionDataOperate,
    ],
  },
  {
    label: '贡献',
    // without it the page has nothing to show
    feature: 'contribute' as const,
    value: '/contribution',
    pathname: 'contribution',
    icon: IconGongxian,
    show: true,
    perms: [
      ConstsUserKBPermission.UserKBPermissionFullControl,
      ConstsUserKBPermission.UserKBPermissionDocManage,
    ],
  },
  {
    label: '问答',
    value: '/conversation',
    pathname: 'conversation',
    icon: IconDuihualishi1,
    show: true,
    perms: [
      ConstsUserKBPermission.UserKBPermissionFullControl,
      ConstsUserKBPermission.UserKBPermissionDataOperate,
    ],
  },
  {
    label: '反馈',
    value: '/feedback',
    pathname: 'feedback',
    icon: IconJushou,
    show: true,
    perms: [
      ConstsUserKBPermission.UserKBPermissionFullControl,
      ConstsUserKBPermission.UserKBPermissionDataOperate,
    ],
  },
  {
    label: '发布',
    value: '/release',
    pathname: 'release',
    icon: IconPaperFull,
    show: true,
    perms: [
      ConstsUserKBPermission.UserKBPermissionFullControl,
      ConstsUserKBPermission.UserKBPermissionDocManage,
    ],
  },
  {
    // external share links (docs/adr/ADR-0002-external-share-links.md)
    label: '分享',
    value: '/external-share',
    pathname: 'external-share',
    icon: IconLianjiezu1,
    show: true,
    perms: [
      ConstsUserKBPermission.UserKBPermissionFullControl,
      ConstsUserKBPermission.UserKBPermissionDocManage,
    ],
  },
  {
    label: '设置',
    value: '/setting',
    pathname: 'application-setting',
    icon: IconChilun,
    show: true,
    perms: [ConstsUserKBPermission.UserKBPermissionFullControl],
  },
];

/**
 * pages of the account rather than of the current knowledge base, linked
 * from the personal area at the bottom of the sidebar: open whatever the
 * permission on the current knowledge base (each page shows only what the
 * account may see). feature: the entry is shown only once the feature is in
 * IMPLEMENTED_FEATURES; the page itself can always be opened.
 */
export const PERSONAL_PAGES = [
  { label: '我的 MCP 密钥', value: '/mcp-keys', feature: 'mcpToken' as const },
];

/**
 * the personal pages shown in the sidebar: implemented ones, and the MCP
 * token page only while the backend's MCP service is on (mcpEnabled: GET
 * /api/v1/mcp_token/service; false until known)
 */
export const shownPersonalPages = (mcpEnabled: boolean) =>
  PERSONAL_PAGES.filter(
    it =>
      isFeatureImplemented(it.feature) &&
      (it.feature !== 'mcpToken' || mcpEnabled),
  );

export const isPersonalPath = (pathname: string) =>
  PERSONAL_PAGES.some(it => pathname.startsWith(it.value));

// isMenuPath: pathname belongs to menu (the document menu is exactly "/")
export const isMenuPath = (menu: (typeof MENUS)[number], pathname: string) =>
  menu.value === '/' ? pathname === '/' : pathname.startsWith(menu.value);

/**
 * isMenuShown: whether a member with perm on the current knowledge base has
 * the menu. One with a feature waits until that is in IMPLEMENTED_FEATURES.
 */
export const isMenuShown = (menu: (typeof MENUS)[number], perm?: string) =>
  (!menu.feature || isFeatureImplemented(menu.feature)) &&
  !!perm &&
  menu.perms.includes(perm as never);

/**
 * pathAllowedFor: whether a member with perm on the current knowledge base
 * may open pathname. Pages outside the menus (none in this layout) are not
 * restricted here.
 */
export const pathAllowedFor = (pathname: string, perm?: string) => {
  const menu = MENUS.find(it => isMenuPath(it, pathname));
  return !menu || isMenuShown(menu, perm);
};
