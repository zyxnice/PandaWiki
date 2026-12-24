import { ITreeItem } from '@/api';
import Cascader from '@/components/Cascader';
import { useFeatureValueSupported } from '@/hooks';
import VersionPublish from '@/pages/release/components/VersionPublish';
import { copyNode } from '@/request/nodeAcl';
import { DomainCreateNodeReq, V1NodeDetailResp } from '@/request/types';
import { useAppSelector } from '@/store';
import { addOpacityToColor, getShortcutKeyText } from '@/utils';
import { copyWidenConfirmText } from '@/utils/nodeAcl';
import { runWithWidenConfirm } from '@/utils/widenConfirm';
import { Ellipsis, message } from '@ctzhian/ui';
import {
  Box,
  Button,
  IconButton,
  Skeleton,
  Stack,
  styled,
  Tooltip,
  useTheme,
} from '@mui/material';
import {
  IconBaocun,
  IconDaochu,
  IconGengduo,
  IconMuluzhankai,
} from '@panda-wiki/icons';
import dayjs from 'dayjs';
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { useNavigate, useOutletContext } from 'react-router-dom';
import { WrapContext } from '..';
import DocAddByCustomText from '../../component/DocAddByCustomText';
import DocDelete from '../../component/DocDelete';

interface HeaderProps {
  edit: boolean;
  detail: V1NodeDetailResp;
  updateDetail: (detail: V1NodeDetailResp) => void;
  /**
   * Saves title and body if they changed; explicit shows the result.
   * Resolves false when the save was refused or failed, or when somebody else
   * changed them (their text is loaded).
   */
  handleSave: (explicit: boolean) => Promise<boolean>;
  handleRename: (name: string, emoji: string) => Promise<boolean>;
  handleExport: (type: string) => void;
  /** unsaved changes that could not be saved (shown instead of the save time) */
  saveStatus?: { text: string; level: 'info' | 'warning' | 'error' } | null;
}

const Header = ({
  edit,
  detail,
  updateDetail,
  handleSave,
  handleRename,
  handleExport,
  saveStatus,
}: HeaderProps) => {
  const theme = useTheme();
  const navigate = useNavigate();
  const firstLoad = useRef(true);
  const [wikiUrl, setWikiUrl] = useState<string>('');
  const wikiUrlRef = useRef(wikiUrl);

  useEffect(() => {
    wikiUrlRef.current = wikiUrl;
  }, [wikiUrl]);

  const { kb_id, nav_id, kbList } = useAppSelector(state => state.config);

  const currentKb = useMemo(() => {
    return kbList?.find(item => item.id === kb_id);
  }, [kbList, kb_id]);

  const {
    catalogOpen,
    nodeDetail,
    setCatalogOpen,
    refreshCatalog,
    catalogData,
    currentDocRef,
    requestLeave,
  } = useOutletContext<WrapContext>();

  const [renameOpen, setRenameOpen] = useState(false);
  const [delOpen, setDelOpen] = useState(false);
  const [publishOpen, setPublishOpen] = useState(false);

  const [showSaveTip, setShowSaveTip] = useState(false);

  // the release history is implemented by this repository (see
  // IMPLEMENTED_FEATURES), not tied to the license edition
  const historyEnabled = useFeatureValueSupported('docVersionHistory');

  useEffect(() => {
    if (currentKb?.access_settings?.base_url) {
      setWikiUrl(currentKb.access_settings.base_url);
      return;
    }
    const host = currentKb?.access_settings?.hosts?.[0] || '';
    if (host === '') return;
    const { ssl_ports = [], ports = [] } = currentKb?.access_settings || {};

    if (ssl_ports) {
      if (ssl_ports.includes(443)) setWikiUrl(`https://${host}`);
      else if (ssl_ports.length > 0)
        setWikiUrl(`https://${host}:${ssl_ports[0]}`);
    } else if (ports) {
      if (ports.includes(80)) setWikiUrl(`http://${host}`);
      else if (ports.length > 0) setWikiUrl(`http://${host}:${ports[0]}`);
    }
  }, [currentKb]);

  const handlePublish = useCallback(async () => {
    const published = nodeDetail?.status === 2 && !edit;
    // publishing what is not saved (refused save: conflict dialog), or what
    // the user has not seen, is wrong
    if (!(await handleSave(false))) return;
    if (published) message.info('当前已是最新版本！');
    else setPublishOpen(true);
  }, [nodeDetail, edit, handleSave]);

  const handleDeleteAndNavigate = async () => {
    // 深度优先遍历树，按照目录顺序收集所有文档
    const collectDocs = (items: ITreeItem[]): ITreeItem[] => {
      const docs: ITreeItem[] = [];
      // 先对 items 按 order 排序，与 Catalog 渲染顺序保持一致
      const sortedItems = [...items].sort(
        (a, b) => (a.order ?? 0) - (b.order ?? 0),
      );
      sortedItems.forEach(item => {
        if (item.type === 2) {
          // 是文档，添加到列表
          docs.push(item);
        }
        if (item.children && item.children.length > 0) {
          // 递归处理子节点
          docs.push(...collectDocs(item.children));
        }
      });
      return docs;
    };

    // 使用删除前的原始数据查找下一个文档
    const allDocs = collectDocs(catalogData);

    // 找到下一个文档
    let nextDoc = null;
    if (allDocs.length > 0) {
      // 找到当前文档在列表中的索引
      const currentIndex = allDocs.findIndex(
        (doc: ITreeItem) => doc.id === detail.id,
      );

      if (currentIndex !== -1) {
        // 如果当前文档不是最后一个，选择下一个文档
        if (currentIndex < allDocs.length - 1) {
          nextDoc = allDocs[currentIndex + 1];
        }
        // 如果当前文档是最后一个但不是唯一的，选择前一个文档
        else if (allDocs.length > 1) {
          nextDoc = allDocs[currentIndex - 1];
        }
      }
    }

    // the document is gone: nothing of it is saved or kept any more
    await currentDocRef.current?.discard();

    // 刷新目录数据（删除后更新目录显示）
    await refreshCatalog();

    // 导航到下一个文档或首页
    if (nextDoc) {
      // 有其他文档，导航到下一个文档
      navigate(`/doc/editor/${nextDoc.id}`);
    } else {
      // 没有其他文档，回到首页
      navigate('/');
    }
  };

  // not useEffect: when a key takes longer than a second, updated_at changes
  // with every key (see the title in Catalog)
  useLayoutEffect(() => {
    if (nodeDetail?.updated_at && !firstLoad.current) {
      setShowSaveTip(true);
      setTimeout(() => {
        setShowSaveTip(false);
      }, 1500);
    }
    firstLoad.current = false;
  }, [nodeDetail?.updated_at]);

  return (
    <Box sx={{ p: 1 }}>
      <Stack
        direction={'row'}
        alignItems={'center'}
        gap={1}
        justifyContent={'space-between'}
        sx={{ height: '40px' }}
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
            <IconMuluzhankai
              sx={{
                fontSize: 24,
              }}
            />
          </Stack>
        )}
        {detail.meta?.content_type === 'md' && (
          <Box
            component={'span'}
            sx={{
              fontSize: 10,
              color: 'white',
              background: 'linear-gradient(135deg, #a8edea 0%, #fed6e3 100%)',
              px: 1,
              flexShrink: 0,
              fontWeight: '500',
              borderRadius: '4px',
              height: '20px',
              lineHeight: '20px',
              display: 'inline-block',
            }}
          >
            MD
          </Box>
        )}
        <Stack sx={{ width: 0, flex: 1 }}>
          {detail?.name ? (
            <Ellipsis sx={{ fontSize: 14, fontWeight: 'bold' }}>
              <Box
                component='span'
                sx={{ cursor: 'pointer' }}
                // onClick={() => setRenameOpen(true)}
              >
                {detail.name}
              </Box>
            </Ellipsis>
          ) : (
            <Skeleton variant='text' width={300} height={24} />
          )}
          <Stack
            direction={'row'}
            alignItems={'center'}
            gap={0.5}
            sx={{
              fontSize: 12,
              color: !saveStatus
                ? 'text.tertiary'
                : saveStatus.level === 'info'
                  ? 'text.secondary'
                  : `${saveStatus.level}.main`,
            }}
          >
            <IconBaocun sx={{ fontSize: 12 }} />
            {saveStatus ? (
              <Ellipsis sx={{ fontSize: 12 }}>{saveStatus.text}</Ellipsis>
            ) : showSaveTip ? (
              '已保存'
            ) : nodeDetail?.updated_at ? (
              dayjs(nodeDetail.updated_at).format('YYYY-MM-DD HH:mm:ss')
            ) : (
              <Skeleton variant='text' width={100} height={24} />
            )}
          </Stack>
        </Stack>
        <Stack direction={'row'} gap={1}>
          <Cascader
            list={[
              {
                key: 'copy',
                textSx: { flex: 1 },
                label: <StyledMenuSelect>创建副本</StyledMenuSelect>,
                onClick: () => {
                  if (kb_id) {
                    // copy_from: a copy of a document with its own
                    // permissions gets the same ones (otherwise it takes
                    // the folder's, like a new document); when that lets
                    // more people in than the original, confirm first
                    const req: DomainCreateNodeReq & { copy_from: string } = {
                      name: detail.name + ' [副本]',
                      content: detail.content,
                      kb_id,
                      nav_id: nav_id || detail.nav_id || '',
                      parent_id: detail.parent_id || undefined,
                      type: 2,
                      emoji: detail.meta?.emoji,
                      copy_from: detail.id || '',
                    };
                    runWithWidenConfirm(
                      confirm_widen => copyNode({ ...req, confirm_widen }),
                      copyWidenConfirmText,
                    ).then(({ done, value }) => {
                      if (!done || !value) return;
                      message.success('复制成功');
                      window.open(`/doc/editor/${value.id}`, '_blank');
                    });
                  }
                },
              },
              {
                key: 'front_doc',
                textSx: { flex: 1 },
                label: <StyledMenuSelect>前台查看</StyledMenuSelect>,
                onClick: () => {
                  if (detail.status !== 2 && !detail.publisher_id) {
                    message.warning('当前文档未发布，无法查看前台文档');
                    return;
                  }
                  window.open(
                    `${wikiUrlRef.current}/node/${detail.id}`,
                    '_blank',
                  );
                },
              },
              {
                key: 'version',
                textSx: { flex: 1 },
                label: (
                  <StyledMenuSelect disabled={!historyEnabled}>
                    历史版本
                    <StyledMenuHint>已发布的版本</StyledMenuHint>
                  </StyledMenuSelect>
                ),
                onClick: () => {
                  if (historyEnabled) {
                    requestLeave(() =>
                      navigate(`/doc/editor/history/${detail.id}`),
                    );
                  }
                },
              },
              {
                key: 'drafts',
                textSx: { flex: 1 },
                label: (
                  <StyledMenuSelect>
                    草稿记录
                    <StyledMenuHint>未发布的修改</StyledMenuHint>
                  </StyledMenuSelect>
                ),
                onClick: () => {
                  // saved first: the list then includes what is in the
                  // editor now
                  requestLeave(() =>
                    navigate(`/doc/editor/drafts/${detail.id}`),
                  );
                },
              },
              {
                key: 'rename',
                textSx: { flex: 1 },
                label: <StyledMenuSelect>重命名</StyledMenuSelect>,
                onClick: () => {
                  setRenameOpen(true);
                },
              },
              {
                key: 'delete',
                textSx: { flex: 1 },
                label: <StyledMenuSelect type='error'>删除</StyledMenuSelect>,
                onClick: () => {
                  setDelOpen(true);
                },
              },
            ]}
            context={
              <IconButton
                size='small'
                disabled={!detail.name}
                sx={{ flexShrink: 0 }}
              >
                <IconGengduo sx={{ fontSize: 14 }} />
              </IconButton>
            }
          />
          <Cascader
            list={[
              {
                key: 'html',
                label: (
                  <Stack
                    direction={'row'}
                    alignItems={'center'}
                    gap={1}
                    sx={{
                      fontSize: 14,
                      px: 2,
                      lineHeight: '40px',
                      height: 40,
                      width: 140,
                      borderRadius: '5px',
                      cursor: 'pointer',
                      ':hover': {
                        bgcolor: addOpacityToColor(
                          theme.palette.primary.main,
                          0.1,
                        ),
                      },
                    }}
                  >
                    导出 HTML
                  </Stack>
                ),
                onClick: () => handleExport('html'),
              },
              {
                key: 'md',
                label: (
                  <Stack
                    direction={'row'}
                    alignItems={'center'}
                    gap={1}
                    sx={{
                      fontSize: 14,
                      px: 2,
                      lineHeight: '40px',
                      height: 40,
                      width: 140,
                      borderRadius: '5px',
                      cursor: 'pointer',
                      ':hover': {
                        bgcolor: addOpacityToColor(
                          theme.palette.primary.main,
                          0.1,
                        ),
                      },
                    }}
                  >
                    导出 Markdown
                  </Stack>
                ),
                onClick: () => handleExport('md'),
              },
            ]}
            context={
              <Button
                size='small'
                variant='outlined'
                disabled={!detail.name}
                startIcon={<IconDaochu sx={{ fontSize: 14 }} />}
              >
                导出
              </Button>
            }
          />
          <Cascader
            list={[
              {
                key: 'save',
                label: (
                  <Tooltip
                    title={<Box>{getShortcutKeyText(['ctrl', 's'])}</Box>}
                    placement='right'
                    arrow
                  >
                    <Stack
                      direction={'row'}
                      alignItems={'center'}
                      gap={1}
                      sx={{
                        fontSize: 14,
                        px: 2,
                        lineHeight: '40px',
                        height: 40,
                        width: 140,
                        borderRadius: '5px',
                        cursor: 'pointer',
                        ':hover': {
                          bgcolor: addOpacityToColor(
                            theme.palette.primary.main,
                            0.1,
                          ),
                        },
                      }}
                    >
                      保存
                    </Stack>
                  </Tooltip>
                ),
                onClick: () => handleSave(true),
              },
              {
                key: 'save_publish',
                label: (
                  <Stack
                    direction={'row'}
                    alignItems={'center'}
                    gap={1}
                    sx={{
                      fontSize: 14,
                      px: 2,
                      lineHeight: '40px',
                      height: 40,
                      width: 140,
                      borderRadius: '5px',
                      cursor: 'pointer',
                      ':hover': {
                        bgcolor: addOpacityToColor(
                          theme.palette.primary.main,
                          0.1,
                        ),
                      },
                    }}
                  >
                    保存并发布
                  </Stack>
                ),
                onClick: handlePublish,
              },
            ]}
            context={
              <Button
                size='small'
                variant='contained'
                disabled={!detail.name}
                startIcon={<IconBaocun sx={{ fontSize: 14 }} />}
              >
                保存
              </Button>
            }
          />
        </Stack>
      </Stack>
      <DocAddByCustomText
        type={detail.type}
        open={renameOpen}
        onClose={() => {
          setRenameOpen(false);
        }}
        data={detail}
        onSubmitEdit={value => handleRename(value.name, value.emoji)}
      />
      <VersionPublish
        open={publishOpen}
        defaultSelected={[detail.id!]}
        onClose={() => setPublishOpen(false)}
        // changed since the dialog was opened
        beforePublish={() => handleSave(false)}
        refresh={() =>
          updateDetail({
            status: 2,
          })
        }
      />
      <DocDelete
        open={delOpen}
        onClose={() => {
          setDelOpen(false);
        }}
        onDeleted={handleDeleteAndNavigate}
        data={[
          {
            ...detail,
            emoji: detail.meta?.emoji || '',
            parent_id: '',
            summary: detail.meta?.summary || '',
            position: 0,
            status: 1,
          },
        ]}
      />
    </Box>
  );
};

/** grey note after a menu label (tells the release history from the drafts) */
const StyledMenuHint = styled('span')(({ theme }) => ({
  marginLeft: theme.spacing(2),
  fontSize: 12,
  color: theme.palette.text.tertiary,
}));

const StyledMenuSelect = styled('div')<{
  disabled?: boolean;
  type?: 'default' | 'error';
}>(({ theme, disabled = false, type = 'default' }) => ({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between ',
  fontSize: 14,
  padding: theme.spacing(0, 2),
  lineHeight: '40px',
  height: 40,
  minWidth: 106,
  borderRadius: '5px',
  color: disabled
    ? theme.palette.text.secondary
    : type === 'error'
      ? theme.palette.error.main
      : theme.palette.text.primary,
  cursor: disabled ? 'not-allowed' : 'pointer',
  ':hover': {
    backgroundColor: disabled
      ? 'transparent'
      : type === 'error'
        ? addOpacityToColor(theme.palette.error.main, 0.1)
        : addOpacityToColor(theme.palette.primary.main, 0.1),
  },
}));

export default Header;
