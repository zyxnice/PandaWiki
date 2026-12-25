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
  CONTRIBUTE_SIDE_LABEL,
  contributeNotice,
  contributeSides,
  contributeTitle,
  submitterName,
  type ContributeSide,
} from '@/utils/contribute';
import type { DrawResult } from '@/utils/drawTime';
import { visible } from '@/utils/contributeSource';
import { isMarkdown } from '@/utils/versionDiff';
import { message, Modal } from '@ctzhian/ui';
import { Box, Button, CircularProgress, Stack, TextField } from '@mui/material';
import { IconWenjian } from '@panda-wiki/icons';
import dayjs from 'dayjs';
import { useCallback, useEffect, useRef, useState } from 'react';
import ContributeCheck from './ContributeCheck';
import ContributePreview from './ContributePreview';
import DocModal from './DocModal';
import SourceDiff from './SourceDiff';

interface ContributePreviewModalProps {
  open: boolean;
  row: ContributeItem | null;
  onClose: () => void;
  /** 审核生效后调用，用来刷新列表 */
  onHandled: () => void;
}

const formatTime = (value?: string | null) =>
  value ? dayjs(value).format('YYYY-MM-DD HH:mm:ss') : '';

const sourceTitle = (title: string, contentType?: string) =>
  `${title}（${isMarkdown(contentType) ? 'Markdown' : 'HTML'} 源代码）`;

/**
 * 一条贡献的查看和审核。默认显示“原文对照”：旧内容和提交内容的源代码，只作为
 * 文本显示。只有在这里显示过、并且查过没有新增图片和流程图等（ContributeCheck）的
 * 内容才能采纳：采纳时带上它的版本，后端核对。
 * “渲染预览”也要查过以后才能看：它会加载正文里的图片。采纳前必须看过一次，并且在 5 秒内
 * 全部画完：数量和字数的上限漏掉的写法，在这里拦住。页面因此卡死时，重新打开还能直接拒绝。
 * 看过预览这一步只由这个页面把关，直接调用采纳接口时服务端不检查。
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
  const [preview, setPreview] = useState(false);
  const [side, setSide] = useState<ContributeSide>();
  // “原文对照”显示过的内容的版本，以及还有没有没显示的部分
  const [shown, setShown] = useState({ version: '', hidden: false });
  const shownVersion = shown.version;
  // 查过没有新增图片、流程图等的内容，和其中链接的地址
  const [checked, setChecked] = useState<{
    detail: ContributeDetail;
    links: string[];
  } | null>(null);
  // 渲染预览画完没有
  const [drawn, setDrawn] = useState<{
    detail: ContributeDetail;
    result: DrawResult;
  } | null>(null);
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
    setPreview(false);
    setShown({ version: '', hidden: false });
    setChecked(null);
    setDrawn(null);
    try {
      const res = await getContributeDetail({ kb_id, id });
      setDetail(res);
      setSide(contributeSides(res)[0]);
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

  const onShown = useCallback(
    ({ ready, hidden }: { ready: boolean; hidden: boolean }) =>
      setShown({
        version: ready ? (detail?.content_version ?? '') : '',
        hidden,
      }),
    [detail],
  );
  const onPassed = useCallback(
    (links: string[]) => detail && setChecked({ detail, links }),
    [detail],
  );
  const passed = checked?.detail === detail ? checked : null;
  const onDrawn = useCallback(
    (result: DrawResult) =>
      detail &&
      setDrawn(last =>
        // 太慢的，再看一次也不改：第二次用上了前一次的结果，读者是第一次打开
        last?.detail === detail && last.result === 'slow'
          ? last
          : { detail, result },
      ),
    [detail],
  );
  const result = drawn?.detail === detail ? drawn?.result : undefined;
  /** 查过没有问题以后，还差什么才能采纳 */
  const notDrawn =
    result === 'slow'
      ? '这篇内容打开太慢，不能采纳，请拒绝，并请提交人拆分或简化'
      : result === 'failed'
        ? '渲染预览出错或没有画完，不能采纳'
        : result === 'done'
          ? ''
          : preview
            ? '正在渲染预览，全部画完才能采纳'
            : '采纳前请先看一次渲染预览';

  const approveChange = () =>
    audit(
      {
        status: 'approved',
        content_version: shownVersion,
        base_version: detail?.original_node?.version,
        overwrite: !!detail?.conflict,
      },
      '已采纳，内容已写入草稿，发布后才会上线',
    );

  const notice = detail ? contributeNotice(detail) : '';
  const sides = detail ? contributeSides(detail) : [];
  const compared = {
    draft: detail?.original_node?.content,
    base: detail?.base_content ?? undefined,
  };
  const old = side && compared[side];

  const viewButton = (
    label: string,
    active: boolean,
    show: () => void,
    disabled = false,
  ) => (
    <Button
      key={label}
      size='small'
      variant={active ? 'contained' : 'outlined'}
      disabled={disabled}
      onClick={show}
    >
      {label}
    </Button>
  );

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
            alignItems='center'
            sx={{ p: 3, pt: 1 }}
          >
            {detail?.status === 'pending' ? (
              <>
                {shown.hidden && canApprove(detail) && (
                  <Box
                    className='unread'
                    sx={{ fontSize: 13, color: 'warning.main' }}
                  >
                    原文对照里还有没显示的内容，采纳前请点开查看
                  </Box>
                )}
                {notDrawn && passed && canApprove(detail) && (
                  <Box
                    className='not-drawn'
                    sx={{
                      fontSize: 13,
                      color: result ? 'error.main' : 'warning.main',
                    }}
                  >
                    {notDrawn}
                  </Box>
                )}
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
                  disabled={
                    !canApprove(detail) ||
                    !shownVersion ||
                    !passed ||
                    !!notDrawn
                  }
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
              <Box>提交说明：{visible(detail.reason) || '-'}</Box>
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

            <ContributeCheck detail={detail} onPassed={onPassed} />

            <Stack
              direction='row'
              alignItems='center'
              gap={1}
              sx={{ fontSize: 24, fontWeight: 700, wordBreak: 'break-word' }}
            >
              {detail.meta.emoji || <IconWenjian />}{' '}
              {visible(contributeTitle(detail))}
            </Stack>
            <Stack direction='row' gap={1}>
              {viewButton('原文对照', !preview, () => setPreview(false))}
              {viewButton('渲染预览', preview, () => setPreview(true), !passed)}
              {!preview && sides.length > 1 && (
                <Stack direction='row' gap={1} sx={{ ml: 'auto' }}>
                  {sides.map(it =>
                    viewButton(
                      `和${CONTRIBUTE_SIDE_LABEL[it]}对照`,
                      side === it,
                      () => setSide(it),
                    ),
                  )}
                </Stack>
              )}
            </Stack>
            {/* contain：正文里不管写了什么样式，都不能显示到这个框外面 */}
            <Box sx={{ contain: 'paint' }}>
              {preview ? (
                <Box
                  sx={{ overflow: 'auto', maxHeight: 'calc(100vh - 460px)' }}
                >
                  <ContributePreview
                    content={detail.content}
                    markdown={isMarkdown(detail.meta.content_type)}
                    onDrawn={onDrawn}
                  />
                </Box>
              ) : (
                <SourceDiff
                  old={
                    side && old !== undefined
                      ? {
                          title: sourceTitle(
                            CONTRIBUTE_SIDE_LABEL[side],
                            side === 'draft'
                              ? detail.original_node?.meta.content_type
                              : detail.meta.content_type,
                          ),
                          content: old,
                        }
                      : undefined
                  }
                  now={{
                    title: sourceTitle('提交的内容', detail.meta.content_type),
                    content: detail.content,
                  }}
                  links={passed?.links}
                  onShown={onShown}
                />
              )}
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
          {shown.hidden && (
            <Box sx={{ mb: 1, color: 'warning.main' }}>
              原文对照里还有没显示的内容。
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
            { ...params, status: 'approved', content_version: shownVersion },
            '已采纳，已创建草稿文档，发布后才会上线',
          )
        }
      />
    </>
  );
};

export default ContributePreviewModal;
