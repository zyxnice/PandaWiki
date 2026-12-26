import { getApiV1NodeDetail } from '@/request/Node';
import { NodeDraftDetail } from '@/request/nodeDraft';
import { V1NodeDetailResp } from '@/request/types';
import { useAppSelector } from '@/store';
import { DraftBackup } from '@/utils/draftBackup';
import { newEditId } from '@/utils/draftSaver';
import SourceFallback from '@/components/SourceFallback';
import { Box } from '@mui/material';
import { useEffect, useRef, useState } from 'react';
import { Link, useOutletContext, useParams } from 'react-router-dom';
import { WrapContext } from '..';
import DraftBackupDialog from '../component/DraftBackupDialog';
import LoadingEditorWrap from './Loading';
import EditorWrap from './Wrap';

// the editor never mounted: nothing is saved. Its history and draft links
// are in the editor's header, so they are offered here
const openFailedNotice = (id: string, restored: boolean) => (
  <>
    {restored
      ? '恢复的内容含有编辑器无法识别的部分，暂时不能在这里编辑。下面是恢复的内容，没有保存，仍留在本机，原内容不会被改动。'
      : '这篇文档含有编辑器无法识别的内容，暂时不能在这里编辑。下面是原文，不会自动保存，原内容不会被改动。'}
    需要找回之前的内容时，可以在
    <Link to={`/doc/editor/history/${id}`}>历史版本</Link>或
    <Link to={`/doc/editor/drafts/${id}`}>草稿记录</Link>里查看。
  </>
);
// the editor was open and failed later: leaving it saved what was changed,
// as leaving the page does (utils/draftSession leave)
const FAILED_LATER_NOTICE =
  '编辑器出错，已停止编辑。出错前的修改会像离开页面时一样保存为草稿，保存不成功的留在本机，下次打开这篇文档时可以恢复。下面是打开时的原文，不含这次的修改，刷新页面后可以继续编辑。';
// a restored backup counts as unsaved from the start: leaving saves it even
// when nothing was edited
const RESTORED_FAILED_NOTICE =
  '编辑器出错，已停止编辑。恢复的内容和出错前的修改会像离开页面时一样保存为草稿，保存不成功的留在本机，下次打开这篇文档时可以恢复。下面是恢复时的内容，不含之后的修改。';

const Edit = () => {
  const { id = '' } = useParams();
  const { kb_id = '', user } = useAppSelector(state => state.config);
  const userId = user?.id || '';
  const {
    setNodeDetail,
    draftSaver,
    draftBackup,
    onDraftLeft,
    onDraftRestored,
    pageRef,
  } = useOutletContext<WrapContext>();
  const [loading, setLoading] = useState(false);
  const [detail, setDetail] = useState<V1NodeDetailResp | null>(null);
  // unsaved changes of this user kept in this browser, waiting for the
  // user's choice (the editor is not shown until then)
  const [pendingBackup, setPendingBackup] = useState<{
    backup: DraftBackup;
    server: NodeDraftDetail;
  } | null>(null);
  // the editor holds the restored backup; this is the server's draft
  const [restoredFrom, setRestoredFrom] = useState<{
    name: string;
    content: string;
    /** the body to restore when it is not text (utils/draftBackup) */
    doc?: string;
    /** who wrote the restored backup: the editor may remove it once saved */
    writer?: string;
  } | null>(null);
  // one editor and one edit per load: the editor takes its content when it is
  // created, so a reload must create a new one (the loading state alone does
  // not always unmount it: React may render both state changes at once)
  const [editId, setEditId] = useState('');
  const loads = useRef(0);

  /** opens the editor; its saves are checked against this version */
  const openEditor = (shown: NodeDraftDetail, version?: string) => {
    const next = newEditId();
    draftSaver.setVersion(next, version);
    setPendingBackup(null);
    setDetail(shown);
    setNodeDetail(shown);
    setEditId(next);
  };

  const getDetail = async () => {
    const load = ++loads.current;
    setLoading(true);
    // a save of this document still running (e.g. from just before the
    // user switched away and back) must finish first, or the editor would
    // load the draft without it
    await draftSaver.flush(id);
    getApiV1NodeDetail({
      id,
      kb_id,
    })
      .then(async (res: NodeDraftDetail) => {
        setRestoredFrom(null);
        const backup = await draftBackup
          .read({ userId, kbId: kb_id, nodeId: id })
          .catch(() => null);
        if (load !== loads.current) return; // loaded once more meanwhile
        if (backup) {
          if (
            backup.doc === undefined &&
            backup.name === (res.name || '') &&
            backup.content === (res.content || '')
          ) {
            // it was saved after all
            draftBackup
              .remove({ userId, kbId: kb_id, nodeId: id })
              .catch(() => undefined);
          } else {
            setPendingBackup({ backup, server: res });
            setDetail(null);
            return;
          }
        }
        openEditor(res, res.version);
        setTimeout(() => {
          window.scrollTo({ top: 0, behavior: 'smooth' });
        }, 0);
      })
      .finally(() => {
        setLoading(false);
      });
  };

  // the user is needed to find their backup
  useEffect(() => {
    if (id && kb_id && userId) {
      getDetail();
    }
  }, [id, kb_id, userId]);

  const restoreBackup = () => {
    if (!pendingBackup) return;
    const { backup, server } = pendingBackup;
    if (backup.writer) onDraftRestored(backup.writer);
    setRestoredFrom({
      name: server.name || '',
      content: server.content || '',
      doc: backup.doc,
      writer: backup.writer,
    });
    // saved on the version the changes were made on: if the draft changed
    // since, the save is refused and the conflict dialog compares them
    openEditor(
      { ...server, name: backup.name, content: backup.content },
      backup.baseVersion || server.version,
    );
  };

  const discardBackup = () => {
    if (!pendingBackup) return;
    const { backup, server } = pendingBackup;
    // a refused save of it may still be asked about
    if (backup.writer) onDraftLeft(backup.writer, Promise.resolve(false));
    draftBackup
      .remove({ userId, kbId: kb_id, nodeId: id })
      .catch(() => undefined);
    openEditor(server, server.version);
  };

  useEffect(() => {
    const page = { id, reload: getDetail };
    pageRef.current = page;
    return () => {
      if (pageRef.current === page) pageRef.current = null;
    };
  });

  return (
    <Box
      sx={{
        position: 'relative',
        flexGrow: 1,
        /* Give a remote user a caret */
        '& .collaboration-carets__caret': {
          borderLeft: '1px solid #fff',
          borderRight: '1px solid #fff',
          marginLeft: '-1px',
          marginRight: '-1px',
          pointerEvents: 'none',
          position: 'relative',
          wordBreak: 'normal',
        },
        /* Render the username above the caret */
        '& .collaboration-carets__label': {
          borderRadius: '0 3px 3px 3px',
          color: '#fff',
          fontSize: '12px',
          fontStyle: 'normal',
          fontWeight: '600',
          left: '-1px',
          lineHeight: 'normal',
          padding: '0.1rem 0.3rem',
          position: 'absolute',
          top: '1.4em',
          userSelect: 'none',
          whiteSpace: 'nowrap',
        },
      }}
    >
      {loading || pendingBackup ? (
        <LoadingEditorWrap />
      ) : (
        detail && (
          // the editor could not open the document: its text instead of an
          // empty page. The editor never mounted, so nothing is saved.
          <SourceFallback
            key={editId}
            source={restoredFrom?.doc ?? detail.content ?? ''}
            notice={openFailedNotice(id, !!restoredFrom)}
            laterNotice={
              restoredFrom ? RESTORED_FAILED_NOTICE : FAILED_LATER_NOTICE
            }
            shownAfter={restoredFrom ? 0 : undefined}
            sx={{ px: 10, py: 4 }}
          >
            <EditorWrap
              detail={detail}
              editId={editId}
              onReload={getDetail}
              restoredFrom={restoredFrom}
            />
          </SourceFallback>
        )
      )}
      {pendingBackup && !loading && (
        <DraftBackupDialog
          backup={pendingBackup.backup}
          server={pendingBackup.server}
          onRestore={restoreBackup}
          onDiscard={discardBackup}
        />
      )}
    </Box>
  );
};

export default Edit;
