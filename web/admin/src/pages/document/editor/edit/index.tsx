import { getApiV1NodeDetail } from '@/request/Node';
import { NodeDraftDetail } from '@/request/nodeDraft';
import { V1NodeDetailResp } from '@/request/types';
import { useAppSelector } from '@/store';
import { DraftBackup } from '@/utils/draftBackup';
import { newEditId } from '@/utils/draftSaver';
import SourceFallback from '@/components/SourceFallback';
import { Box } from '@mui/material';
import { useCallback, useEffect, useState } from 'react';
import {
  Link,
  useLocation,
  useOutletContext,
  useParams,
} from 'react-router-dom';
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

/** the server's draft, when the editor holds the restored backup instead */
type Restored = {
  name: string;
  content: string;
  /** the body to restore when it is not text (utils/draftBackup) */
  doc?: string;
  /** who wrote the restored backup: the editor may remove it once saved */
  writer?: string;
};
/** one time a document is loaded (wanted: which one, '' when not known yet) */
type Load = { wanted: string };
/** what came of that load: exactly one of these is shown */
type Loaded = { load: Load } & (
  | { status: 'failed' }
  // unsaved changes of this user kept in this browser, waiting for the
  // user's choice (the editor is not shown until then)
  | { status: 'ask'; backup: DraftBackup; server: NodeDraftDetail }
  // one editor and one edit per load: the editor takes its content when it is
  // created, so a reload creates a new one
  | {
      status: 'open';
      editId: string;
      detail: V1NodeDetailResp;
      restoredFrom: Restored | null;
    }
);
type Asked = Extract<Loaded, { status: 'ask' }>;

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
  // What was loaded is shown only for the load it came from: from the moment
  // another document is asked for the one before is not on the page any more,
  // however long the next one takes and whether it comes at all. Each load is
  // an object of its own, so coming back to a document is another one as well
  const wanted = id && kb_id && userId ? `${kb_id}/${userId}/${id}` : '';
  const [load, setLoad] = useState<Load>({ wanted });
  if (load.wanted !== wanted) setLoad({ wanted }); // before anything is shown
  const reload = useCallback(() => setLoad(now => ({ ...now })), []);
  const [loaded, setLoaded] = useState<Loaded | null>(null);
  const page = loaded?.load === load ? loaded : null;

  /** opens the editor; its saves are checked against this version */
  const openEditor = (
    shown: NodeDraftDetail,
    version?: string,
    restoredFrom: Restored | null = null,
  ) => {
    const editId = newEditId();
    draftSaver.setVersion(editId, version);
    setNodeDetail(shown);
    setLoaded({ load, status: 'open', editId, detail: shown, restoredFrom });
  };

  // runs when the editor before is gone: its last save is in the queue
  useEffect(() => {
    if (!load.wanted) return;
    let current = true;
    const run = async () => {
      // a save of this document still running (e.g. from just before the
      // user switched away and back) must finish first, or the editor would
      // load the draft without it
      await draftSaver.flush(id);
      if (!current) return;
      const server: NodeDraftDetail = await getApiV1NodeDetail({ id, kb_id });
      const key = { userId, kbId: kb_id, nodeId: id };
      const backup = await draftBackup.read(key).catch(() => null);
      if (!current) return;
      if (
        backup &&
        (backup.doc !== undefined ||
          backup.name !== (server.name || '') ||
          backup.content !== (server.content || ''))
      ) {
        setLoaded({ load, status: 'ask', backup, server });
        return;
      }
      // it was saved after all
      if (backup) draftBackup.remove(key).catch(() => undefined);
      openEditor(server, server.version);
      setTimeout(() => {
        window.scrollTo({ top: 0, behavior: 'smooth' });
      }, 0);
    };
    run().catch(error => {
      // the request has told why
      console.error('the document could not be loaded', error);
      if (current) setLoaded({ load, status: 'failed' });
    });
    return () => {
      current = false;
    };
    // all it uses is the same as long as this load is
  }, [load]);

  // The document that is open was chosen once more, and its changes were given
  // up to get there: that edit has ended, so another one begins
  const { key: visit } = useLocation();
  useEffect(() => {
    if (page?.status === 'open' && !draftSaver.isOpen(page.editId)) reload();
    // only when something was navigated to
  }, [visit]);

  const restoreBackup = ({ backup, server }: Asked) => {
    if (backup.writer) onDraftRestored(backup.writer);
    // saved on the version the changes were made on: if the draft changed
    // since, the save is refused and the conflict dialog compares them
    openEditor(
      { ...server, name: backup.name, content: backup.content },
      backup.baseVersion || server.version,
      {
        name: server.name || '',
        content: server.content || '',
        doc: backup.doc,
        writer: backup.writer,
      },
    );
  };

  const discardBackup = ({ backup, server }: Asked) => {
    // a refused save of it may still be asked about
    if (backup.writer) onDraftLeft(backup.writer, Promise.resolve(false));
    draftBackup
      .remove({ userId, kbId: kb_id, nodeId: id })
      .catch(() => undefined);
    openEditor(server, server.version);
  };

  useEffect(() => {
    const shown = { id, reload };
    pageRef.current = shown;
    return () => {
      if (pageRef.current === shown) pageRef.current = null;
    };
  }, [id, reload, pageRef]);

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
      {page?.status === 'open' ? (
        // the editor could not open the document: its text instead of an
        // empty page. The editor never mounted, so nothing is saved.
        <SourceFallback
          key={page.editId}
          source={page.restoredFrom?.doc ?? page.detail.content ?? ''}
          notice={openFailedNotice(id, !!page.restoredFrom)}
          laterNotice={
            page.restoredFrom ? RESTORED_FAILED_NOTICE : FAILED_LATER_NOTICE
          }
          shownAfter={page.restoredFrom ? 0 : undefined}
          sx={{ px: 10, py: 4 }}
        >
          <EditorWrap
            detail={page.detail}
            editId={page.editId}
            onReload={reload}
            restoredFrom={page.restoredFrom}
          />
        </SourceFallback>
      ) : page?.status === 'failed' ? (
        <LoadingEditorWrap onRetry={reload} />
      ) : (
        wanted && <LoadingEditorWrap />
      )}
      {page?.status === 'ask' && (
        <DraftBackupDialog
          backup={page.backup}
          server={page.server}
          onRestore={() => restoreBackup(page)}
          onDiscard={() => discardBackup(page)}
        />
      )}
    </Box>
  );
};

export default Edit;
