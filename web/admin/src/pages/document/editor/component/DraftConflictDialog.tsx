// Shown when a save was refused because the draft changed since the editor
// loaded it. The user's own text stays in the editor (or, for a document
// already left, in the pending save) until they choose: look at the latest
// draft, overwrite it with their own (the overwritten draft is kept as a
// draft snapshot by the backend), or give up their changes. When it shows
// because the user wanted to leave the document, overwriting goes on
// leaving, giving up leaves, and the user may also stay. When the text in the
// editor cannot be read (edit/Wrap readBody) it can be neither shown nor
// saved: the user may stay to repair it, and giving it up keeps the backup.
import VersionDiff from '@/components/VersionDiff';
import { getApiV1NodeDetail } from '@/request/Node';
import { DraftConflict, NodeDraftDetail } from '@/request/nodeDraft';
import { useAppSelector } from '@/store';
import { PendingConflict } from '@/utils/draftSaver';
import { message } from '@ctzhian/ui';
import {
  Box,
  Button,
  CircularProgress,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  Stack,
} from '@mui/material';
import dayjs from 'dayjs';
import { useEffect, useState } from 'react';

/** content: null when the editor cannot turn it into text */
type Mine = { name?: string; content?: string | null; contentType?: string };

interface DraftConflictDialogProps {
  pending: PendingConflict | null;
  /** the editor the refused save came from is still open */
  isOpenDoc: boolean;
  /**
   * for an editor already left: whether the user's version is in the local
   * backup; undefined while it is being written
   */
  kept?: boolean;
  /** the user's version: the content of that editor, or the refused save */
  getMine: () => Mine;
  /** the user looked at this latest draft (an overwrite is based on it) */
  onSeen: (latest: DraftConflict) => void;
  onOverwrite: () => Promise<void>;
  /** keepBackup: the local backup of the user's version stays */
  onDiscard: (keepBackup: boolean) => void | Promise<void>;
  /** writes the local backup of the user's version; false: it failed */
  onBackup: () => Promise<boolean>;
  /** shown because the user wanted to leave the document */
  leaving?: boolean;
  /**
   * stay on the document, the conflict still waiting; offered when leaving,
   * or when the user's version cannot be read
   */
  onStay?: () => void;
}

const DraftConflictDialog = ({
  pending,
  isOpenDoc,
  kept: leftKept,
  getMine,
  onSeen,
  onOverwrite,
  onDiscard,
  onBackup,
  leaving = false,
  onStay,
}: DraftConflictDialogProps) => {
  const { user } = useAppSelector(state => state.config);
  const [latest, setLatest] = useState<NodeDraftDetail | null>(null);
  // as it was in the editor when the latest draft was shown
  const [shown, setShown] = useState<Mine>({});
  // whether the user's version is in the local backup (asked when they are
  // about to give up what cannot be shown to them)
  const [kept, setKept] = useState(false);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [confirmDiscard, setConfirmDiscard] = useState(false);

  const nodeId = pending?.nodeId;
  const currentVersion = pending?.conflict.current_version;
  useEffect(() => {
    // another document, or the draft changed again after the user looked
    // (an overwrite was refused): start again from the summary
    setLatest(prev =>
      prev && prev.id === nodeId && prev.version === currentVersion
        ? prev
        : null,
    );
    setConfirmDiscard(false);
  }, [nodeId, currentVersion]);

  if (!pending) return null;
  const { conflict } = pending;
  const now = getMine();
  // the editor was left: what was refused is all there is, and can be read
  const mine = isOpenDoc ? shown : now;
  // or when the latest draft was shown: there is nothing to compare it with
  const unreadable =
    now.content === null || (!!latest && mine.content === null);
  const byMe = !!user?.id && conflict.editor_id === user.id;
  // no editor_id: who last changed the title or body is not known (never
  // guessed from the last editor of the summary or icon)
  const who = byMe
    ? '你（在其他窗口或标签页）'
    : conflict.editor_id
      ? conflict.editor_account || '其他人'
      : '有人';
  const when = conflict.updated_at
    ? dayjs(conflict.updated_at).format('YYYY-MM-DD HH:mm:ss')
    : '';

  const showLatest = async () => {
    setLoading(true);
    try {
      const res: NodeDraftDetail = await getApiV1NodeDetail({
        id: pending.nodeId,
        kb_id: pending.kbId,
      });
      setShown(getMine());
      setLatest(res);
      if (res.version) {
        // the detail's editor is whoever saved anything last (a summary
        // too), and so is its time: the conflict's editor and time stay true
        // only if nothing changed since
        const same = res.version === conflict.current_version;
        onSeen({
          current_version: res.version,
          editor_id: same ? conflict.editor_id : '',
          editor_account: same ? conflict.editor_account : '',
          updated_at: same ? conflict.updated_at : res.updated_at || '',
        });
      }
    } finally {
      setLoading(false);
    }
  };

  const discard = async () => {
    setBusy(true);
    try {
      if (confirmDiscard) {
        await onDiscard(unreadable && kept);
        return;
      }
      if (unreadable) setKept(await onBackup());
      setConfirmDiscard(true);
    } finally {
      setBusy(false);
    }
  };

  const overwrite = async () => {
    setBusy(true);
    try {
      await onOverwrite();
    } finally {
      setBusy(false);
    }
  };

  const copyMine = async () => {
    const text = [mine.name, mine.content].filter(Boolean).join('\n\n');
    try {
      await navigator.clipboard.writeText(text);
      message.success('已复制你的内容');
    } catch {
      message.error('复制失败，请手动选择内容复制');
    }
  };

  const latestType = latest?.meta?.content_type;
  const mineContent =
    (unreadable ? undefined : mine.content) ?? latest?.content ?? '';

  return (
    <Dialog
      open
      maxWidth={latest ? 'lg' : 'sm'}
      fullWidth
      disableEscapeKeyDown
      // a choice is required: closing would leave the user's text unsaved
      onClose={() => undefined}
    >
      <DialogTitle sx={{ fontSize: 16 }}>
        {leaving
          ? '还不能离开：文档已在别处被修改，你的修改尚未保存'
          : '文档已在别处被修改，你的修改尚未保存'}
      </DialogTitle>
      <DialogContent>
        <Box sx={{ fontSize: 14, lineHeight: 1.8 }}>
          {who}
          {when && ` 于 ${when} `}
          保存了这篇文档，内容和你打开时不一样了。
          {isOpenDoc
            ? '你的修改仍在编辑器中，没有丢失。'
            : leftKept
              ? '你离开前的修改已暂存，没有丢失。'
              : leftKept === undefined
                ? '你离开前的修改还没有保存。'
                : '这里的内容没能暂存在本机，关闭页面就没有了，请现在处理。'}
          <br />
          {unreadable ? (
            <Box component='span' sx={{ color: 'warning.main' }}>
              正文里有编辑器无法转换的内容，你的这份内容暂时取不出来，不能在这里对比、复制或用来覆盖。请先留下继续编辑，撤销或删除最近插入的内容后再保存，那时可以再处理这次冲突。
            </Box>
          ) : (
            '可以先查看最新内容；“用我的内容覆盖”前，被覆盖的版本会存入“草稿记录”，可以恢复。'
          )}
        </Box>
        {loading && (
          <Stack alignItems='center' sx={{ py: 4 }}>
            <CircularProgress size={24} />
          </Stack>
        )}
        {latest && !loading && (
          <Box sx={{ mt: 2 }}>
            {unreadable && confirmDiscard && (
              <Box sx={{ fontSize: 13, mb: 1.5, color: 'error.main' }}>
                放弃的是
                {now.name !== latest.name && `标题「${now.name}」和`}
                上次保存之后对正文的全部修改，包括这里显示不出来的部分。
                {kept
                  ? '本机暂存会保留，重新打开这篇文档时可以恢复，或确认丢弃。'
                  : '本机暂存失败，放弃后无法找回，请先留下处理。'}
              </Box>
            )}
            {mine.name !== undefined && mine.name !== latest.name && (
              <Box sx={{ fontSize: 13, mb: 1.5, color: 'text.secondary' }}>
                标题：最新为「{latest.name}」，你的为「{mine.name}」
              </Box>
            )}
            <Box sx={{ fontSize: 12, color: 'text.tertiary', mb: 1 }}>
              {unreadable
                ? '最新内容（你的这份内容暂时取不出来，没有对比）'
                : (mine.contentType ?? latestType) === 'md'
                  ? '左侧为最新内容，右侧为你的内容'
                  : '对比最新内容：标红删除线为你的内容中没有的部分，标绿为你新增的部分'}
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
                oldContent={unreadable ? undefined : latest.content || ''}
                oldContentType={latestType}
                newContent={mineContent}
                newContentType={mine.contentType ?? latestType}
                oldTitle='最新内容'
                newTitle='我的内容'
              />
            </Box>
          </Box>
        )}
      </DialogContent>
      <DialogActions sx={{ px: 3, pb: 2, gap: 1 }}>
        {!latest ? (
          <Button
            variant='outlined'
            disabled={loading || busy}
            onClick={showLatest}
          >
            查看最新内容
          </Button>
        ) : (
          <>
            {!unreadable && (
              <Button disabled={busy} onClick={copyMine}>
                复制我的内容
              </Button>
            )}
            <Button
              color='error'
              variant={confirmDiscard ? 'contained' : 'outlined'}
              disabled={busy}
              onClick={discard}
            >
              {confirmDiscard
                ? unreadable && kept
                  ? '确认放弃（本机暂存保留）'
                  : '确认放弃（你的修改将丢失）'
                : leaving
                  ? '放弃我的修改并离开'
                  : '放弃我的修改，使用最新内容'}
            </Button>
          </>
        )}
        {onStay && (leaving || unreadable) && (
          <Button variant='outlined' disabled={busy} onClick={onStay}>
            {unreadable ? '先留下继续编辑' : '留下'}
          </Button>
        )}
        <Button
          variant='contained'
          disabled={loading || busy || unreadable}
          onClick={overwrite}
        >
          {leaving ? '用我的内容覆盖并离开' : '用我的内容覆盖'}
        </Button>
      </DialogActions>
    </Dialog>
  );
};

export default DraftConflictDialog;
