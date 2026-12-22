import { ITreeItem } from '@/api';
import { getApiV1AppDetail } from '@/request';
import { getApiV1KnowledgeBaseList } from '@/request/KnowledgeBase';
import { getApiV1NodeListGroupNav } from '@/request/Node';
import { saveNodeDraft } from '@/request/nodeDraft';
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
import { convertToTree } from '@/utils/drag';
import {
  createDraftSaver,
  DraftFields,
  DraftSaver,
  PendingConflict,
} from '@/utils/draftSaver';
import { message } from '@ctzhian/ui';
import { Box, Drawer, Stack, useMediaQuery } from '@mui/material';
import { useEffect, useMemo, useRef, useState } from 'react';
import { Outlet } from 'react-router-dom';
import Catalog from './Catalog';
import DraftConflictDialog from './component/DraftConflictDialog';

/** The document open in the editor, registered by the editor (edit/Wrap). */
export interface CurrentDocHandle {
  id: string;
  /** title and body as they are in the editor now */
  getDraft: () => Required<DraftFields> & { contentType?: string };
  /** the draft was saved with these values (e.g. by the conflict dialog) */
  markSaved: (fields: DraftFields) => void;
  /** drops what is in the editor and loads the latest draft */
  reload: () => void;
}

export interface WrapContext {
  catalogOpen: boolean;
  setCatalogOpen: (open: boolean) => void;
  nodeDetail: V1NodeDetailResp | null;
  setNodeDetail: (detail: V1NodeDetailResp) => void;
  /** saves of drafts with the version check (one queue per document) */
  draftSaver: DraftSaver;
  currentDocRef: React.MutableRefObject<CurrentDocHandle | null>;
  docWidth: string;
  catalogData: ITreeItem[];
  groups: GithubComChaitinPandaWikiApiNodeV1NodeListGroupNavResp[];
  nav_id: string;
  refreshCatalog: () => Promise<
    GithubComChaitinPandaWikiApiNodeV1NodeListGroupNavResp[]
  >;
  saveCurrentDocRef: React.MutableRefObject<(() => Promise<void>) | null>;
}

const DocEditor = () => {
  const catalogWidth = 292;
  const isWideScreen = useMediaQuery('(min-width:1400px)');
  const dispatch = useAppDispatch();
  const { kb_id = '' } = useAppSelector(state => state.config);
  const [nodeDetail, setNodeDetail] = useState<V1NodeDetailResp>({});
  const [catalogOpen, setCatalogOpen] = useState(true);
  const [groups, setGroups] = useState<
    GithubComChaitinPandaWikiApiNodeV1NodeListGroupNavResp[]
  >([]);
  const [catalogLoading, setCatalogLoading] = useState(false);
  const nav_id = useAppSelector(state => state.config.nav_id) || '';

  const [docWidth, setDocWidth] = useState<string>('full');
  const saveCurrentDocRef = useRef<(() => Promise<void>) | null>(null);
  const currentDocRef = useRef<CurrentDocHandle | null>(null);
  // a save refused because someone else changed the draft meanwhile
  const [conflict, setConflict] = useState<PendingConflict | null>(null);
  const draftSaver = useMemo(
    () =>
      createDraftSaver({
        put: saveNodeDraft,
        onConflict: pending => setConflict({ ...pending }),
      }),
    [],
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

  // the conflicting document may be the one open now, or one the user
  // already left (its save ran on switching documents)
  const openConflictDoc = () =>
    conflict && currentDocRef.current?.id === conflict.nodeId
      ? currentDocRef.current
      : null;

  const conflictMine = (): DraftFields & { contentType?: string } => {
    const doc = openConflictDoc();
    return doc ? doc.getDraft() : conflict?.fields || {};
  };

  const overwriteConflict = async () => {
    if (!conflict) return;
    const doc = openConflictDoc();
    const mine = doc ? doc.getDraft() : conflict.fields;
    const fields = { name: mine.name, content: mine.content };
    const res = await draftSaver.overwrite(conflict.nodeId, fields);
    if (res.status === 'saved') {
      doc?.markSaved(fields);
      setConflict(null);
      message.success('已用你的内容保存，被覆盖的内容可在“草稿记录”中找回');
    }
    // refused again: onConflict already shows the newer state
  };

  const discardConflict = () => {
    if (!conflict) return;
    const doc = openConflictDoc();
    draftSaver.discard(conflict.nodeId);
    setConflict(null);
    doc?.reload();
  };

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
          onSaveCurrentDoc={() =>
            saveCurrentDocRef.current?.() ?? Promise.resolve()
          }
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
            docWidth,
            catalogData,
            groups,
            nav_id,
            refreshCatalog,
            saveCurrentDocRef,
          }}
        />
      </Box>
      <DraftConflictDialog
        pending={conflict}
        isOpenDoc={!!openConflictDoc()}
        getMine={conflictMine}
        onSeen={latest => {
          if (!conflict) return;
          draftSaver.seen(conflict.nodeId, latest);
          setConflict({ ...conflict, conflict: latest });
        }}
        onOverwrite={overwriteConflict}
        onDiscard={discardConflict}
      />
    </Stack>
  );
};

export default DocEditor;
