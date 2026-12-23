import VersionDiff from '@/components/VersionDiff';
import {
  auditContribute,
  getContributeDetail,
  type ContributeAuditReq,
  type ContributeDetail,
  type ContributeItem,
} from '@/request/contribute';
import { isDraftConflict } from '@/request/nodeDraft';
import { useAppSelector } from '@/store';
import {
  AUDIT_REASON_MAX,
  canApprove,
  CONTRIBUTE_VIEW_LABEL,
  contributeNotice,
  contributeTitle,
  contributeViews,
  submitterName,
  type ContributeView,
} from '@/utils/contribute';
import { message, Modal } from '@ctzhian/ui';
import { Box, Button, CircularProgress, Stack, TextField } from '@mui/material';
import { IconWenjian } from '@panda-wiki/icons';
import dayjs from 'dayjs';
import { useCallback, useEffect, useRef, useState } from 'react';
import DocModal from './DocModal';

interface ContributePreviewModalProps {
  open: boolean;
  row: ContributeItem | null;
  onClose: () => void;
  /** 审核生效后调用，用来刷新列表 */
  onHandled: () => void;
}

const formatTime = (value?: string | null) =>
  value ? dayjs(value).format('YYYY-MM-DD HH:mm:ss') : '';

/**
 * 一条贡献的查看和审核。正文只通过 VersionDiff 显示（和历史版本、草稿记录
 * 相同），不直接插入页面；审核时不向正文里的链接指向的网站发请求，链接后面
 * 写出地址，流程图只显示源代码。
 */
const ContributePreviewModal = ({
  open,
  row,
  onClose,
  onHandled,
}: ContributePreviewModalProps) => {
  const { kb_id = '' } = useAppSelector(state => state.config);
  const [detail, setDetail] = useState<ContributeDetail | null>(null);
  const [failed, setFailed] = useState(false);
  const [view, setView] = useState<ContributeView>('draft');
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [rejectOpen, setRejectOpen] = useState(false);
  const [docModalOpen, setDocModalOpen] = useState(false);
  const [reason, setReason] = useState('');
  const [submitting, setSubmitting] = useState(false);
  // 按钮变灰要等下一次渲染，连点两下时靠它只发一次
  const busyRef = useRef(false);
  const id = row?.id;

  const load = useCallback(async () => {
    if (!id || !kb_id) return;
    setFailed(false);
    setDetail(null);
    try {
      const res = await getContributeDetail({ kb_id, id });
      setDetail(res);
      setView(contributeViews(res)[0]);
    } catch {
      setFailed(true);
    }
  }, [id, kb_id]);

  useEffect(() => {
    if (!open) return;
    setConfirmOpen(false);
    setRejectOpen(false);
    setDocModalOpen(false);
    setReason('');
    load();
  }, [open, load]);

  const audit = async (
    req: Omit<ContributeAuditReq, 'kb_id' | 'id'>,
    success: string,
  ) => {
    if (!detail || busyRef.current) return;
    busyRef.current = true;
    setSubmitting(true);
    try {
      await auditContribute({ ...req, kb_id, id: detail.id });
      message.success(success);
      onClose();
    } catch (err) {
      // 其他错误请求封装已提示
      if (isDraftConflict(err)) {
        message.warning('原文刚刚又被修改过，已重新加载，请重新对比');
      }
      load();
    } finally {
      busyRef.current = false;
      setSubmitting(false);
      setConfirmOpen(false);
      setRejectOpen(false);
      setDocModalOpen(false);
      onHandled();
    }
  };

  const approveChange = () =>
    audit(
      {
        status: 'approved',
        base_version: detail?.original_node?.version,
        overwrite: !!detail?.conflict,
      },
      '已采纳，内容已写入草稿，发布后才会上线',
    );

  const views = detail ? contributeViews(detail) : [];
  const notice = detail ? contributeNotice(detail) : '';
  const original = detail?.original_node;

  const renderContent = () => {
    if (!detail) return null;
    const contribution = {
      newContent: detail.content,
      newContentType: detail.meta.content_type,
      newTitle: '提交的内容',
    };
    switch (view) {
      case 'draft':
        return (
          <VersionDiff
            {...contribution}
            unreviewed
            oldContent={original?.content ?? ''}
            oldContentType={
              original ? original.meta.content_type : detail.meta.content_type
            }
            oldTitle='当前草稿'
          />
        );
      case 'base':
        return (
          <VersionDiff
            {...contribution}
            unreviewed
            oldContent={detail.base_content ?? ''}
            oldContentType={detail.meta.content_type}
            oldTitle='提交时的原文'
          />
        );
      case 'original':
        return (
          <VersionDiff
            unreviewed
            newContent={original?.content ?? ''}
            newContentType={original?.meta.content_type}
          />
        );
      default:
        return <VersionDiff {...contribution} unreviewed />;
    }
  };

  return (
    <>
      <Modal
        open={open}
        onCancel={onClose}
        width={1200}
        title={
          <Stack direction='row' alignItems='center' gap={2}>
            <Box>
              来自 {row ? submitterName(row) : ''} 的
              {row?.type === 'add' ? '新增' : '修改'}
            </Box>
            <Box sx={{ fontSize: 14, color: 'text.tertiary', fontWeight: 400 }}>
              {formatTime(row?.created_at)}
            </Box>
          </Stack>
        }
        footer={
          <Stack
            direction='row'
            gap={1}
            justifyContent='flex-end'
            sx={{ p: 3, pt: 1 }}
          >
            {detail?.status === 'pending' ? (
              <>
                <Button
                  size='small'
                  variant='outlined'
                  color='error'
                  onClick={() => setRejectOpen(true)}
                >
                  拒绝
                </Button>
                <Button
                  size='small'
                  variant='contained'
                  disabled={!canApprove(detail)}
                  onClick={() =>
                    detail.type === 'add'
                      ? setDocModalOpen(true)
                      : setConfirmOpen(true)
                  }
                >
                  采纳
                </Button>
              </>
            ) : (
              <Button onClick={onClose} size='small' variant='contained'>
                关闭
              </Button>
            )}
          </Stack>
        }
      >
        {!detail ? (
          <Stack
            alignItems='center'
            justifyContent='center'
            gap={2}
            sx={{ height: 240, fontSize: 14, color: 'text.tertiary' }}
          >
            {failed ? (
              <>
                加载失败
                <Button size='small' variant='outlined' onClick={load}>
                  重试
                </Button>
              </>
            ) : (
              <CircularProgress size={24} />
            )}
          </Stack>
        ) : (
          <Stack gap={2}>
            <Stack
              gap={0.5}
              sx={{
                bgcolor: 'background.paper2',
                p: 1.5,
                borderRadius: '10px',
                fontSize: 14,
                color: 'text.tertiary',
                wordBreak: 'break-word',
              }}
            >
              <Box>提交说明：{detail.reason || '-'}</Box>
              {detail.type === 'add' && (
                <Box>
                  提交人选择的目录：
                  {!detail.parent
                    ? '未选择'
                    : detail.parent.deleted
                      ? '已删除'
                      : detail.parent.name}
                </Box>
              )}
              {detail.status !== 'pending' && (
                <Box>
                  {detail.audit_account || '已删除的用户'} 于{' '}
                  {formatTime(detail.audit_time)}{' '}
                  {detail.status === 'approved' ? '采纳' : '拒绝'}
                </Box>
              )}
              {detail.status === 'rejected' && (
                <Box>拒绝理由：{detail.audit_reason || '未填写'}</Box>
              )}
            </Stack>

            {notice && (
              <Box
                sx={{
                  px: 1.5,
                  py: 1,
                  borderRadius: 1,
                  fontSize: 14,
                  color: 'warning.main',
                  bgcolor: 'action.hover',
                }}
              >
                {notice}
              </Box>
            )}

            {views.length > 1 && (
              <Stack direction='row' gap={1}>
                {views.map(item => (
                  <Button
                    key={item}
                    size='small'
                    variant={view === item ? 'contained' : 'outlined'}
                    onClick={() => setView(item)}
                  >
                    {CONTRIBUTE_VIEW_LABEL[item]}
                  </Button>
                ))}
              </Stack>
            )}

            <Stack
              direction='row'
              alignItems='center'
              gap={1}
              sx={{ fontSize: 24, fontWeight: 700 }}
            >
              {detail.meta.emoji || <IconWenjian />} {contributeTitle(detail)}
            </Stack>
            {/* contain：正文里不管写了什么样式，都不能显示到这个框外面 */}
            <Box
              sx={{
                overflow: 'auto',
                maxHeight: 'calc(100vh - 460px)',
                contain: 'paint',
              }}
            >
              {renderContent()}
            </Box>
          </Stack>
        )}
      </Modal>

      <Modal
        title={detail?.conflict ? '覆盖当前草稿' : '采纳'}
        open={confirmOpen}
        onCancel={() => setConfirmOpen(false)}
        onOk={approveChange}
        okText={detail?.conflict ? '覆盖草稿' : '采纳'}
        okButtonProps={{
          loading: submitting,
          color: detail?.conflict ? 'error' : 'primary',
        }}
      >
        <Box sx={{ fontSize: 14 }}>
          {detail?.conflict && (
            <Box sx={{ mb: 1, color: 'error.main' }}>
              当前草稿和提交时依据的发布版本不同，采纳后当前草稿会被提交的内容整篇替换。
            </Box>
          )}
          只更新正文草稿，不会发布；被替换的草稿会存入草稿记录，可以还原。
        </Box>
      </Modal>

      <Modal
        title='拒绝'
        open={rejectOpen}
        onCancel={() => setRejectOpen(false)}
        onOk={() =>
          audit({ status: 'rejected', audit_reason: reason.trim() }, '已拒绝')
        }
        okText='拒绝'
        okButtonProps={{ loading: submitting, color: 'error' }}
      >
        <TextField
          fullWidth
          multiline
          rows={3}
          label='拒绝理由（选填，只在后台显示）'
          value={reason}
          onChange={e => setReason(e.target.value)}
          slotProps={{ htmlInput: { maxLength: AUDIT_REASON_MAX } }}
          sx={{ mt: 1 }}
        />
      </Modal>

      <DocModal
        open={docModalOpen}
        loading={submitting}
        defaultNavId={detail?.parent?.nav_id}
        defaultParentId={detail?.parent?.id}
        onClose={() => setDocModalOpen(false)}
        onOk={params =>
          audit(
            { ...params, status: 'approved' },
            '已采纳，已创建草稿文档，发布后才会上线',
          )
        }
      />
    </>
  );
};

export default ContributePreviewModal;
