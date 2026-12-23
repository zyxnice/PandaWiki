import VersionDiff from '@/components/VersionDiff';
import { DocWidth } from '@/constant/enums';
import { getApiV1NodeDetail } from '@/request';
import {
  DRAFT_SOURCE_LABEL,
  DraftContentSource,
  DraftSnapshotDetail,
  DraftSnapshotItem,
  getDraftSnapshotDetail,
  getDraftSnapshotList,
  isDraftConflict,
  NodeDraftDetail,
  restoreDraftSnapshot,
} from '@/request/nodeDraft';
import { useAppSelector } from '@/store';
import {
  draftEditedText,
  draftPersonName,
  draftReplacedText,
  draftTimeText,
} from '@/utils/draftRecord';
import { Ellipsis, message, Modal } from '@ctzhian/ui';
import ErrorOutlineIcon from '@mui/icons-material/ErrorOutline';
import {
  alpha,
  Box,
  Button,
  CircularProgress,
  Divider,
  FormControlLabel,
  IconButton,
  Stack,
  Switch,
  useTheme,
} from '@mui/material';
import { IconChahao, IconMuluzhankai } from '@panda-wiki/icons';
import dayjs from 'dayjs';
import { Fragment, useCallback, useEffect, useRef, useState } from 'react';
import { useNavigate, useOutletContext, useParams } from 'react-router-dom';
import { WrapContext } from '..';

/** 目录栏宽度，与右侧记录列表宽度一致 */
const CATALOG_WIDTH = 292;

const formatTime = (value?: string | null) =>
  value ? dayjs(value).format('YYYY-MM-DD HH:mm:ss') : '';

const formatSize = (bytes: number) => {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
};

/** 这条内容自己是怎么保存的（不是后来替换它的操作）；没有记录时不显示 */
const SourceTag = ({ source }: { source?: DraftContentSource }) =>
  source ? (
    <Box
      sx={{
        bgcolor: 'text.disabled',
        color: 'white',
        borderRadius: '4px',
        px: 0.5,
        lineHeight: '18px',
        flexShrink: 0,
      }}
    >
      {DRAFT_SOURCE_LABEL[source] || source}
    </Box>
  ) : null;

/**
 * 草稿记录：保存覆盖草稿前自动留下的旧草稿。可查看、与当前草稿对比、恢复到
 * 草稿（只改草稿，不发布）。列表写的是每条内容自己的保存时间、编辑人和来源，
 * 什么时候被谁用什么方式替换只写在详情里。
 */
const Drafts = () => {
  const { id = '' } = useParams();
  const navigate = useNavigate();
  const theme = useTheme();
  const { kb_id } = useAppSelector(state => state.config);
  const { catalogOpen, setCatalogOpen, docWidth, draftSaver } =
    useOutletContext<WrapContext>();

  const [list, setList] = useState<DraftSnapshotItem[]>([]);
  const [current, setCurrent] = useState<NodeDraftDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const [snapshot, setSnapshot] = useState<DraftSnapshotDetail | null>(null);
  const [snapshotLoading, setSnapshotLoading] = useState(false);
  const [snapshotFailed, setSnapshotFailed] = useState(false);
  const [compare, setCompare] = useState(false);
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [restoring, setRestoring] = useState(false);
  const selectedRef = useRef<number | null>(null);

  const close = () => navigate(`/doc/editor/${id}`);

  /** 记录列表和当前草稿一起加载：恢复时用当前草稿的版本做检查 */
  const load = useCallback(async () => {
    if (!id || !kb_id) return;
    setLoading(true);
    setLoadFailed(false);
    try {
      // 编辑页离开时可能还有保存没完成，等它完成，列表才包含它留下的记录
      await draftSaver.flush(id);
      const [items, node] = await Promise.all([
        getDraftSnapshotList({ kb_id, node_id: id }),
        getApiV1NodeDetail({ id, kb_id }) as Promise<NodeDraftDetail>,
      ]);
      setList(items || []);
      setCurrent(node);
      setSelectedId(prev =>
        prev !== null && items?.some(item => item.id === prev)
          ? prev
          : (items?.[0]?.id ?? null),
      );
    } catch {
      setLoadFailed(true);
    } finally {
      setLoading(false);
    }
  }, [id, kb_id, draftSaver]);

  useEffect(() => {
    load();
  }, [load]);

  const loadSnapshot = useCallback(
    (snapshotId: number) => {
      selectedRef.current = snapshotId;
      setSnapshot(null);
      setSnapshotFailed(false);
      setSnapshotLoading(true);
      getDraftSnapshotDetail({ kb_id, node_id: id, id: snapshotId })
        .then(res => {
          if (selectedRef.current === snapshotId) setSnapshot(res);
        })
        .catch(() => {
          if (selectedRef.current === snapshotId) setSnapshotFailed(true);
        })
        .finally(() => {
          if (selectedRef.current === snapshotId) setSnapshotLoading(false);
        });
    },
    [id, kb_id],
  );

  useEffect(() => {
    if (selectedId === null) {
      selectedRef.current = null;
      setSnapshot(null);
      return;
    }
    loadSnapshot(selectedId);
  }, [selectedId, loadSnapshot]);

  const sameAsCurrent =
    !!snapshot && !!current?.version && snapshot.version === current.version;

  const restore = async () => {
    if (!snapshot || !current?.version) return;
    setRestoring(true);
    try {
      await restoreDraftSnapshot({
        kb_id,
        node_id: id,
        snapshot_id: snapshot.id,
        base_version: current.version,
      });
      setConfirmOpen(false);
      message.success('已恢复到草稿（尚未发布），原草稿已保存为一条记录');
      close();
    } catch (err) {
      if (isDraftConflict(err)) {
        // 确认期间草稿被别人（或其他标签页）改了：先看最新的，再决定
        setConfirmOpen(false);
        message.warning('当前草稿刚被修改过，已重新加载，请确认后再恢复');
        load();
      }
      // 其他错误已由请求层提示
    } finally {
      setRestoring(false);
    }
  };

  const renderSnapshot = () => {
    if (snapshotLoading) {
      return (
        <Stack alignItems='center' sx={{ py: 10 }}>
          <CircularProgress />
        </Stack>
      );
    }
    if (snapshotFailed) {
      return (
        <Stack alignItems='center' gap={2} sx={{ py: 10 }}>
          <Box sx={{ color: 'text.tertiary' }}>草稿记录加载失败</Box>
          <Button
            variant='outlined'
            size='small'
            onClick={() => selectedId !== null && loadSnapshot(selectedId)}
          >
            重试
          </Button>
        </Stack>
      );
    }
    if (!snapshot) return null;
    return (
      <>
        <Box sx={{ fontSize: 28, fontWeight: 'bold', mb: 2 }}>
          {snapshot.name || '（无标题）'}
        </Box>
        <Stack
          direction='row'
          flexWrap='wrap'
          alignItems='center'
          gap={2}
          sx={{ mb: 2, fontSize: 12, color: 'text.tertiary' }}
        >
          <Stack direction='row' alignItems='center' gap={1}>
            <SourceTag source={snapshot.content_source} />
            {draftEditedText(
              snapshot.editor_id,
              snapshot.editor_account,
              formatTime(snapshot.edited_at),
              formatTime(snapshot.edited_before),
            )}
          </Stack>
          <Box>
            {draftReplacedText(
              snapshot.operator_id,
              snapshot.operator_account,
              formatTime(snapshot.created_at),
              DRAFT_SOURCE_LABEL[snapshot.source] || snapshot.source,
            )}
          </Box>
          <Box>{formatSize(snapshot.content_size)}</Box>
        </Stack>
        <Stack
          direction='row'
          alignItems='center'
          justifyContent='space-between'
          gap={2}
          sx={{ mb: 3 }}
        >
          <FormControlLabel
            control={
              <Switch
                size='small'
                checked={compare}
                onChange={e => setCompare(e.target.checked)}
              />
            }
            label={<Box sx={{ fontSize: 14 }}>与当前草稿对比</Box>}
          />
          <Button
            variant='contained'
            size='small'
            disabled={sameAsCurrent || !current?.version}
            onClick={() => setConfirmOpen(true)}
          >
            {sameAsCurrent ? '与当前草稿相同' : '恢复到草稿'}
          </Button>
        </Stack>
        {compare && current ? (
          <>
            {(current.name || '') !== snapshot.name && (
              <Box sx={{ mb: 2, fontSize: 14 }}>
                标题：
                <Box
                  component='span'
                  sx={{ textDecoration: 'line-through', color: 'error.main' }}
                >
                  {snapshot.name || '（无标题）'}
                </Box>{' '}
                →{' '}
                <Box component='span' sx={{ color: 'success.main' }}>
                  {current.name || '（无标题）'}
                </Box>
              </Box>
            )}
            {current.meta?.content_type !== 'md' && (
              <Box sx={{ mb: 1, fontSize: 12, color: 'text.tertiary' }}>
                以这条记录为基准：标红删除线为当前草稿中已没有的部分，标绿为当前草稿新增的部分
              </Box>
            )}
            <VersionDiff
              oldContent={snapshot.content}
              oldContentType={snapshot.content_type}
              newContent={current.content || ''}
              newContentType={current.meta?.content_type}
              oldTitle='这条记录'
              newTitle='当前草稿'
            />
          </>
        ) : (
          <VersionDiff
            newContent={snapshot.content}
            newContentType={snapshot.content_type}
          />
        )}
      </>
    );
  };

  const renderMain = () => {
    if (loading) {
      return (
        <Stack alignItems='center' sx={{ py: 10 }}>
          <CircularProgress />
        </Stack>
      );
    }
    if (loadFailed) {
      return (
        <Stack alignItems='center' gap={2} sx={{ py: 10 }}>
          <Box sx={{ color: 'text.tertiary' }}>草稿记录加载失败</Box>
          <Button variant='outlined' size='small' onClick={load}>
            重试
          </Button>
        </Stack>
      );
    }
    if (list.length === 0) {
      return (
        <Stack alignItems='center' sx={{ py: 10, color: 'text.tertiary' }}>
          <Box>还没有草稿记录</Box>
          <Box sx={{ fontSize: 12, mt: 1 }}>
            草稿被替换（其他人编辑、覆盖保存、恢复）前会自动留一份，同一人连续编辑每
            10 分钟留一份；每篇文档最多保留 50 份、30 天
          </Box>
        </Stack>
      );
    }
    return renderSnapshot();
  };

  return (
    <Box sx={{ minHeight: '100vh' }}>
      <Stack
        direction={'row'}
        alignItems={'center'}
        justifyContent={'space-between'}
        gap={1}
        sx={{
          position: 'fixed',
          top: 0,
          left: catalogOpen ? CATALOG_WIDTH : 0,
          right: 0,
          zIndex: 2,
          bgcolor: 'background.default',
          transition: 'left 0.3s ease-in-out',
          height: 56,
          px: 2,
          borderBottom: '1px solid',
          borderColor: 'divider',
        }}
      >
        {!catalogOpen && (
          <Stack
            alignItems='center'
            justifyContent='space-between'
            onClick={() => setCatalogOpen(true)}
            sx={{
              cursor: 'pointer',
              color: 'text.tertiary',
              ':hover': {
                color: 'text.primary',
              },
            }}
          >
            <IconMuluzhankai sx={{ fontSize: 24 }} />
          </Stack>
        )}
        <Box sx={{ flex: 1 }}>
          草稿记录
          {current?.name && (
            <Box
              component='span'
              sx={{ ml: 1, fontSize: 12, color: 'text.tertiary' }}
            >
              {current.name}
            </Box>
          )}
        </Box>
        <IconButton size='small' sx={{ flexShrink: 0 }} onClick={close}>
          <IconChahao sx={{ fontSize: 16 }} />
        </IconButton>
      </Stack>
      <Box sx={{ mt: '56px', mr: `${CATALOG_WIDTH}px` }}>
        <Box
          sx={{
            p: '48px 72px 150px',
            mx: 'auto',
            width:
              docWidth === 'full'
                ? `calc(100% - 160px)`
                : DocWidth[docWidth as keyof typeof DocWidth].value,
            minWidth: '386px',
            '.tableWrapper': {
              maxWidth: '100%',
              overflowX: 'auto',
            },
          }}
        >
          {renderMain()}
        </Box>
      </Box>
      <Stack
        sx={{
          position: 'fixed',
          top: 56,
          right: 0,
          flexShrink: 0,
          width: CATALOG_WIDTH,
          p: 0.5,
          bgcolor: 'background.paper3',
          height: 'calc(100vh - 56px)',
          overflow: 'auto',
          borderLeft: '1px solid',
          borderColor: 'divider',
        }}
      >
        {list.map((item, idx) => (
          <Fragment key={item.id}>
            <Box
              sx={{
                borderRadius: 1,
                p: 2,
                cursor: 'pointer',
                bgcolor:
                  selectedId === item.id
                    ? alpha(theme.palette.primary.main, 0.1)
                    : 'transparent',
                '&:hover': {
                  bgcolor:
                    selectedId === item.id
                      ? alpha(theme.palette.primary.main, 0.1)
                      : 'action.hover',
                },
              }}
              onClick={() => setSelectedId(item.id)}
            >
              <Ellipsis sx={{ color: 'text.primary' }}>
                {item.name || '（无标题）'}
              </Ellipsis>
              <Box sx={{ fontSize: 13, color: 'text.tertiary' }}>
                {draftTimeText(
                  formatTime(item.edited_at),
                  formatTime(item.edited_before),
                )}
              </Box>
              <Stack
                direction='row'
                alignItems='center'
                gap={1}
                sx={{ mt: 1, fontSize: 12, color: 'text.tertiary' }}
              >
                <SourceTag source={item.content_source} />
                <Ellipsis sx={{ flex: 1, width: 0 }}>
                  {draftPersonName(item.editor_id, item.editor_account)} ·{' '}
                  {formatSize(item.content_size)}
                </Ellipsis>
              </Stack>
            </Box>
            {idx !== list.length - 1 && <Divider sx={{ my: 0.5 }} />}
          </Fragment>
        ))}
      </Stack>
      <Modal
        title='恢复这条草稿记录？'
        open={confirmOpen}
        okText='恢复到草稿'
        okButtonProps={{ loading: restoring }}
        onOk={restore}
        onCancel={() => setConfirmOpen(false)}
      >
        <Stack
          direction='row'
          gap={1}
          alignItems='center'
          sx={{
            py: 1,
            px: 1.5,
            borderRadius: 1,
            mb: 2,
            fontSize: 12,
            color: 'warning.main',
            bgcolor: alpha(theme.palette.warning.main, 0.05),
          }}
        >
          <ErrorOutlineIcon sx={{ color: 'warning.main', fontSize: 12 }} />
          当前草稿的标题和正文会被替换为这条记录的内容
        </Stack>
        <Box sx={{ fontSize: 14, lineHeight: '24px' }}>
          只改草稿，不会发布，也不改变文档的位置和权限。当前草稿会先保存为一条草稿记录，需要时可以再恢复回来。
        </Box>
      </Modal>
    </Box>
  );
};

export default Drafts;
