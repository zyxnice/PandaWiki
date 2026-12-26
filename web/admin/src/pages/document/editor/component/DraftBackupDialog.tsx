// Shown when a document is opened and this browser keeps changes of the
// current user that were never saved (utils/draftBackup): after a failed
// save, an expired login, a closed or crashed browser. Nothing is applied by
// itself: the user compares, then restores them into the editor (still
// unsaved, saved with the usual version check) or gives them up.
import VersionDiff from '@/components/VersionDiff';
import { NodeDraftDetail } from '@/request/nodeDraft';
import { DraftBackup } from '@/utils/draftBackup';
import {
  Box,
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
} from '@mui/material';
import dayjs from 'dayjs';
import { useState } from 'react';

interface DraftBackupDialogProps {
  backup: DraftBackup;
  /** the draft on the server now */
  server: NodeDraftDetail;
  onRestore: () => void;
  onDiscard: () => void;
}

const DraftBackupDialog = ({
  backup,
  server,
  onRestore,
  onDiscard,
}: DraftBackupDialogProps) => {
  const [compare, setCompare] = useState(false);
  const [confirmDiscard, setConfirmDiscard] = useState(false);
  const changedSince =
    !!backup.baseVersion &&
    !!server.version &&
    backup.baseVersion !== server.version;
  const contentType = server.meta?.content_type || backup.contentType;

  return (
    <Dialog
      open
      maxWidth={compare ? 'lg' : 'sm'}
      fullWidth
      disableEscapeKeyDown
      // a choice is required: opening the editor without one would replace
      // the backup with the next change
      onClose={() => undefined}
    >
      <DialogTitle sx={{ fontSize: 16 }}>发现未保存的内容</DialogTitle>
      <DialogContent>
        <Box sx={{ fontSize: 14, lineHeight: 1.8 }}>
          这篇文档有你在本机浏览器中于{' '}
          {dayjs(backup.updatedAt).format('YYYY-MM-DD HH:mm:ss')}{' '}
          暂存、但没有保存到服务器的修改。
          {changedSince && (
            <Box component='span' sx={{ color: 'warning.main' }}>
              {' '}
              此后服务器上的草稿已被
              {server.editor_account ? ` ${server.editor_account} ` : ''}
              修改，恢复后保存时会先让你对比确认，不会直接覆盖。
            </Box>
          )}
          <br />
          “恢复”会把这些修改放回编辑器（仍需保存）；“丢弃”后无法找回。
          {backup.doc !== undefined && (
            <>
              <br />
              其中有编辑器无法转换的内容，不能在这里对比；恢复后如果还不能保存，请先删除那部分内容。
            </>
          )}
        </Box>
        {compare && (
          <Box sx={{ mt: 2 }}>
            {backup.name !== (server.name || '') && (
              <Box sx={{ fontSize: 13, mb: 1.5, color: 'text.secondary' }}>
                标题：服务器为「{server.name}」，本机暂存为「{backup.name}」
              </Box>
            )}
            <Box sx={{ fontSize: 12, color: 'text.tertiary', mb: 1 }}>
              {contentType === 'md'
                ? '左侧为服务器上的草稿，右侧为本机暂存的内容'
                : '对比服务器上的草稿：标红删除线为暂存内容中没有的部分，标绿为暂存内容新增的部分'}
            </Box>
            <Box
              sx={{
                maxHeight: '55vh',
                overflow: 'auto',
                border: '1px solid',
                borderColor: 'divider',
                borderRadius: 1,
                p: 1,
              }}
            >
              <VersionDiff
                oldContent={server.content || ''}
                oldContentType={contentType}
                newContent={backup.content}
                newContentType={contentType}
                oldTitle='服务器上的草稿'
                newTitle='本机暂存'
              />
            </Box>
          </Box>
        )}
      </DialogContent>
      <DialogActions sx={{ px: 3, pb: 2, gap: 1 }}>
        {!compare && backup.doc === undefined && (
          <Button variant='outlined' onClick={() => setCompare(true)}>
            对比
          </Button>
        )}
        <Button
          color='error'
          variant={confirmDiscard ? 'contained' : 'text'}
          onClick={() => {
            if (!confirmDiscard) {
              setConfirmDiscard(true);
              return;
            }
            onDiscard();
          }}
        >
          {confirmDiscard ? '确认丢弃（无法找回）' : '丢弃'}
        </Button>
        <Button variant='contained' onClick={onRestore}>
          恢复
        </Button>
      </DialogActions>
    </Dialog>
  );
};

export default DraftBackupDialog;
