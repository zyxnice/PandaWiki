// Texts of the attachment access setting (backend domain/file_access.go).
// Kept free of UI imports so it can be unit tested.
import type {
  FileAccess,
  FileAccessMode,
  FileDenyReason,
} from '../request/fileAccess';

export const FILE_ACCESS_MODES: {
  value: FileAccessMode;
  label: string;
  note: string;
}[] = [
  {
    value: 'off',
    label: '关闭',
    note: '拿到图片或附件链接的人都能打开，不检查权限。',
  },
  {
    value: 'observe',
    label: '观察',
    note: '照常放行，只统计开启强制后会被拦截的次数和原因，不记录具体链接。建议先观察几天再切到强制。',
  },
  {
    value: 'enforce',
    label: '强制',
    note: '只有能访问引用文档的人才能打开其中的图片和附件；只用在草稿或旧版本里的，只有能管理文档的后台成员能打开。',
  },
];

const REASONS: Record<FileDenyReason, string> = {
  signed_out: '访客没有登录',
  no_permission: '访客没有这些文档的访问权限',
  unpublished: '没有已发布的文档在用（只在草稿、旧版本里，或已经删除）',
  other_kb: '文件属于其他知识库',
  unregistered: '文件没有登记，不属于任何知识库',
  no_site: '不是通过知识库站点打开的',
};

export const fileDenyReasonText = (reason: string) =>
  REASONS[reason as FileDenyReason] || '其他原因';

const PHASES: Record<string, string> = {
  draft: '文档草稿',
  release: '已发布的文档',
  snapshot: '草稿的历史记录',
  site: '站点设置',
  comment: '评论',
  question: '提问',
};

/** The registration of older content, '' once it is done. */
export const backfillText = (backfill: FileAccess['backfill']): string => {
  if (backfill.done) return '';
  const phase = PHASES[backfill.phase];
  if (!phase)
    return '历史内容里的图片和附件正在等待登记，完成后才能切换到强制。';
  return `正在登记历史内容里的图片和附件：${phase}，已读取 ${backfill.scanned} 条。完成后才能切换到强制。`;
};

/** Whether the mode can be chosen now; switching back is always possible. */
export const canChooseFileMode = (
  mode: FileAccessMode,
  access: Pick<FileAccess, 'mode' | 'supported' | 'backfill'>,
): boolean => {
  if (mode === 'off' || mode === access.mode) return true;
  if (!access.supported) return false;
  return mode !== 'enforce' || access.backfill.done;
};
