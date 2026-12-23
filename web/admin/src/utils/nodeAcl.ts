// Document and folder permissions (backend handler/v1/node.go): the
// confirmation of a change that lets more people in, and the warnings of
// the permission dialog. Kept free of UI imports so it can be unit tested.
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

/**
 * Runs a permission change or a move; when the backend answers that it
 * widens access, asks (ask) and runs it again confirmed. done is false when
 * the user declined (nothing was written).
 */
export async function withWidenConfirm<T>(
  run: (confirmWiden: boolean) => Promise<T>,
  ask: (impact: NodeACLImpact) => Promise<boolean>,
): Promise<{ done: boolean; value?: T }> {
  try {
    return { done: true, value: await run(false) };
  } catch (err) {
    if (!isWidenRefusal(err)) throw err;
    if (!(await ask(err.data))) return { done: false };
    return { done: true, value: await run(true) };
  }
}

export const ATTACHMENT_WARNING =
  '附件链接仍可直接打开：目前图片和附件还没有权限控制，拿到链接的人不登录也能打开。';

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
