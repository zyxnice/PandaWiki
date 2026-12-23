import EmojiPicker from '@/components/Emoji';
import VersionDiff from '@/components/VersionDiff';
import { DocWidth } from '@/constant/enums';
import { useFeatureValueSupported } from '@/hooks';
import { getApiV1NodeDetail } from '@/request';
import {
  isDraftConflict,
  NodeDraftDetail,
  restoreDraftFromRelease,
} from '@/request/nodeDraft';
import {
  getNodeReleaseDetail,
  getNodeReleaseList,
  NODE_RELEASE_LIST_LIMIT,
  NodeReleaseDetail,
  NodeReleaseItem,
} from '@/request/nodeRelease';
import { DomainNodeStatus } from '@/request/types';
import { useAppSelector } from '@/store';
import {
  CompareMode,
  comparePair,
  DRAFT_RECORD_LIMITS,
  metaChanges,
  restoreLosses,
  restoreSuccessMessage,
  sameAsDraft,
  sameContentAsDraft,
  shownReleaseMessage,
} from '@/utils/releaseHistory';
import { Ellipsis, message, Modal } from '@ctzhian/ui';
import ErrorOutlineIcon from '@mui/icons-material/ErrorOutline';
import {
  alpha,
  Box,
  Button,
  CircularProgress,
  Divider,
  IconButton,
  MenuItem,
  Select,
  Stack,
  useTheme,
} from '@mui/material';
import { IconChahao, IconFabu, IconMuluzhankai } from '@panda-wiki/icons';
import dayjs from 'dayjs';
import { Fragment, useCallback, useEffect, useRef, useState } from 'react';
import { useNavigate, useOutletContext, useParams } from 'react-router-dom';
import { WrapContext } from '..';

/** 目录栏宽度，与右侧版本列表宽度一致 */
const CATALOG_WIDTH = 292;

const formatTime = (value?: string | null) =>
  value ? dayjs(value).format('YYYY-MM-DD HH:mm:ss') : '未知时间';

/**
 * 文字里怎么称呼一个版本。版本号默认是打开发布窗口的时间，和实际发布的时间
 * 差一点，两个都要写明是什么，免得都被当成发布时间
 */
const versionLabel = (item: NodeReleaseItem) =>
  item.release_name
    ? `版本号 ${item.release_name}`
    : `发布于 ${formatTime(item.updated_at)}`;

const COMPARE_OPTIONS: { value: CompareMode; label: string }[] = [
  { value: 'none', label: '不对比' },
  { value: 'prev', label: '与上一版本对比' },
  { value: 'draft', label: '与当前草稿对比' },
  { value: 'pick', label: '与其他版本对比' },
];

/** 版本正文按 id 缓存，切换、对比时不重复请求 */
type DetailState = {
  data?: NodeReleaseDetail;
  loading: boolean;
  failed: boolean;
};

/**
 * 历史版本：文档每次发布时保存的完整版本（全部保留）。可查看、与上一版本 /
 * 当前草稿 / 任意版本对比，并还原到草稿（只改草稿，不发布）。未发布的草稿修改
 * 在“草稿记录”里，不在这里。
 */
const History = () => {
  const { id = '' } = useParams();
  const navigate = useNavigate();
  const theme = useTheme();
  const { kb_id } = useAppSelector(state => state.config);
  const enabled = useFeatureValueSupported('docVersionHistory');
  const { catalogOpen, setCatalogOpen, docWidth, draftSaver } =
    useOutletContext<WrapContext>();

  const [list, setList] = useState<NodeReleaseItem[]>([]);
  const [draft, setDraft] = useState<NodeDraftDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);
  const [selectedId, setSelectedId] = useState('');
  const [details, setDetails] = useState<Record<string, DetailState>>({});
  const [compare, setCompare] = useState<CompareMode>('none');
  const [pickedId, setPickedId] = useState('');
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [restoring, setRestoring] = useState(false);
  // 请求过的版本（含进行中），避免重复请求；重新加载列表时清空
  const requestedRef = useRef<Set<string>>(new Set());

  const close = () => navigate(`/doc/editor/${id}`);

  /** 版本列表和当前草稿一起加载：还原时用草稿的版本做检查 */
  const load = useCallback(async () => {
    if (!id || !kb_id || !enabled) return;
    setLoading(true);
    setLoadFailed(false);
    try {
      // 编辑页离开时可能还有保存没完成，等它完成，“当前草稿”才是最新的
      await draftSaver.flush(id);
      const [items, node] = await Promise.all([
        getNodeReleaseList({ kb_id, node_id: id }),
        getApiV1NodeDetail({ id, kb_id }) as Promise<NodeDraftDetail>,
      ]);
      requestedRef.current = new Set();
      setDetails({});
      setList(items || []);
      setDraft(node);
      setSelectedId(prev =>
        prev && items?.some(item => item.id === prev)
          ? prev
          : (items?.[0]?.id ?? ''),
      );
    } catch {
      setLoadFailed(true);
    } finally {
      setLoading(false);
    }
  }, [id, kb_id, enabled, draftSaver]);

  useEffect(() => {
    load();
  }, [load]);

  const loadDetail = useCallback(
    (versionId: string, retry = false) => {
      if (!versionId || (!retry && requestedRef.current.has(versionId))) {
        return;
      }
      requestedRef.current.add(versionId);
      setDetails(prev => ({
        ...prev,
        [versionId]: { loading: true, failed: false },
      }));
      getNodeReleaseDetail({ kb_id, node_id: id, id: versionId })
        .then(data => {
          setDetails(prev => ({
            ...prev,
            [versionId]: { data, loading: false, failed: false },
          }));
        })
        .catch(() => {
          requestedRef.current.delete(versionId);
          setDetails(prev => ({
            ...prev,
            [versionId]: { loading: false, failed: true },
          }));
        });
    },
    [id, kb_id],
  );

  const pair = comparePair(list, selectedId, compare, pickedId);

  // 选中的版本，以及对比要用到的另一个版本
  useEffect(() => {
    loadDetail(selectedId);
    if (pair.kind === 'versions') {
      loadDetail(pair.older);
      loadDetail(pair.newer);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedId, compare, pickedId, list, loadDetail]);

  const selected = list.find(item => item.id === selectedId);
  const selectedDetail = details[selectedId];
  const latestId = list[0]?.id;
  const draftUnpublished =
    !!draft && draft.status !== DomainNodeStatus.NodeStatusPublished;
  const restoreDisabledReason = !selectedDetail?.data
    ? '版本加载中'
    : !draft?.version
      ? '当前草稿加载失败'
      : sameAsDraft(selectedDetail.data, draft)
        ? '与当前草稿相同'
        : '';

  const restore = async () => {
    const version = selectedDetail?.data;
    if (!version || !draft?.version) return;
    setRestoring(true);
    try {
      const res = await restoreDraftFromRelease({
        kb_id,
        node_id: id,
        release_id: version.id,
        base_version: draft.version,
      });
      setConfirmOpen(false);
      message.success(restoreSuccessMessage(res?.snapshot_id ?? 0));
      close();
    } catch (err) {
      if (isDraftConflict(err)) {
        // 打开页面后草稿被别人（或其他标签页）改了：先看最新的，再决定
        setConfirmOpen(false);
        message.warning('当前草稿刚被修改过，已重新加载，请确认后再还原');
        load();
      }
      // 其他错误已由请求层提示
    } finally {
      setRestoring(false);
    }
  };

  const renderFailed = (text: string, onRetry: () => void) => (
    <Stack alignItems='center' gap={2} sx={{ py: 10 }}>
      <Box sx={{ color: 'text.tertiary' }}>{text}</Box>
      <Button variant='outlined' size='small' onClick={onRetry}>
        重试
      </Button>
    </Stack>
  );

  const renderSpinner = () => (
    <Stack alignItems='center' sx={{ py: 10 }}>
      <CircularProgress />
    </Stack>
  );

  /** 标题、图标、摘要的变化（正文由 VersionDiff 对比） */
  const renderMetaChanges = (
    older: { name?: string; meta?: NodeReleaseDetail['meta'] },
    newer: { name?: string; meta?: NodeReleaseDetail['meta'] },
  ) =>
    metaChanges(older, newer).map(row => (
      <Box key={row.label} sx={{ mb: 1, fontSize: 14 }}>
        {row.label}：
        <Box
          component='span'
          sx={{ textDecoration: 'line-through', color: 'error.main' }}
        >
          {row.from}
        </Box>{' '}
        →{' '}
        <Box component='span' sx={{ color: 'success.main' }}>
          {row.to}
        </Box>
      </Box>
    ));

  const renderBody = (version: NodeReleaseDetail) => {
    if (pair.kind === 'none') {
      return (
        <>
          {pair.reason && (
            <Box sx={{ mb: 2, fontSize: 12, color: 'text.tertiary' }}>
              {pair.reason}，下面只显示这个版本
            </Box>
          )}
          <VersionDiff
            newContent={version.content}
            newContentType={version.meta?.content_type}
          />
        </>
      );
    }
    if (pair.kind === 'draft') {
      if (!draft) return null;
      return (
        <>
          {renderMetaChanges(version, draft)}
          <Box sx={{ mb: 1, fontSize: 12, color: 'text.tertiary' }}>
            以这个版本为基准：标红删除线为当前草稿中已没有的部分，标绿为当前草稿新增的部分
          </Box>
          <VersionDiff
            oldContent={version.content}
            oldContentType={version.meta?.content_type}
            newContent={draft.content || ''}
            newContentType={draft.meta?.content_type}
            oldTitle='这个版本'
            newTitle='当前草稿'
          />
        </>
      );
    }
    const older = details[pair.older];
    const newer = details[pair.newer];
    if (older?.failed || newer?.failed) {
      return renderFailed('对比的版本加载失败', () => {
        if (older?.failed) loadDetail(pair.older, true);
        if (newer?.failed) loadDetail(pair.newer, true);
      });
    }
    if (!older?.data || !newer?.data) return renderSpinner();
    const olderItem = list.find(item => item.id === pair.older);
    const newerItem = list.find(item => item.id === pair.newer);
    return (
      <>
        {renderMetaChanges(older.data, newer.data)}
        <Box sx={{ mb: 1, fontSize: 12, color: 'text.tertiary' }}>
          以较早的版本（{olderItem ? versionLabel(olderItem) : ''}
          ）为基准：标红删除线为较新版本（
          {newerItem ? versionLabel(newerItem) : ''}
          ）中已没有的部分，标绿为新增的部分
        </Box>
        <VersionDiff
          oldContent={older.data.content}
          oldContentType={older.data.meta?.content_type}
          newContent={newer.data.content}
          newContentType={newer.data.meta?.content_type}
          oldTitle='较早的版本'
          newTitle='较新的版本'
        />
      </>
    );
  };

  const renderVersion = () => {
    if (!selected) return null;
    if (!selectedDetail || selectedDetail.loading) return renderSpinner();
    if (selectedDetail.failed || !selectedDetail.data) {
      return renderFailed('这个版本加载失败', () =>
        loadDetail(selectedId, true),
      );
    }
    const version = selectedDetail.data;
    return (
      <>
        <Stack direction='row' alignItems='center' gap={1} sx={{ mb: 2 }}>
          {version.meta?.emoji && (
            <EmojiPicker
              readOnly
              type={2}
              sx={{ flexShrink: 0, width: 36, height: 36 }}
              iconSx={{ fontSize: 28 }}
              value={version.meta.emoji}
            />
          )}
          <Box sx={{ fontSize: 28, fontWeight: 'bold' }}>
            {version.name || '（无标题）'}
          </Box>
        </Stack>
        <Stack
          direction='row'
          flexWrap='wrap'
          alignItems='center'
          gap={2}
          sx={{ mb: 2, fontSize: 12, color: 'text.tertiary' }}
        >
          <Box>
            由 {version.publisher_account || '未知用户'} 发布于{' '}
            {formatTime(version.updated_at)}
          </Box>
          {version.editor_account && (
            <Box>最后编辑：{version.editor_account}</Box>
          )}
          <Box>
            {selected.release_name
              ? `版本号：${selected.release_name}`
              : '未记录版本号'}
            {shownReleaseMessage(selected) &&
              ` · 版本描述：${shownReleaseMessage(selected)}`}
          </Box>
        </Stack>
        {(version.meta?.summary?.length ?? 0) > 0 && (
          <Box
            sx={{
              fontSize: 14,
              border: '1px solid',
              borderColor: 'divider',
              borderRadius: '10px',
              p: 2,
              mb: 3,
            }}
          >
            <Box sx={{ fontWeight: 'bold', mb: 1 }}>内容摘要</Box>
            <Box sx={{ color: 'text.tertiary' }}>{version.meta?.summary}</Box>
          </Box>
        )}
        <Stack
          direction='row'
          alignItems='center'
          justifyContent='space-between'
          flexWrap='wrap'
          gap={2}
          sx={{ mb: 3 }}
        >
          <Stack direction='row' alignItems='center' gap={1}>
            <Select
              size='small'
              value={compare}
              onChange={e => setCompare(e.target.value as CompareMode)}
              sx={{ minWidth: 160, fontSize: 14 }}
            >
              {COMPARE_OPTIONS.map(option => (
                <MenuItem key={option.value} value={option.value}>
                  {option.label}
                </MenuItem>
              ))}
            </Select>
            {compare === 'pick' && (
              <Select
                size='small'
                displayEmpty
                value={pickedId}
                onChange={e => setPickedId(e.target.value)}
                sx={{ minWidth: 220, maxWidth: 320, fontSize: 14 }}
                renderValue={value =>
                  value
                    ? versionLabel(
                        list.find(item => item.id === value) || list[0],
                      )
                    : '选择要对比的版本'
                }
              >
                {list
                  .filter(item => item.id !== selectedId)
                  .map(item => (
                    <MenuItem key={item.id} value={item.id}>
                      {versionLabel(item)}
                      {item.release_name &&
                        `（发布于 ${formatTime(item.updated_at)}）`}
                    </MenuItem>
                  ))}
              </Select>
            )}
          </Stack>
          <Button
            variant='contained'
            size='small'
            disabled={!!restoreDisabledReason}
            onClick={() => setConfirmOpen(true)}
          >
            {restoreDisabledReason === '与当前草稿相同'
              ? '与当前草稿相同'
              : '还原到草稿'}
          </Button>
        </Stack>
        {renderBody(version)}
      </>
    );
  };

  /**
   * 确认框里说明被替换的草稿哪些能找回：草稿记录只保存标题和正文（有保留
   * 期限），图标和摘要不保存，会被覆盖的旧值列出来方便先记下
   */
  const renderRestoreKeeps = () => {
    const version = selectedDetail?.data;
    if (!version || !draft) return null;
    const losses = restoreLosses(version, draft);
    return (
      <>
        <Box>
          {sameContentAsDraft(version, draft)
            ? '标题和正文与当前草稿相同，这次不会生成草稿记录。'
            : `当前草稿的标题和正文会先存入“草稿记录”，需要时可以找回（${DRAFT_RECORD_LIMITS}）。`}
          草稿记录不保存图标和摘要。
        </Box>
        {losses.length > 0 && (
          <Box
            sx={{
              mt: 1,
              p: 1.5,
              borderRadius: 1,
              bgcolor: alpha(theme.palette.warning.main, 0.05),
            }}
          >
            <Box sx={{ color: 'warning.main' }}>
              当前草稿的这些内容会被覆盖，还原后找不回，需要的话请先记下：
            </Box>
            {losses.map(loss => (
              <Box
                key={loss.label}
                sx={{
                  wordBreak: 'break-all',
                  whiteSpace: 'pre-wrap',
                  maxHeight: 120,
                  overflow: 'auto',
                }}
              >
                {loss.label}：{loss.value}
              </Box>
            ))}
          </Box>
        )}
      </>
    );
  };

  const renderMain = () => {
    if (!enabled) {
      return (
        <Stack alignItems='center' sx={{ py: 10, color: 'text.tertiary' }}>
          历史版本暂不可用
        </Stack>
      );
    }
    if (loading) return renderSpinner();
    if (loadFailed) return renderFailed('历史版本加载失败', load);
    if (list.length === 0) {
      return (
        <Stack alignItems='center' sx={{ py: 10, color: 'text.tertiary' }}>
          <Box>这篇文档还没有发布过，没有历史版本</Box>
          <Box sx={{ fontSize: 12, mt: 1 }}>
            每次发布会自动保存一个版本；还没发布的修改可以在“草稿记录”里查看
          </Box>
        </Stack>
      );
    }
    return renderVersion();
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
          历史版本
          <Box
            component='span'
            sx={{ ml: 1, fontSize: 12, color: 'text.tertiary' }}
          >
            已发布的版本
            {draft?.name ? ` · ${draft.name}` : ''}
          </Box>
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
        <Box sx={{ p: 1.5, fontSize: 12, color: 'text.tertiary' }}>
          每次发布自动保存的版本，全部保留。
          {draftUnpublished && (
            <Box component='span' sx={{ color: 'warning.main' }}>
              当前草稿有未发布的修改，
            </Box>
          )}
          还没发布的修改见
          <Box
            component='span'
            sx={{ color: 'primary.main', cursor: 'pointer', mx: 0.5 }}
            onClick={() => navigate(`/doc/editor/drafts/${id}`)}
          >
            草稿记录
          </Box>
          {list.length >= NODE_RELEASE_LIST_LIMIT &&
            `；这里只列出最近 ${NODE_RELEASE_LIST_LIMIT} 个版本`}
        </Box>
        <Divider sx={{ mb: 0.5 }} />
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
              <Stack direction='row' alignItems='center' gap={1}>
                <Ellipsis
                  sx={{
                    color: 'text.primary',
                    fontSize: 14,
                    flex: 1,
                    width: 0,
                  }}
                >
                  <Box
                    component='span'
                    sx={{ mr: 0.5, fontSize: 12, color: 'text.tertiary' }}
                  >
                    {item.release_name ? '版本号' : '未记录版本号'}
                  </Box>
                  {item.release_name}
                </Ellipsis>
                {item.id === latestId && (
                  <Box
                    sx={{
                      flexShrink: 0,
                      fontSize: 12,
                      color: 'success.main',
                      border: '1px solid',
                      borderColor: 'success.main',
                      borderRadius: '4px',
                      px: 0.5,
                      lineHeight: '18px',
                    }}
                  >
                    最新
                  </Box>
                )}
              </Stack>
              {shownReleaseMessage(item) && (
                <Ellipsis sx={{ fontSize: 13, color: 'text.tertiary' }}>
                  <Box component='span' sx={{ mr: 0.5, fontSize: 12 }}>
                    版本描述
                  </Box>
                  {shownReleaseMessage(item)}
                </Ellipsis>
              )}
              <Stack
                direction='row'
                alignItems='center'
                gap={1}
                sx={{ mt: 1, fontSize: 12, color: 'text.tertiary' }}
              >
                <Stack
                  direction='row'
                  alignItems='center'
                  gap={0.5}
                  sx={{
                    bgcolor: 'primary.main',
                    color: 'white',
                    borderRadius: '4px',
                    px: 0.5,
                    lineHeight: '18px',
                    flexShrink: 0,
                  }}
                >
                  <IconFabu sx={{ fontSize: 14 }} />
                  {item.publisher_account || '未知用户'}
                </Stack>
                <Box>发布于 {formatTime(item.updated_at)}</Box>
              </Stack>
            </Box>
            {idx !== list.length - 1 && <Divider sx={{ my: 0.5 }} />}
          </Fragment>
        ))}
      </Stack>
      <Modal
        title='把这个版本还原到草稿？'
        open={confirmOpen}
        okText='还原到草稿'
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
          {draftUnpublished
            ? '当前草稿有未发布的修改，会被这个版本替换'
            : '当前草稿会被这个版本替换'}
        </Stack>
        <Box sx={{ fontSize: 14, lineHeight: '24px' }}>
          <Box>
            标题、图标、摘要和正文恢复为“
            {selected ? versionLabel(selected) : ''}”时的内容。
          </Box>
          <Box>
            只改草稿，线上仍是现在发布的版本，重新发布后才会生效；文档的位置、栏目和权限不变。
          </Box>
          {renderRestoreKeeps()}
        </Box>
      </Modal>
    </Box>
  );
};

export default History;
