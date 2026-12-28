import { ITreeItem } from '@/api';
import ShareLinkDialog from '@/components/ShareLinkDialog';
import { type DragTreeHandle } from '@/components/Drag/DragTree';
import {
  forgetCheckedRows,
  getSentRows,
  onSentRowPatch,
} from '@/components/Drag/DragTree/sentRows';
import { postApiV1NodeRestudy } from '@/request/Node';
import {
  ConstsNodeRagInfoStatus,
  DomainNodeListItemResp,
} from '@/request/types';
import { useAppSelector } from '@/store';
import { collapseAllFolders, convertToTree } from '@/utils/drag';
import { shareSiteOf } from '@/utils/shareLinks';
import { message } from '@ctzhian/ui';
import { useCallback, useEffect, useRef, useState } from 'react';
import DocListModals from './DocListModals';
import DocPageListContent from './DocPageListContent';
import type { DocPageListContainerProps } from './types';
import { useDocTreeMenu } from './useDocTreeMenu';
import {
  collectOpenFolderIds,
  expandAncestorsToTarget,
  findItemInTree,
  putSentRows,
  removeDeep,
  reopenFolders,
} from './utils';

const DocPageListContainer = ({
  groups,
  nav_id,
  search,
  refresh,
  wikiUrl,
  loading = false,
  onPublishOpen,
  onRagOpen,
  registerTreeDragHandlers,
}: DocPageListContainerProps) => {
  const { kb_id, kbDetail } = useAppSelector(state => state.config);
  const dragTreeRef = useRef<DragTreeHandle>(null);

  const [supportSelect, setBatchOpen] = useState(false);
  const [list, setList] = useState<DomainNodeListItemResp[]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  const [data, setData] = useState<ITreeItem[]>([]);
  const [opraData, setOpraData] = useState<DomainNodeListItemResp[]>([]);
  const [statusOpen, setStatusOpen] = useState<'delete' | null>(null);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [summaryOpen, setSummaryOpen] = useState(false);
  const [moreSummaryOpen, setMoreSummaryOpen] = useState(false);
  const [moveOpen, setMoveOpen] = useState(false);
  const [urlOpen, setUrlOpen] = useState(false);
  const [key, setKey] = useState<string | null>(null);
  const [propertiesOpen, setPropertiesOpen] = useState(false);
  // the folder or document a share link is created for
  const [sharing, setSharing] = useState<{ id: string; name: string } | null>(
    null,
  );
  const [isBatch, setIsBatch] = useState(false);
  const shownGroupsRef = useRef<DocPageListContainerProps['groups']>(null);

  const getOperationData = useCallback(
    (item: ITreeItem): DomainNodeListItemResp[] => {
      const fromList = list.filter(it => it.id === item.id);
      if (fromList.length > 0) return fromList;
      const fromTree = findItemInTree(data, item.id);
      return fromTree ? [fromTree] : [];
    },
    [list, data],
  );

  const handleUrl = useCallback(
    (item: ITreeItem, k: import('@/request/types').ConstsCrawlerSource) => {
      setKey(k);
      setUrlOpen(true);
      setOpraData(getOperationData(item));
    },
    [getOperationData],
  );

  const handleDelete = useCallback(
    (item: ITreeItem) => {
      setDeleteOpen(true);
      setOpraData(getOperationData(item));
    },
    [getOperationData],
  );

  const handlePublish = useCallback(
    (item: ITreeItem) => onPublishOpen([item.id]),
    [onPublishOpen],
  );

  const handleRestudy = useCallback(
    (item: ITreeItem) => {
      const ragStatus = item.rag_status;
      const needModal =
        ragStatus &&
        [
          ConstsNodeRagInfoStatus.NodeRagStatusFailed,
          ConstsNodeRagInfoStatus.NodeRagStatusPending,
        ].includes(ragStatus);
      if (needModal) {
        onRagOpen([item.id]);
      } else {
        postApiV1NodeRestudy({
          kb_id,
          node_ids: [item.id],
        }).then(() => {
          message.success('正在学习');
          refresh();
        });
      }
    },
    [kb_id, refresh, onRagOpen],
  );

  const handleProperties = useCallback(
    (item: ITreeItem) => {
      setPropertiesOpen(true);
      setOpraData(getOperationData(item));
      setIsBatch(false);
    },
    [getOperationData],
  );

  const handleFrontDoc = useCallback(
    (id: string) => {
      const currentNode = list.find(item => item.id === id);
      if (currentNode?.status !== 2 && !currentNode?.publisher_id) {
        message.warning('当前文档未发布，无法查看前台文档');
        return;
      }
      window.open(`${wikiUrl}/node/${id}`, '_blank');
    },
    [list, wikiUrl],
  );

  const handleShare = useCallback(
    (item: ITreeItem) => setSharing({ id: item.id, name: item.name }),
    [],
  );

  const menu = useDocTreeMenu({
    handleUrl,
    handleDelete,
    handlePublish,
    handleRestudy,
    handleProperties,
    handleFrontDoc,
    handleShare,
  });

  // 新建行有了真正的 id，就是建成了，重新加载列表。不在点“保存”的那一行里做：
  // 等结果时可能已经离开又回到这个页面，或换了知识库，那时的 refresh 已经不对
  useEffect(
    () =>
      onSentRowPatch((_, patch) => {
        if (patch.id) refresh();
      }),
    [refresh],
  );

  const scrollTo = useCallback((id: string) => {
    setTimeout(() => dragTreeRef.current?.scrollToItem(id), 120);
  }, []);

  const updateLocalData = useCallback((newData: ITreeItem[]) => {
    setData([...newData]);
  }, []);

  useEffect(() => {
    if (groups.length === 0) {
      setList([]);
      setData([]);
      setSelected([]);
      setOpraData([]);
      setBatchOpen(false);
      return;
    }
    const curGroup = groups.find(g => g.nav_id === nav_id) || groups[0];
    const nodeList = curGroup?.list || [];
    setList(nodeList);
    const openIds = collectOpenFolderIds(data);
    const collapsedAll = collapseAllFolders(convertToTree(nodeList), true);
    const next = openIds.size
      ? reopenFolders(collapsedAll, openIds)
      : collapsedAll;
    // 列表是刚加载的，点过“刷新列表”或删除的新建行以列表为准；只是切换目录时列表还是旧的
    const checked =
      shownGroupsRef.current !== groups ? forgetCheckedRows() : [];
    shownGroupsRef.current = groups;
    // 建成的文档要看得见：清空搜索后，它的文件夹回到了收起的上级里，也可能在屏幕外
    const opened = checked
      .flatMap(row => row.parentId ?? [])
      .reduce(expandAncestorsToTarget, next);
    setData(putSentRows(opened, getSentRows()));
    const built = nodeList.find(node =>
      checked.some(
        row =>
          row.parentId === node.parent_id &&
          row.creating?.request.name === node.name,
      ),
    );
    if (built) scrollTo(built.id!);
    // 切换目录时清空全选数据
    setSelected([]);
    setOpraData([]);
    setBatchOpen(false);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [nav_id, groups]);

  const createLocal = useCallback(
    (node: {
      id: string;
      name: string;
      type: 1 | 2;
      emoji?: string;
      content_type?: string;
    }) => {
      setData(prev => [
        ...prev,
        {
          id: node.id,
          name: node.name,
          level: 0,
          order: prev.length ? (prev[prev.length - 1].order ?? 0) + 1 : 0,
          emoji: node.emoji,
          content_type: node.content_type,
          parentId: undefined,
          children: node.type === 1 ? [] : undefined,
          type: node.type,
          status: 0,
        } as ITreeItem,
      ]);
    },
    [],
  );

  const setOpraDataFromSelected = useCallback(() => {
    setOpraData(list.filter(item => selected.includes(item.id!)));
  }, [list, selected]);

  return (
    <>
      <DocPageListContent
        data={data}
        list={list}
        search={search}
        loading={loading}
        selected={selected}
        supportSelect={supportSelect}
        menu={menu}
        updateLocalData={updateLocalData}
        onSelectChange={setSelected}
        onBatchOpen={() => setBatchOpen(true)}
        onMoreSummaryOpen={() => {
          setMoreSummaryOpen(true);
          setOpraDataFromSelected();
        }}
        onMoveOpen={() => {
          setMoveOpen(true);
          setOpraDataFromSelected();
        }}
        onDeleteOpen={() => {
          setDeleteOpen(true);
          setOpraDataFromSelected();
        }}
        onPropertiesOpen={() => {
          setPropertiesOpen(true);
          setIsBatch(true);
          setOpraDataFromSelected();
        }}
        onBatchClose={() => {
          setSelected([]);
          setBatchOpen(false);
        }}
        setOpraData={setOpraData}
        dragTreeRef={dragTreeRef}
        refresh={refresh}
        createLocal={createLocal}
        scrollTo={scrollTo}
        registerTreeDragHandlers={registerTreeDragHandlers}
      />
      <DocListModals
        kb_id={kb_id}
        deleteOpen={deleteOpen}
        opraData={opraData}
        data={data}
        list={list}
        dragTreeRef={dragTreeRef}
        importKey={key}
        urlOpen={urlOpen}
        summaryOpen={summaryOpen}
        moreSummaryOpen={moreSummaryOpen}
        statusOpen={statusOpen}
        moveOpen={moveOpen}
        propertiesOpen={propertiesOpen}
        isBatch={isBatch}
        refresh={refresh}
        setData={setData}
        onCloseDelete={() => {
          setDeleteOpen(false);
          setOpraData([]);
          setSelected([]);
          setBatchOpen(false);
        }}
        onCancelAddDoc={() => {
          setUrlOpen(false);
          setOpraData([]);
        }}
        onCloseSummary={() => {
          setSummaryOpen(false);
          setOpraData([]);
        }}
        onCloseMoreSummary={() => {
          setMoreSummaryOpen(false);
          setOpraData([]);
        }}
        onCloseStatus={() => {
          setStatusOpen(null);
          setOpraData([]);
        }}
        onCloseMove={() => {
          setMoveOpen(false);
          setOpraData([]);
        }}
        onCloseProperties={() => {
          setPropertiesOpen(false);
          setOpraData([]);
        }}
        onOkProperties={() => {
          refresh();
          setPropertiesOpen(false);
          setOpraData([]);
        }}
        removeDeep={removeDeep}
      />
      {sharing && (
        <ShareLinkDialog
          open
          kbId={kb_id}
          site={shareSiteOf(kbDetail?.access_settings)}
          node={sharing}
          onClose={() => setSharing(null)}
        />
      )}
    </>
  );
};

export default DocPageListContainer;
