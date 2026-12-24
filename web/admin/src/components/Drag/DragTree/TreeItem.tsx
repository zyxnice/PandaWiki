import { ITreeItem } from '@/api';
import Emoji from '@/components/Emoji';
import {
  TreeItemComponentProps,
  TreeItemWrapper,
} from '@/components/TreeDragSortable';
import RAG_SOURCES from '@/constant/rag';
import { treeSx } from '@/constant/styles';
import { isSubmitKey, useSubmitOnce } from '@/hooks/useSubmitOnce';
import { isUnanswered } from '@/request/httpError';
import { postApiV1Node, putApiV1NodeDetail } from '@/request/Node';
import { ConstsNodeAccessPerm } from '@/request/types';
import { isRepeatable, type Submission } from '@/request/writeGuard';
import { useAppSelector } from '@/store';
import { AppContext, updateTree } from '@/utils/drag';
import { withIdleTimeout } from '@/utils/idleTimeout';
import {
  handleMultiSelect,
  handleParentControlledSelect,
  hasSelectedDescendant,
  updateAllParentStatus,
} from '@/utils/tree';
import { Ellipsis, message } from '@ctzhian/ui';
import {
  Box,
  Button,
  Checkbox,
  PaletteColor,
  Stack,
  TextField,
  Theme,
  Tooltip,
  alpha,
  styled,
} from '@mui/material';
import dayjs from 'dayjs';
import React, {
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { checkSentRows, patchSentRow } from './sentRows';
import TreeMenu from './TreeMenu';

const StyledTag = styled('div')<{ color: keyof Theme['palette'] }>(
  ({ theme, color }) => ({
    color: (theme.palette[color] as PaletteColor).main,
    border: '1px solid',
    borderColor: (theme.palette[color] as PaletteColor).main,
    borderRadius: '10px',
    padding: theme.spacing(0, 1),
    bgcolor: alpha((theme.palette[color] as PaletteColor).main, 0.1),
  }),
);

const ANSWERABLE_PERMISSIONS_MAP = {
  [ConstsNodeAccessPerm.NodeAccessPermClosed]: {
    label: '不可被问答',
    color: 'warning',
  },
  [ConstsNodeAccessPerm.NodeAccessPermPartial]: {
    label: '部分可被问答',
    color: 'warning',
  },
  [ConstsNodeAccessPerm.NodeAccessPermOpen]: {
    label: '可被问答',
    color: 'success',
  },
} as const;

const VISITABLE_PERMISSIONS_MAP = {
  [ConstsNodeAccessPerm.NodeAccessPermClosed]: {
    label: '不可被访问',
    color: 'warning',
  },
  [ConstsNodeAccessPerm.NodeAccessPermPartial]: {
    label: '部分可被访问',
    color: 'warning',
  },
  [ConstsNodeAccessPerm.NodeAccessPermOpen]: {
    label: '可被访问',
    color: 'success',
  },
} as const;

const VISIBLE_PERMISSIONS_MAP = {
  [ConstsNodeAccessPerm.NodeAccessPermClosed]: {
    label: '导航内不可见',
    color: 'warning',
  },
  [ConstsNodeAccessPerm.NodeAccessPermPartial]: {
    label: '部分导航内可见',
    color: 'warning',
  },
  [ConstsNodeAccessPerm.NodeAccessPermOpen]: {
    label: '导航内可见',
    color: 'success',
  },
} as const;

/** how long creating may go without any progress (ms) */
const CREATE_TIMEOUT = 30000;

/**
 * The server answered that it did not create it. Anything else (no answer,
 * timeout, an error of a gateway in between) leaves that open.
 * @param retry whether an earlier try had no answer: a 4xx (login expired,
 *   too many requests) then says nothing about that one
 */
const isRefused = (error: unknown, retry: boolean) => {
  const { success, status = 0 } = (error || {}) as {
    success?: boolean;
    status?: number;
  };
  return success === false || (!retry && status >= 400 && status < 500);
};

const unknownText = (name: string, repeatable: boolean) =>
  repeatable
    ? `没有收到服务器的回应，不确定“${name}”是否已经建成。可以再试一次，不会重复创建；也可以刷新列表看一下。`
    : `没有收到服务器的回应，“${name}”可能已经建成。请先刷新列表看一下，确实没有再重新创建。`;

const TreeItem = React.forwardRef<
  HTMLDivElement,
  TreeItemComponentProps<ITreeItem>
>((props, ref) => {
  const { kb_id: id, nav_id } = useAppSelector(state => state.config);
  const { item, collapsed } = props;
  const context = useContext(AppContext);

  if (!context) throw new Error('TreeItem 必须在 AppContext.Provider 内部使用');

  const {
    data,
    ui = 'move',
    selected = [],
    onSelectChange,
    readOnly,
    supportSelect = false,
    menu,
    relativeSelect = true,
    selectionModel = 'cascade-parent-sync',
    updateData,
    refresh,
    disabled,
    scrollToItem,
  } = context;

  const { creating } = item;
  // "更新未发布" is for what was published before; the rest stays "未发布"
  const changedStatus = item.status === 0 ? 0 : 1;
  const [value, setValue] = useState(item.name);
  const [emoji, setEmoji] = useState(item.emoji);
  const isEditting = item.isEditting ?? false;
  const inputRef = useRef<HTMLInputElement>(null);
  const selectedSet = useMemo(() => new Set(selected), [selected]);

  const createItem = useCallback(
    (type: 1 | 2, contentType?: string) => {
      const newItemId = new Date().getTime().toString();
      const temp = [...data];
      updateTree(temp, item.id, {
        ...item,
        collapsed: false, // 展开父节点
        children: [
          ...(item.children ?? []),
          {
            id: newItemId,
            name: '',
            level: item.level + 1,
            type,
            emoji: '',
            content_type: contentType,
            status: 0,
            isEditting: true,
            parentId: item.id,
          },
        ],
      });
      updateData?.(temp);
      // 延迟滚动，等待 DOM 更新
      setTimeout(() => {
        scrollToItem?.(newItemId);
      }, 100);
    },
    [data, item, updateData, scrollToItem],
  );

  const renameItem = useCallback(() => {
    const temp = [...data];
    updateTree(temp, item.id, {
      ...item,
      isEditting: true,
    });
    updateData?.(temp);
  }, [data, item, updateData]);

  const removeItem = useCallback(
    (id: string) => {
      const temp = [...data];
      const remove = (value: ITreeItem[]) => {
        return value.filter(item => {
          if (item.id === id) return false;
          if (item.children) {
            item.children = remove(item.children);
          }
          return true;
        });
      };
      const newItems = remove(temp);
      updateData?.(newItems);
    },
    [data, item, updateData],
  );

  const handleSelectChange = useCallback(
    (id: string) => {
      if (relativeSelect && selectionModel === 'cascade-parent-sync') {
        const newSelected = handleMultiSelect(data, id, selected);
        onSelectChange?.(newSelected || [], id);
      } else if (relativeSelect && selectionModel === 'parent-controls-child') {
        const newSelected = handleParentControlledSelect(data, id, selected);
        onSelectChange?.(newSelected || [], id);
      } else {
        const temp = [...selected];
        if (temp.includes(id)) {
          onSelectChange?.(
            temp.filter(item => item !== id),
            id,
          );
        } else {
          onSelectChange?.([...temp, id], id);
        }
      }
    },
    [onSelectChange, selected, data, relativeSelect, selectionModel],
  );

  useEffect(() => {
    if (
      relativeSelect &&
      selectionModel === 'cascade-parent-sync' &&
      selected.length > 0
    ) {
      const temp = [...data];
      const selectedSet = new Set(selected);
      updateAllParentStatus(temp, selectedSet);
      const newSelected = Array.from(selectedSet);
      if (newSelected.length !== selected.length) {
        onSelectChange?.(newSelected);
      }
    }
  }, [selected, data, relativeSelect, onSelectChange, selectionModel]);

  // the row being typed in: a new document or folder, or another name
  const [submitting, save] = useSubmitOnce(async () => {
    // this row may be a new drawing of the one that was sent
    if (creating?.state === 'sending') return;
    const retry = creating?.state === 'unknown';
    if (retry && !isRepeatable(creating.submission)) {
      // not any more: the row offers only the list now
      if (creating.submission.key)
        patchSentRow(item, { creating: { ...creating, submission: {} } });
      return;
    }
    if (item.name) {
      await putApiV1NodeDetail({
        id: item.id,
        kb_id: id,
        nav_id: (item as { nav_id?: string }).nav_id || nav_id || '',
        name: value,
        emoji,
      }).then(() => {
        message.success('更新成功');
        const temp = [...data];
        updateTree(temp, item.id, {
          ...item,
          name: value,
          emoji,
          isEditting: false,
          status: item.name === value ? item.status : changedStatus,
          updated_at: dayjs().toString(),
        });
        updateData?.(temp);
        refresh?.();
      });
    } else {
      if (value === '') {
        message.error('文档名称不能为空');
        return;
      }
      // the same again also when another 栏目 is open by now
      const request = retry
        ? creating.request
        : {
            name: value,
            content: '',
            kb_id: id,
            nav_id: nav_id || '',
            parent_id: item.parentId,
            type: item.type,
            emoji,
            content_type: item.content_type,
          };
      const submission: Submission = retry ? creating.submission : {};
      const set = (state: 'sending' | 'refused' | 'unknown') =>
        patchSentRow(item, { creating: { state, request, submission } });
      set('sending');
      let res;
      try {
        res = await withIdleTimeout(
          hooks =>
            postApiV1Node(request, {
              ...hooks,
              submission,
              // said here, once and with the name
              unknownOutcomeText: '',
              alreadyDoneText: '',
            }),
          CREATE_TIMEOUT,
        );
      } catch (error) {
        if (isRefused(error, retry)) {
          set('refused'); // the request client showed why
        } else {
          set('unknown');
          // also for when the row is not on the page any more; what the
          // server itself said was shown by the request client
          if (isUnanswered(error as Parameters<typeof isUnanswered>[0]))
            message.error(
              unknownText(request.name, isRepeatable(submission)),
              10,
            );
        }
        return;
      }
      const newId = res.id;
      // as the backend says, not by whether this was another try: that may
      // have created it only now, and a new row with the same name as one
      // without an answer may get the document of that one
      message.success(
        submission.replayed
          ? `“${request.name}”已经建成，没有重复创建`
          : '创建成功',
      );
      patchSentRow(item, {
        id: newId,
        name: request.name,
        emoji: request.emoji,
        isEditting: false,
        creating: undefined,
        updated_at: dayjs().toString(),
        ...(item.type === 1 && { children: [] }),
      }); // the page loads the list again (DocPageListContainer)
      // 滚动到保存后的项
      setTimeout(() => {
        scrollToItem?.(newId);
      }, 100);
    }
  });
  const saving = submitting || creating?.state === 'sending';
  const unknown = creating?.state === 'unknown';
  const repeatable = unknown && isRepeatable(creating.submission);

  // not on [item]: it is a new object each time the tree is drawn, which
  // would empty the input
  useEffect(() => {
    setValue(creating?.request.name ?? item.name);
    setEmoji(creating?.request.emoji ?? item.emoji);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [item.id, item.name, item.emoji, isEditting]);

  useEffect(() => {
    if (isEditting && inputRef.current) {
      inputRef.current.focus();
    }
  }, [isEditting]);

  const menuList = useMemo(() => {
    if (menu) {
      return (
        menu({
          item,
          createItem,
          renameItem,
          isEditing: isEditting,
          removeItem,
        }) || []
      );
    }
    return [];
  }, [item, isEditting, createItem, renameItem, removeItem]);

  const permissions = useMemo(() => {
    if (item.permissions) {
      return item.permissions;
    }
    return null;
  }, [item.permissions]);

  const isChecked = selectedSet.has(item.id);
  const isIndeterminate =
    selectionModel === 'parent-controls-child' &&
    !isChecked &&
    item.type === 1 &&
    hasSelectedDescendant(item, selectedSet);

  return (
    <Box
      sx={[
        treeSx(readOnly ?? false),
        {
          '&:hover': {
            '.dnd-sortable-tree_simple_handle': {
              opacity: 1,
            },
          },
        },
      ]}
    >
      <Stack
        direction='row'
        alignItems={'center'}
        gap={supportSelect ? 0 : 0}
        onClick={e => e.stopPropagation()}
      >
        {!readOnly ? (
          <div
            className={'dnd-sortable-tree_simple_handle'}
            {...props.handleProps}
          />
        ) : (
          <Box />
        )}

        {supportSelect && (
          <Checkbox
            sx={{
              visibility: disabled?.(item) ? 'hidden' : 'visible',
              flexShrink: 0,
              color: 'text.disabled',
              width: '35px',
              height: '35px',
            }}
            checked={isChecked}
            indeterminate={isIndeterminate}
            onChange={e => {
              e.stopPropagation();
              handleSelectChange(item.id);
            }}
            disabled={disabled?.(item)}
          />
        )}

        <Box sx={{ flex: 1, pl: 3 }}>
          <TreeItemWrapper
            {...props}
            ref={ref}
            indentationWidth={23}
            showDragHandle={false}
          >
            <Stack
              direction='row'
              alignItems={'center'}
              justifyContent='space-between'
              gap={2}
              flex={1}
              sx={{ pr: 2 }}
              onClick={() => {
                if (readOnly) return;
                if (ui === 'select') {
                  handleSelectChange(item.id);
                  return;
                }
                if (item.type === 2)
                  window.open(`/doc/editor/${item.id}`, '_blank');
              }}
            >
              {item.isEditting ? (
                <Stack
                  direction='row'
                  alignItems={'center'}
                  gap={2}
                  onClick={e => e.stopPropagation()}
                >
                  <Emoji
                    readOnly={saving || unknown}
                    type={item.type}
                    collapsed={collapsed}
                    value={emoji}
                    onChange={setEmoji}
                  />
                  <TextField
                    size='small'
                    value={value}
                    inputRef={inputRef}
                    placeholder='请输入文档名称'
                    sx={{
                      width: 300,
                      input: {
                        bgcolor: 'background.paper',
                      },
                    }}
                    onPointerDown={e => e.stopPropagation()}
                    onMouseDown={e => e.stopPropagation()}
                    onTouchStart={e => e.stopPropagation()}
                    onChange={e => setValue(e.target.value)}
                    onKeyDown={e => {
                      if (!isSubmitKey(e)) return;
                      e.preventDefault();
                      save();
                    }}
                    slotProps={{ htmlInput: { readOnly: saving || unknown } }}
                    error={!!creating && !saving}
                    helperText={
                      unknown
                        ? unknownText(creating.request.name, repeatable)
                        : creating?.state === 'refused' &&
                          !saving &&
                          '没有建成，可以修改后再保存'
                    }
                  />
                  {unknown ? (
                    <>
                      {repeatable && (
                        <Button
                          variant='contained'
                          size='small'
                          sx={{ flexShrink: 0 }}
                          onClick={e => {
                            e.stopPropagation();
                            save();
                          }}
                        >
                          再试一次
                        </Button>
                      )}
                      <Button
                        variant={repeatable ? 'outlined' : 'contained'}
                        size='small'
                        sx={{ flexShrink: 0 }}
                        onClick={e => {
                          e.stopPropagation();
                          checkSentRows([item.id]); // goes when it is loaded
                          refresh?.();
                        }}
                      >
                        刷新列表
                      </Button>
                    </>
                  ) : (
                    <Button
                      variant='contained'
                      size='small'
                      loading={saving}
                      onClick={e => {
                        e.stopPropagation();
                        save();
                      }}
                    >
                      保存
                    </Button>
                  )}
                  {/* not when it may exist: without the row, a list from
                      before it was created would look as if it does not */}
                  {!unknown && (
                    <Button
                      variant='outlined'
                      size='small'
                      disabled={saving}
                      onClick={e => {
                        e.stopPropagation();
                        if (!item.name) {
                          patchSentRow(item, { creating: undefined });
                          removeItem(item.id);
                        } else {
                          const temp = [...data];
                          updateTree(temp, item.id, {
                            ...item,
                            isEditting: false,
                          });
                          updateData?.(temp);
                        }
                      }}
                    >
                      取消
                    </Button>
                  )}
                </Stack>
              ) : (
                <Stack
                  direction='row'
                  alignItems={'center'}
                  gap={1}
                  sx={{
                    fontSize: 14,
                    cursor: 'pointer',
                    ...(ui === 'select' && { width: '100%', flex: 1 }),
                  }}
                >
                  <Box
                    onClick={e => e.stopPropagation()}
                    sx={{ flexShrink: 0, cursor: 'pointer' }}
                  >
                    <Emoji
                      readOnly={readOnly}
                      sx={{ width: 24, height: 24, fontSize: 14 }}
                      type={item.type}
                      collapsed={collapsed}
                      value={item.emoji}
                      onChange={async value => {
                        try {
                          await putApiV1NodeDetail({
                            id: item.id,
                            kb_id: id,
                            nav_id:
                              (item as { nav_id?: string }).nav_id ||
                              nav_id ||
                              '',
                            emoji: value,
                          });
                          message.success('更新成功');
                          const temp = [...data];
                          updateTree(temp, item.id, {
                            ...item,
                            updated_at: dayjs().toString(),
                            status: changedStatus,
                            emoji: value,
                          });
                          updateData?.(temp);
                          refresh?.();
                        } catch (error) {
                          message.error('更新失败');
                        }
                      }}
                    />
                  </Box>
                  {ui === 'select' ? (
                    <Ellipsis sx={{ width: 0, flex: 1, overflow: 'hidden' }}>
                      {item.name}
                    </Ellipsis>
                  ) : (
                    <>
                      <Box>
                        {item.name}
                        {item.content_type === 'md' && (
                          <Box
                            component={'span'}
                            sx={{
                              fontSize: 10,
                              color: 'white',
                              background:
                                'linear-gradient(135deg, #a8edea 0%, #fed6e3 100%)',
                              px: 1,
                              ml: 1,
                              fontWeight: '500',
                              borderRadius: '4px',
                              height: '14px',
                              lineHeight: '14px',
                              display: 'inline-block',
                            }}
                          >
                            MD
                          </Box>
                        )}
                      </Box>
                    </>
                  )}
                </Stack>
              )}
              {menu && (
                <>
                  <Box
                    sx={{
                      flex: 1,
                      alignSelf: 'center',
                      borderBottom: '1px dashed',
                      borderColor: 'divider',
                    }}
                  />
                  <Stack
                    direction='row'
                    alignItems={'center'}
                    gap={2}
                    sx={{ flexShrink: 0 }}
                  >
                    <Stack
                      direction='row'
                      alignItems={'center'}
                      gap={1}
                      sx={{ flexShrink: 0, fontSize: 12 }}
                    >
                      {item.status === 0 && (
                        <StyledTag color='error'>未发布</StyledTag>
                      )}
                      {item.status === 1 && (
                        <StyledTag color='error'>更新未发布</StyledTag>
                      )}
                      {item.type === 2 &&
                        item.rag_status &&
                        item.status !== 0 && (
                          <Tooltip title={item.rag_message}>
                            <StyledTag
                              color={
                                RAG_SOURCES[item.rag_status]?.color ||
                                ('warning' as any)
                              }
                            >
                              {RAG_SOURCES[item.rag_status]?.name || '处理失败'}
                            </StyledTag>
                          </Tooltip>
                        )}

                      {item.type === 2 && (
                        <>
                          {permissions?.answerable &&
                            ANSWERABLE_PERMISSIONS_MAP[
                              permissions.answerable
                            ] && (
                              <StyledTag
                                color={
                                  ANSWERABLE_PERMISSIONS_MAP[
                                    permissions.answerable
                                  ].color
                                }
                              >
                                {
                                  ANSWERABLE_PERMISSIONS_MAP[
                                    permissions.answerable
                                  ].label
                                }
                              </StyledTag>
                            )}
                          {permissions?.visitable &&
                            VISITABLE_PERMISSIONS_MAP[
                              permissions.visitable
                            ] && (
                              <StyledTag
                                color={
                                  VISITABLE_PERMISSIONS_MAP[
                                    permissions.visitable
                                  ].color
                                }
                              >
                                {
                                  VISITABLE_PERMISSIONS_MAP[
                                    permissions.visitable
                                  ].label
                                }
                              </StyledTag>
                            )}
                          {permissions?.visible &&
                            VISIBLE_PERMISSIONS_MAP[permissions.visible] && (
                              <StyledTag
                                color={
                                  VISIBLE_PERMISSIONS_MAP[permissions.visible]
                                    .color
                                }
                              >
                                {
                                  VISIBLE_PERMISSIONS_MAP[permissions.visible]
                                    .label
                                }
                              </StyledTag>
                            )}
                        </>
                      )}
                    </Stack>
                    <Box
                      sx={{
                        fontSize: 12,
                        fontFamily: 'monospace',
                        color: 'text.disabled',
                        width: 60,
                        textAlign: 'right',
                      }}
                    >
                      {dayjs(item.updated_at).fromNow()}
                    </Box>
                    <Box onClick={e => e.stopPropagation()}>
                      <TreeMenu menu={menuList} />
                    </Box>
                  </Stack>
                </>
              )}
            </Stack>
          </TreeItemWrapper>
        </Box>
      </Stack>
    </Box>
  );
});

export default TreeItem;
