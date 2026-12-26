import { ITreeItem } from '@/api';
import { getApiV1AppDetail } from '@/request';
import { getApiV1KnowledgeBaseList } from '@/request/KnowledgeBase';
import { getApiV1NodeListGroupNav } from '@/request/Node';
import { getStoredNodeDraft, saveNodeDraft } from '@/request/nodeDraft';
import {
  GithubComChaitinPandaWikiApiNodeV1NodeListGroupNavResp,
  V1NodeDetailResp,
} from '@/request/types';
import { useAppDispatch, useAppSelector } from '@/store';
import {
  setKbDetail,
  setKbId,
  setKbList,
  setNavId,
} from '@/store/slices/config';
import {
  isRedirectingToLogin,
  onBeforeLoginRedirect,
} from '@/utils/authRedirect';
import { convertToTree } from '@/utils/drag';
import { DraftBackupApi, getBrowserDraftBackup } from '@/utils/draftBackup';
import {
  createLeaveGuard,
  LeaveBlock,
  LeaveChoice,
  LeaveDoc,
} from '@/utils/draftLeave';
import {
  createDraftSaver,
  DraftFields,
  DraftSaver,
  PendingConflict,
} from '@/utils/draftSaver';
import { DraftSessionState } from '@/utils/draftSession';
import { message } from '@ctzhian/ui';
import { Box, Drawer, Stack, useMediaQuery } from '@mui/material';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Outlet } from 'react-router-dom';
import Catalog from './Catalog';
import DraftConflictDialog from './component/DraftConflictDialog';
import LeaveBlockedDialog from './component/LeaveBlockedDialog';

/** The document open in the editor, registered by the editor (edit/Wrap). */
export interface CurrentDocHandle extends LeaveDoc {
  id: string;
  /** a refused save of this edit is about what is in this editor now */
  editId: string;
  /**
   * title and body as they are in the editor now; null when the body cannot
   * be read (the user is told)
   */
  getDraft: () => (Required<DraftFields> & { contentType?: string }) | null;
  /** the same, without telling: content is null when it cannot be read */
  peek: () => { name: string; content: string | null; contentType?: string };
  /** the draft was saved with these values (e.g. by the conflict dialog) */
  markSaved: (fields: DraftFields) => void;
  /**
   * drops what is in the editor and loads the latest draft; keepBackup: the
   * local backup stays, and is offered at once
   */
  reload: (keepBackup?: boolean) => void;
  /** writes the unsaved changes to the local backup now; false: it failed */
  flushBackup: () => Promise<boolean>;
  sessionState: () => DraftSessionState;
}

export interface WrapContext {
  catalogOpen: boolean;
  setCatalogOpen: (open: boolean) => void;
  nodeDetail: V1NodeDetailResp | null;
  setNodeDetail: (detail: V1NodeDetailResp) => void;
  /** saves of drafts with the version check (one queue per document) */
  draftSaver: DraftSaver;
  currentDocRef: React.MutableRefObject<CurrentDocHandle | null>;
  /** local backups of unsaved changes (this browser) */
  draftBackup: DraftBackupApi;
  /** an edit was left with unsaved changes; kept: they are in the backup */
  onDraftLeft: (editId: string, kept: Promise<boolean>) => void;
  /**
   * the user restored the backup of this edit: a refused save of it goes on
   * in the new editor and is not asked about any more
   */
  onDraftRestored: (editId: string) => void;
  /** the edit page now shown: loads its document again */
  pageRef: React.MutableRefObject<{ id: string; reload: () => void } | null>;
  /**
   * Every way out of the open document goes through here: go runs only
   * once its unsaved changes are saved, or the user gave them up.
   */
  requestLeave: (go: () => void) => void;
  docWidth: string;
  catalogData: ITreeItem[];
  groups: GithubComChaitinPandaWikiApiNodeV1NodeListGroupNavResp[];
  nav_id: string;
  refreshCatalog: () => Promise<
    GithubComChaitinPandaWikiApiNodeV1NodeListGroupNavResp[]
  >;
}

const DocEditor = () => {
  const catalogWidth = 292;
  const isWideScreen = useMediaQuery('(min-width:1400px)');
  const dispatch = useAppDispatch();
  const { kb_id = '', user } = useAppSelector(state => state.config);
  const userId = user?.id || '';
  const [nodeDetail, setNodeDetail] = useState<V1NodeDetailResp>({});
  const [catalogOpen, setCatalogOpen] = useState(true);
  const [groups, setGroups] = useState<
    GithubComChaitinPandaWikiApiNodeV1NodeListGroupNavResp[]
  >([]);
  const [catalogLoading, setCatalogLoading] = useState(false);
  const nav_id = useAppSelector(state => state.config.nav_id) || '';

  const [docWidth, setDocWidth] = useState<string>('full');
  const currentDocRef = useRef<CurrentDocHandle | null>(null);
  const pageRef = useRef<{ id: string; reload: () => void } | null>(null);
  // saves refused because someone else changed the draft meanwhile, one of an
  // edit at most, to ask the user about: the last one first, then the others
  const [conflicts, setConflicts] = useState<PendingConflict[]>([]);
  const conflict = conflicts[conflicts.length - 1] ?? null;
  const askAbout = useCallback(
    (pending: PendingConflict) =>
      setConflicts(now => [
        ...now.filter(it => it.editId !== pending.editId),
        { ...pending },
      ]),
    [],
  );
  const stopAsking = useCallback(
    (editId: string) =>
      setConflicts(now => now.filter(it => it.editId !== editId)),
    [],
  );
  // the user wanted to leave the open document: see leaveGuard
  const [conflictLeave, setConflictLeave] = useState<{
    editId: string;
    choice: LeaveChoice;
  } | null>(null);
  // the leave the conflict shown is in the way of. Another conflict may be
  // decided first: this one's leave goes on waiting
  const blockedLeave =
    conflictLeave && conflictLeave.editId === conflict?.editId
      ? conflictLeave.choice
      : null;
  const forgetLeave = useCallback(
    (editId: string) =>
      setConflictLeave(now => (now?.editId === editId ? null : now)),
    [],
  );
  const draftSaver = useMemo(
    () =>
      createDraftSaver({
        put: saveNodeDraft,
        getLatest: getStoredNodeDraft,
        onConflict: askAbout,
        // left with the dialog still open
        onConflictGone: editId => {
          stopAsking(editId);
          forgetLeave(editId);
        },
      }),
    [askAbout, stopAsking, forgetLeave],
  );
  const draftBackup = useMemo(() => getBrowserDraftBackup(), []);

  // leaving the open document: blocked by a failed save (dialog), or by a
  // conflict (the conflict dialog, then leaving once it is settled)
  const [leaveBlock, setLeaveBlock] = useState<{
    block: LeaveBlock;
    choice: LeaveChoice;
    backup: DraftSessionState['backup'];
    backupFailure: DraftSessionState['backupFailure'];
  } | null>(null);
  // edits already left: whether their last changes are in the local backup
  // (not known while it is being written)
  const [leftKept, setLeftKept] = useState<Record<string, boolean | undefined>>(
    {},
  );
  const onDraftLeft = useCallback((editId: string, kept: Promise<boolean>) => {
    setLeftKept(now => ({ ...now, [editId]: undefined }));
    void kept.then(it => setLeftKept(now => ({ ...now, [editId]: it })));
  }, []);
  const onDraftRestored = (editId: string) => {
    // not when a later text of that edit could not be written over it
    if (!leftKept[editId]) return;
    draftSaver.discard(editId);
    stopAsking(editId);
  };
  const leaveGuard = useMemo(
    () =>
      createLeaveGuard({
        current: () => currentDocRef.current,
        onBlocked: (block, choice) => {
          const doc = currentDocRef.current;
          if (block.kind === 'conflict') {
            const pending = doc && draftSaver.conflictOf(doc.editId);
            if (pending) askAbout(pending);
            setConflictLeave(doc && { editId: doc.editId, choice });
            setLeaveBlock(null);
            return;
          }
          const st = doc?.sessionState();
          setLeaveBlock({
            block,
            choice,
            backup: st?.backup || 'none',
            backupFailure: st?.backupFailure || null,
          });
        },
      }),
    [draftSaver, askAbout],
  );
  const requestLeave = useCallback(
    (go: () => void) => {
      void leaveGuard.request(go).then(outcome => {
        // the first leave is still saving (the header says so): it leaves
        // when the save is done, or shows why it cannot
        if (outcome === 'busy') {
          message.info('正在保存当前文档，保存完成后才能离开，请稍候');
        }
      });
    },
    [leaveGuard],
  );

  const catalogData = useMemo(() => {
    const curGroup = groups.find(g => g.nav_id === nav_id);
    const nodeList = curGroup?.list ?? [];
    return convertToTree(nodeList);
  }, [groups, nav_id]);

  const getInfo = async () => {
    const res = await getApiV1AppDetail({ kb_id: kb_id!, type: '1' });
    setDocWidth(res.settings?.theme_and_style?.doc_width || 'full');
  };

  const getKbList = (id?: string) => {
    const kb_id = id || localStorage.getItem('kb_id') || '';
    getApiV1KnowledgeBaseList().then(res => {
      if (res.length > 0) {
        dispatch(setKbList(res));
        const kbDetail = res.find(item => item.id === kb_id);
        if (kbDetail) {
          dispatch(setKbId(kb_id));
          dispatch(setKbDetail(kbDetail));
        } else {
          dispatch(setKbId(res[0]?.id || ''));
        }
      }
    });
  };

  const refreshCatalog = async (): Promise<
    GithubComChaitinPandaWikiApiNodeV1NodeListGroupNavResp[]
  > => {
    const params = {
      kb_id: kb_id || localStorage.getItem('kb_id') || '',
    };
    setCatalogLoading(true);
    try {
      const res = await getApiV1NodeListGroupNav(params);
      const list = res || [];
      setGroups(list);
      if (list.length > 0) {
        const storedNavId = localStorage.getItem(`nav_id_${params.kb_id}`);
        const validInList =
          storedNavId && list.some(g => g.nav_id === storedNavId);
        const idToUse = validInList ? storedNavId! : list[0].nav_id || '';
        dispatch(setNavId(idToUse));
      }
      return list;
    } finally {
      setCatalogLoading(false);
    }
  };

  // the editor the refused save came from, or null when it was left. The same
  // document opened again is another edit, with another text
  const openConflictDoc = () =>
    conflict && currentDocRef.current?.editId === conflict.editId
      ? currentDocRef.current
      : null;

  // the user's side of the conflict: what is in its editor now (typed on
  // since, or not readable), or once it was left what was refused
  const conflictMine = () =>
    openConflictDoc()?.peek() ?? conflict?.fields ?? {};

  // a conflict of an edit already left is settled: the same document, opened
  // again meanwhile, shows the draft as it is now. With changes of its own it
  // stays as it is; saving them is refused, as they are based on another one
  const reloadOpened = (nodeId: string) => {
    if (pageRef.current?.id !== nodeId) return;
    if (!currentDocRef.current?.isDirty()) pageRef.current.reload();
  };

  // the local backup of an edit already left (the open one's backup is
  // handled by its editor): the one it wrote itself, or the one it was
  // restored from when it could not write its own. Not what another tab wrote,
  // and only when the text of the conflict replaces it: not when only the
  // title was refused, nor a body that could not be read, which is newer than
  // what was refused and was never shown
  const removeLeftBackup = async (pending: PendingConflict) => {
    if (pending.fields.content === undefined) return;
    const key = { userId, kbId: pending.kbId, nodeId: pending.nodeId };
    const writers = [pending.editId, pending.restoredFrom ?? pending.editId];
    try {
      const kept = await draftBackup.read(key);
      if (kept?.doc === undefined) await draftBackup.remove(key, writers);
    } catch {
      // kept: offered again when the document is opened
    }
  };

  const overwriteConflict = async () => {
    if (!conflict) return;
    const doc = openConflictDoc();
    const mine = doc ? doc.getDraft() : conflict.fields;
    if (!mine) return; // cannot be read, the user was told
    const fields = { name: mine.name, content: mine.content };
    const res = await draftSaver.overwrite(conflict.editId, fields);
    if (res.status === 'saved') {
      if (doc) doc.markSaved(fields);
      else {
        await removeLeftBackup(conflict);
        reloadOpened(conflict.nodeId);
      }
      stopAsking(conflict.editId);
      message.success('已用你的内容保存，被覆盖的内容可在“草稿记录”中找回');
      // the user was leaving: go on now that it is saved
      const leaving = blockedLeave;
      forgetLeave(conflict.editId);
      if (leaving && openConflictDoc()) void leaving.retry();
    }
    // refused again: onConflict already shows the newer state
  };

  const discardConflict = async (keepBackup: boolean) => {
    if (!conflict) return;
    const doc = openConflictDoc();
    const leaving = blockedLeave;
    forgetLeave(conflict.editId);
    if (leaving && doc) {
      stopAsking(conflict.editId);
      await leaving.discardAndLeave(keepBackup);
      return;
    }
    draftSaver.discard(conflict.editId);
    stopAsking(conflict.editId);
    if (doc) {
      doc.reload(keepBackup);
      return;
    }
    await removeLeftBackup(conflict);
    reloadOpened(conflict.nodeId);
  };

  // stays on the document with the conflict still waiting; the next save
  // (or leaving again) shows the dialog again
  const stayWithConflict = () => {
    if (!conflict) return;
    stopAsking(conflict.editId);
    forgetLeave(conflict.editId);
  };

  // the login expired: nothing is saved any more (the editor writes the
  // local backup before the redirect)
  useEffect(() => onBeforeLoginRedirect(() => draftSaver.halt()), [draftSaver]);

  useEffect(() => {
    draftBackup.purgeExpired().catch(() => undefined);
  }, [draftBackup]);

  // closing or reloading the page with unsaved changes (the open document,
  // or a refused save of a document already left) asks the browser to
  // confirm; nothing is saved here (the local backup keeps the text). Not
  // when the login expired: that redirect is on purpose.
  useEffect(() => {
    const onBeforeUnload = (event: BeforeUnloadEvent) => {
      if (isRedirectingToLogin()) return;
      const doc = currentDocRef.current;
      const st = doc?.sessionState();
      const unsaved =
        !!doc?.isDirty() ||
        !!st?.failure ||
        draftSaver.pendingConflicts().length > 0;
      if (!unsaved) return;
      void doc?.flushBackup();
      event.preventDefault();
      event.returnValue = '';
    };
    const onPageHide = () => {
      void currentDocRef.current?.flushBackup();
    };
    window.addEventListener('beforeunload', onBeforeUnload);
    window.addEventListener('pagehide', onPageHide);
    return () => {
      window.removeEventListener('beforeunload', onBeforeUnload);
      window.removeEventListener('pagehide', onPageHide);
    };
  }, [draftSaver]);

  useEffect(() => {
    setCatalogOpen(isWideScreen);
  }, [isWideScreen]);

  useEffect(() => {
    if (!kb_id) {
      getKbList();
    } else {
      getInfo();
    }
  }, [kb_id]);

  useEffect(() => {
    if (kb_id) {
      refreshCatalog();
    }
  }, [kb_id]);

  useEffect(() => {
    if (nodeDetail.nav_id && groups.some(g => g.nav_id === nodeDetail.nav_id)) {
      dispatch(setNavId(nodeDetail.nav_id));
    }
  }, [nodeDetail.nav_id, groups, dispatch]);

  return (
    <Stack
      direction='row'
      sx={{ color: 'text.primary', bgcolor: 'background.default' }}
    >
      <Drawer
        variant='persistent'
        anchor='left'
        open={catalogOpen}
        sx={{
          width: catalogOpen ? catalogWidth : 0,
          flexShrink: 0,
          transition: 'width 0.3s ease-in-out',
          '.MuiPaper-root': {
            width: catalogWidth,
            boxShadow: 'none !important',
            boxSizing: 'border-box',
          },
        }}
      >
        <Catalog
          curNode={nodeDetail}
          setCatalogOpen={setCatalogOpen}
          catalogData={catalogData}
          groups={groups}
          nav_id={nav_id}
          loading={catalogLoading}
          onRefresh={refreshCatalog}
          onLeave={requestLeave}
        />
      </Drawer>
      <Box sx={{ flexGrow: 1 }}>
        <Outlet
          context={{
            catalogOpen,
            setCatalogOpen,
            nodeDetail,
            setNodeDetail,
            draftSaver,
            currentDocRef,
            draftBackup,
            onDraftLeft,
            onDraftRestored,
            pageRef,
            requestLeave,
            docWidth,
            catalogData,
            groups,
            nav_id,
            refreshCatalog,
          }}
        />
      </Box>
      <DraftConflictDialog
        key={conflict?.editId} // starts again for the conflict of another edit
        pending={conflict}
        isOpenDoc={!!openConflictDoc()}
        getMine={conflictMine}
        onSeen={latest => {
          if (!conflict) return;
          draftSaver.seen(conflict.editId, latest);
          setConflicts(now =>
            now.map(it =>
              it.editId === conflict.editId ? { ...it, conflict: latest } : it,
            ),
          );
        }}
        onOverwrite={overwriteConflict}
        onDiscard={discardConflict}
        kept={conflict ? leftKept[conflict.editId] : undefined}
        leaving={!!blockedLeave && !!openConflictDoc()}
        onBackup={async () => (await openConflictDoc()?.flushBackup()) ?? false}
        onStay={openConflictDoc() ? stayWithConflict : undefined}
      />
      <LeaveBlockedDialog
        block={leaveBlock?.block || null}
        backup={leaveBlock?.backup || 'none'}
        backupFailure={leaveBlock?.backupFailure || null}
        onStay={() => setLeaveBlock(null)}
        onRetry={async () => {
          if (!leaveBlock) return;
          const outcome = await leaveBlock.choice.retry();
          // blocked again: onBlocked has shown the new state
          if (outcome !== 'blocked') setLeaveBlock(null);
        }}
        onDiscard={async () => {
          if (!leaveBlock) return;
          setLeaveBlock(null);
          await leaveBlock.choice.discardAndLeave();
        }}
      />
    </Stack>
  );
};

export default DocEditor;
