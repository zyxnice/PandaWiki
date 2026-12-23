// Texts and lists of the WeCom department sync (backend
// handler/v1/auth_group_sync.go). Kept free of UI imports so it can be unit
// tested.
import type {
  AuthGroupSyncPending,
  AuthGroupSyncResult,
  AuthGroupSyncStatus,
} from '@/request/authGroupSync';
import dayjs from 'dayjs';

/** fields of a member the generated types do not have */
export type SyncedMember = {
  /** the WeCom userid; absent for other logins */
  account?: string;
  /** prepared by the department sync; last_login_time then says nothing */
  never_logged_in?: boolean;
  /** in no synced department (left, disabled, outside the visible range) */
  out_of_sync?: boolean;
  created_at?: string;
  last_login_time?: string;
};

/** "3 天前加入，1 小时前活跃", or that the member never signed in */
export const memberTimeText = (m: SyncedMember) =>
  m.never_logged_in
    ? `${dayjs(m.created_at).fromNow()}添加，从未登录`
    : `${dayjs(m.created_at).fromNow()}加入，${dayjs(m.last_login_time).fromNow()}活跃`;

export const SYNC_STATUS_TEXT: Record<AuthGroupSyncStatus['status'], string> = {
  '': '还没有同步过，下个整点后会自动同步，也可以点“立即同步”',
  queued: '等待开始',
  running: '同步中',
  success: '成功',
  blocked: '未执行',
  failed: '失败',
};

/** a round is running or about to: ask again, do not start another */
export const isSyncBusy = (s?: Pick<AuthGroupSyncStatus, 'status'> | null) =>
  s?.status === 'queued' || s?.status === 'running';

/** "新增部门 2 个，新加入 5 人": what a round changed */
export function syncResultText(r?: AuthGroupSyncResult | null) {
  const parts = [
    ['新增部门', r?.groups_created, '个'],
    ['部门改名', r?.groups_renamed, '个'],
    ['部门调整上级', r?.groups_moved, '个'],
    ['停用部门', r?.groups_disabled, '个'],
    ['恢复部门', r?.groups_restored, '个'],
    ['新加入', r?.members_joined, '人'],
    ['移出', r?.members_left, '人'],
    ['换部门', r?.members_moved, '人'],
  ]
    .filter(([, n]) => !!n)
    .map(([name, n, unit]) => `${name} ${n} ${unit}`);
  return parts.length ? parts.join('，') : '没有变化';
}

/** the lines of the confirmation of a held-back round */
export function syncPendingLines(p: AuthGroupSyncPending) {
  const names = (list: string[] | null | undefined, total: number) => {
    const shown = (list || []).filter(Boolean);
    if (!shown.length) return '';
    return `：${shown.join('、')}${total > shown.length ? ` 等 ${total} 个` : ''}`;
  };
  const lines = [
    `部门：${p.departments_before} 个变为 ${p.departments_after} 个；在职成员：${p.members_before} 人变为 ${p.members_after} 人。`,
  ];
  if (p.removed_departments > 0) {
    lines.push(
      `将停用 ${p.removed_departments} 个部门的用户组${names(p.removed_department_names, p.removed_departments)}。`,
    );
  }
  if (p.removed_members > 0) {
    lines.push(
      `将从所有同步的用户组移出 ${p.removed_members} 人${names(p.removed_member_names, p.removed_members)}。`,
    );
  }
  if (p.granted_nodes > 0) {
    lines.push(
      `有 ${p.granted_nodes} 篇文档或目录授权给了将停用的部门，停用后这些部门的授权不再让任何人看到；授权记录会保留。`,
    );
  }
  return lines;
}

/** a user group as the group lists return it */
export type SyncableGroup = {
  id?: number;
  name?: string;
  path?: string;
  /** department id of a synced group, '' for a manual one */
  sync_id?: string;
  /** a synced group without members whose grants let nobody in */
  disabled?: boolean;
};

export const isSyncedGroup = (g: SyncableGroup) => !!g.sync_id;

export const groupKind = (g: SyncableGroup) =>
  isSyncedGroup(g) ? '企业微信部门' : '自定义用户组';

export const groupLabel = (g: SyncableGroup) =>
  `${g.path || g.name || ''}${g.disabled ? '（已停用）' : ''}`;

/**
 * The groups to choose from: manual ones first, then the departments; a
 * disabled one only while it is selected, so that it can be taken out.
 */
export function groupChoices<T extends SyncableGroup>(
  list: T[],
  selected: T[],
) {
  const kept = new Set((selected || []).map(g => g.id));
  const usable = (list || []).filter(g => !g.disabled || kept.has(g.id));
  return [
    ...usable.filter(g => !isSyncedGroup(g)),
    ...usable.filter(isSyncedGroup),
  ];
}

/** the hint below the chosen groups of a partial level */
export function groupChoiceHint(selected: SyncableGroup[], nobody: string) {
  if (!selected?.length) return `不选用户组表示${nobody}`;
  return selected.every(g => g.disabled)
    ? `所选用户组都已停用，现在${nobody}`
    : '';
}
