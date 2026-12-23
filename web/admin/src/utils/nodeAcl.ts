// Document and folder permissions (backend handler/v1/node.go): the
// confirmation of a change that lets more people in, and the warnings of
// the permission dialog. Kept free of UI imports so it can be unit tested.
import type { FileAccess } from '../request/fileAccess';
import { BOT_MEMBER_WARNING, BOT_SOURCE_TYPES } from './authGroup';

export type PermLevel = 'open' | 'partial' | 'closed';

/** business code of a refused change that would widen access */
export const NODE_ACL_WIDEN_CODE = 40010;

export type NodeACLImpact = {
  /** documents and folders whose permissions change */
  changed: number;
  /** of those, the ones more people may then see, open or ask about */
  widened: number;
  /** names of up to 5 of them */
  widened_names?: string[];
  /**
   * summary of exactly these widened documents and their permissions; sent
   * back as confirm_widen. When the impact changed meanwhile (say someone
   * added a document), the backend refuses it with the new impact.
   */
  token?: string;
};

export type WidenRefusal = {
  code: typeof NODE_ACL_WIDEN_CODE;
  data: NodeACLImpact;
};

export const isWidenRefusal = (err: unknown): err is WidenRefusal =>
  !!err &&
  typeof err === 'object' &&
  (err as { code?: unknown }).code === NODE_ACL_WIDEN_CODE &&
  !!(err as { data?: unknown }).data;

/** text of the confirmation of a widening change */
export function widenConfirmText(impact: NodeACLImpact) {
  const names = (impact.widened_names || []).filter(Boolean);
  const sample = names.length
    ? `（${names.map(n => `“${n}”`).join('、')}${impact.widened > names.length ? ' 等' : ''}）`
    : '';
  return `这次操作会让 ${impact.widened} 个文档或文件夹${sample}能被更多人看到、访问或问答。确认继续吗？`;
}

/** text of the confirmation of a copy that would let more people in */
export function copyWidenConfirmText(impact: NodeACLImpact) {
  const name = (impact.widened_names || []).filter(Boolean)[0];
  return `副本会使用所在文件夹的权限，比原文档${name ? `“${name}”` : ''}能被更多人看到、访问或问答。确认创建吗？`;
}

/** how many times a confirmed change refused again (impact changed) is asked about */
const MAX_WIDEN_ASKS = 3;

export const WIDEN_UNSTABLE_TEXT = '范围一直在变化，请刷新后重试';

/**
 * The impact of a widening change kept changing between the question and
 * the confirmation (MAX_WIDEN_ASKS times): nothing was written.
 */
export class WidenUnstableError extends Error {
  constructor() {
    super(WIDEN_UNSTABLE_TEXT);
    this.name = 'WidenUnstableError';
  }
}

/**
 * Runs a permission change, a move or a copy; when the backend answers that
 * it widens access, asks (ask) with the impact and runs it again with its
 * token. If the impact changed in between, the backend refuses again with
 * the new one, which is asked about again; after MAX_WIDEN_ASKS such
 * rounds it gives up with WidenUnstableError. done is false when the user
 * declined (nothing was written).
 */
export async function withWidenConfirm<T>(
  run: (confirmWiden?: string) => Promise<T>,
  ask: (impact: NodeACLImpact) => Promise<boolean>,
): Promise<{ done: boolean; value?: T }> {
  let token: string | undefined;
  for (let asks = 0; ; asks++) {
    try {
      return { done: true, value: await run(token) };
    } catch (err) {
      if (!isWidenRefusal(err)) throw err;
      if (asks >= MAX_WIDEN_ASKS) throw new WidenUnstableError();
      if (!(await ask(err.data))) return { done: false };
      token = err.data.token;
    }
  }
}

/**
 * What a restricted document means for its pictures and attachments, by the
 * attachment access setting of the knowledge base; while it is not known
 * the text for off (the default) is shown. Where files do not pass through
 * the API nothing is refused, whatever mode was stored before.
 */
export const attachmentWarning = (
  access?: Pick<FileAccess, 'mode' | 'supported'>,
): string => {
  if (access && !access.supported) {
    return '附件链接仍可直接打开：当前部署不支持附件访问控制，拿到链接的人不登录也能打开图片和附件。';
  }
  switch (access?.mode) {
    case 'enforce':
      return '图片和附件跟随文档：不能访问这篇文档的人，拿到链接也打不开（同一个文件还用在其他能访问的文档里时除外）。';
    case 'observe':
      return '附件链接仍可直接打开：附件访问控制处于观察模式，只统计、不拦截，拿到链接的人不登录也能打开图片和附件。';
    default:
      return '附件链接仍可直接打开：没有开启附件访问控制，拿到链接的人不登录也能打开图片和附件。可在“设置 - 安全设置”里开启。';
  }
};

/** shown when the answerable setting is not open (backend ChatUsecase.Search) */
export const SEARCH_NOTE =
  '前台搜索只在可被问答的内容里找：可被问答是“完全禁止”时谁都搜不到；是“部分开放”时只有选中的用户组能搜到，并且他们还要能访问这篇文档。';

export const ANSWER_WIDER_WARNING =
  '内容可能出现在答案里：可被问答的范围比可被访问的大，不能访问这篇文档的人提问时，AI 仍可能用它的内容回答（不显示出处）。';

export type LevelWithGroups = { level?: PermLevel | null; groups?: number[] };

/** true when any of the levels is not open */
export const isRestricted = (levels: (PermLevel | null | undefined)[]) =>
  levels.some(l => !!l && l !== 'open');

/**
 * true when the answerable setting lets in someone the visitable one does
 * not (checked on the selected groups, without their sub-groups).
 */
export function answerWider(
  visitable: LevelWithGroups,
  answerable: LevelWithGroups,
) {
  const rank = (l?: PermLevel | null) =>
    l === 'open' ? 2 : l === 'partial' ? 1 : 0;
  const v = rank(visitable.level);
  const a = rank(answerable.level);
  if (a !== v) return a > v;
  if (a !== 1) return false;
  const allowed = new Set(visitable.groups || []);
  return (answerable.groups || []).some(g => !allowed.has(g));
}

/**
 * The bot warning for groups granted the answerable permission: the bots
 * in them (and in their sub-groups) answer whoever uses them. Empty when
 * none of the groups contains a bot.
 */
export function botGroupsWarning(
  groups: { name?: string; path?: string; bots?: string[] }[],
) {
  const withBots = (groups || []).filter(g => (g.bots || []).length > 0);
  if (!withBots.length) return '';
  const parts = withBots.map(g => {
    const bots = (g.bots || []).map(b => BOT_SOURCE_TYPES[b] || b).join('、');
    return `“${g.path || g.name}”包含${bots}`;
  });
  return `${parts.join('；')}。${BOT_MEMBER_WARNING}`;
}

/** a permission change as the dialog sends it (request/nodeAcl NodePermissionEdit) */
export type PermissionEditBody = {
  inherit?: boolean;
  permissions?: {
    visible?: PermLevel | string | null;
    visitable?: PermLevel | string | null;
    answerable?: PermLevel | string | null;
  };
  visible_groups?: number[];
  visitable_groups?: number[];
  answerable_groups?: number[];
  apply_to_children?: boolean;
};

/**
 * What a permission change sets, as a comparable string: the groups count
 * only for a partial level and in no particular order. The permission
 * dialog sends no change when it equals the loaded permissions (say only
 * the name was edited).
 */
export function permissionEditKey(body: PermissionEditBody) {
  if (body.inherit) {
    return JSON.stringify({ inherit: true, all: !!body.apply_to_children });
  }
  const p = body.permissions || {};
  const part = (level: unknown, groups?: number[]) =>
    level === 'partial'
      ? { level, groups: [...(groups || [])].sort((a, b) => a - b) }
      : { level: level || null };
  return JSON.stringify({
    visible: part(p.visible, body.visible_groups),
    visitable: part(p.visitable, body.visitable_groups),
    answerable: part(p.answerable, body.answerable_groups),
    all: !!body.apply_to_children,
  });
}

/**
 * The folders whose permissions the given documents and folders get when
 * they all switch to inheriting: the parent of each, or, when the parent
 * is one of them too (and so inherits as well), the first ancestor that is
 * not. '' is the top level (open). In the order first met.
 */
export function inheritSources(items: { id?: string; parent_id?: string }[]) {
  const parentOf = new Map<string, string>();
  for (const item of items) {
    if (item.id) parentOf.set(item.id, item.parent_id || '');
  }
  const sources: string[] = [];
  for (const item of items) {
    let parent = item.parent_id || '';
    const seen = new Set<string>();
    while (parent && parentOf.has(parent) && !seen.has(parent)) {
      seen.add(parent);
      parent = parentOf.get(parent) || '';
    }
    if (!sources.includes(parent)) sources.push(parent);
  }
  return sources;
}

const LEVEL_NAMES: Record<string, string> = {
  open: '完全开放',
  partial: '部分开放',
  closed: '完全禁止',
};

type GroupName = { name?: string };

/** what a partial level without a user group means, by its group list */
export const NO_GROUP_TEXT = {
  visible_groups: '谁都不能看到',
  visitable_groups: '谁都不能打开',
  answerable_groups: '谁都不能问答',
} as const;

/** the permissions of a document or folder (GET /api/v1/node/permission) */
export type PermissionSummary = {
  permissions?: PermissionEditBody['permissions'];
  visible_groups?: GroupName[];
  visitable_groups?: GroupName[];
  answerable_groups?: GroupName[];
};

/**
 * "导航内可见 部分开放（研发、市场），可被访问 …，可被问答 …": the permissions
 * a document gets, with the groups of the partial levels. The top level
 * (no folder) is open.
 */
export function permissionSummaryText(perm?: PermissionSummary | null) {
  const p = perm ? perm.permissions || {} : {};
  const level = (l: unknown, field: keyof typeof NO_GROUP_TEXT) => {
    const text = perm ? LEVEL_NAMES[String(l || '')] || '完全禁止' : '完全开放';
    if (!perm || l !== 'partial') return text;
    const names = (perm[field] || []).map(g => g.name).filter(Boolean);
    return `${text}（${names.length ? names.join('、') : `未选用户组，${NO_GROUP_TEXT[field]}`}）`;
  };
  return `导航内可见 ${level(p.visible, 'visible_groups')}，可被访问 ${level(
    p.visitable,
    'visitable_groups',
  )}，可被问答 ${level(p.answerable, 'answerable_groups')}`;
}

/** true when the permissions (null: the top level, open) are not all open */
export const summaryRestricted = (perm?: PermissionSummary | null) =>
  !!perm &&
  [
    perm.permissions?.visible,
    perm.permissions?.visitable,
    perm.permissions?.answerable,
  ].some(l => l !== 'open');
