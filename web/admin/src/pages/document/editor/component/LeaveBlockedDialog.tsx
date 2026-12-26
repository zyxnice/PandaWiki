// Shown when the user wanted to leave the document (another document,
// section, page) but its unsaved changes could not be saved: the page stays
// with the user's text until they choose to retry, stay, or give up the
// changes and leave (utils/draftLeave).
import { BACKUP_FAILURE_TEXT, BackupFailure } from '@/utils/draftBackup';
import { LeaveBlock } from '@/utils/draftLeave';
import {
  Box,
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
} from '@mui/material';
import { useEffect, useState } from 'react';

interface LeaveBlockedDialogProps {
  block: LeaveBlock | null;
  /** state of the local backup of the document's unsaved changes */
  backup: 'none' | 'saved' | 'failed';
  backupFailure: BackupFailure | null;
  onRetry: () => Promise<void>;
  onStay: () => void;
  onDiscard: () => Promise<void>;
}

const REASON: Record<string, string> = {
  unavailable: '无法连接服务器（网络已断开或服务暂时不可用）',
  timeout: '服务器长时间没有响应（30 秒内没有任何进展）',
  error: '服务器没有接受这次保存',
  unreadable:
    '正文里有编辑器无法转换的内容（可以留下，撤销或删除最近插入的内容后再保存）',
};

const LeaveBlockedDialog = ({
  block,
  backup,
  backupFailure,
  onRetry,
  onStay,
  onDiscard,
}: LeaveBlockedDialogProps) => {
  const [busy, setBusy] = useState(false);
  const [confirmDiscard, setConfirmDiscard] = useState(false);
  useEffect(() => {
    setConfirmDiscard(false);
  }, [block]);

  if (!block || block.kind !== 'failed') return null;
  const run = async (action: () => Promise<void>) => {
    setBusy(true);
    try {
      await action();
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog
      open
      maxWidth='sm'
      fullWidth
      onClose={() => {
        if (!busy) onStay();
      }}
    >
      <DialogTitle sx={{ fontSize: 16 }}>
        保存失败，还没有离开这篇文档
      </DialogTitle>
      <DialogContent>
        <Box sx={{ fontSize: 14, lineHeight: 1.8 }}>
          {REASON[block.failure] || REASON.error}
          ，你的修改没有保存到服务器，仍在编辑器中。
          <br />
          {backup === 'saved' &&
            '修改已暂存在本机浏览器，重新打开这篇文档时可以恢复。'}
          {backup === 'failed' && (
            <Box component='span' sx={{ color: 'error.main' }}>
              本机暂存也失败了（
              {BACKUP_FAILURE_TEXT[backupFailure || 'error']}
              ），离开后修改将无法找回，请先复制你的内容。
            </Box>
          )}
        </Box>
      </DialogContent>
      <DialogActions sx={{ px: 3, pb: 2, gap: 1 }}>
        <Button
          color='error'
          variant={confirmDiscard ? 'contained' : 'text'}
          disabled={busy}
          onClick={() => {
            if (!confirmDiscard) {
              setConfirmDiscard(true);
              return;
            }
            run(onDiscard);
          }}
        >
          {confirmDiscard ? '确认放弃（修改将丢失）' : '放弃修改并离开'}
        </Button>
        <Button variant='outlined' disabled={busy} onClick={onStay}>
          留下
        </Button>
        <Button
          variant='contained'
          disabled={busy}
          onClick={() => run(onRetry)}
        >
          {busy ? '保存中…' : '重试'}
        </Button>
      </DialogActions>
    </Dialog>
  );
};

export default LeaveBlockedDialog;
