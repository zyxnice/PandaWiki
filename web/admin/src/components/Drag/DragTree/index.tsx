import { ITreeItem } from '@/api';
import {
  SortableTree,
  SortableTreeHandle,
  TreeItems,
} from '@/components/TreeDragSortable';
import { ItemChangedReason } from '@/components/TreeDragSortable/types';
import { moveNode } from '@/request/nodeAcl';
import { runWithWidenConfirm } from '@/utils/widenConfirm';
import { useAppSelector } from '@/store';
import {
  AppContext,
  DragTreeProps,
  getSiblingItemIds,
  updateTree,
} from '@/utils/drag';
import { forwardRef, useEffect, useImperativeHandle, useRef } from 'react';
import { onSentRowPatch } from './sentRows';
import TreeItem from './TreeItem';

export type DragTreeHandle = {
  scrollToItem: (itemId: string) => void;
};

const DragTree = forwardRef<DragTreeHandle, DragTreeProps>(
  (
    {
      data,
      menu,
      updateData,
      refresh,
      ui = 'move',
      readOnly = false,
      selected,
      onSelectChange,
      supportSelect = true,
      relativeSelect = true,
      selectionModel = 'cascade-parent-sync',
      disabled,
      virtualized = false,
      virtualizedHeight,
      registerDragHandlers,
    },
    ref,
  ) => {
    const { kb_id } = useAppSelector(state => state.config);
    const sortableTreeRef = useRef<SortableTreeHandle>(null);

    // the tree now, for an answer that comes after it was drawn again
    const dataRef = useRef(data);
    dataRef.current = data;
    useEffect(() => {
      if (!updateData) return;
      return onSentRowPatch((id, patch) => {
        const temp = [...dataRef.current];
        updateTree(temp, id, patch);
        updateData(temp);
      });
    }, [updateData]);

    // 暴露滚动方法
    useImperativeHandle(ref, () => ({
      scrollToItem: (itemId: string) => {
        sortableTreeRef.current?.scrollToItem(itemId);
      },
    }));

    return (
      <AppContext.Provider
        value={{
          ui,
          menu,
          data,
          updateData,
          refresh,
          readOnly,
          selected,
          onSelectChange,
          supportSelect,
          relativeSelect,
          selectionModel,
          disabled,
          scrollToItem: (itemId: string) => {
            sortableTreeRef.current?.scrollToItem(itemId);
          },
        }}
      >
        <SortableTree
          ref={sortableTreeRef}
          disableSorting={readOnly}
          registerDragHandlers={registerDragHandlers}
          items={data.map(it => ({ ...it }))}
          onItemsChanged={(
            newItems: TreeItems<ITreeItem>,
            reason: ItemChangedReason<ITreeItem>,
          ) => {
            if (reason.type === 'dropped') {
              const { draggedItem } = reason;
              const { parentId, id } = draggedItem;
              const { prevItemId, nextItemId } = getSiblingItemIds(
                newItems,
                id,
              );
              // a move that widens access is confirmed first; declined or
              // failed: the tree is reloaded (the drop is undone)
              runWithWidenConfirm(confirm_widen =>
                moveNode({
                  id: id as string,
                  parent_id: parentId as string,
                  next_id: nextItemId as string,
                  prev_id: prevItemId as string,
                  kb_id: kb_id,
                  confirm_widen,
                }),
              )
                .then(({ done }) => {
                  if (done) updateData?.(newItems);
                })
                .finally(() => refresh?.());
            } else {
              updateData?.(newItems);
            }
          }}
          TreeItemComponent={TreeItem}
          virtualized={virtualized}
          virtualizedHeight={virtualizedHeight}
        />
      </AppContext.Provider>
    );
  },
);

DragTree.displayName = 'DragTree';

export default DragTree;
