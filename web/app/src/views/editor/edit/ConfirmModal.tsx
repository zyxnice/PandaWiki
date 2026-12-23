'use effect';
import { useBasePath } from '@/hooks';
import { getShareV1NodeList } from '@/request/ShareNode';
import {
  CONTRIBUTE_REASON_MAX,
  contributeFolders,
  type ContributeFolder,
} from '@/utils/contribute';
import { parseNodeListResponse } from '@/utils/tree';
import { Modal, message } from '@ctzhian/ui';
import {
  Autocomplete,
  Box,
  FormLabel,
  TextField,
  Typography,
  styled,
} from '@mui/material';
import { IconCorrection } from '@panda-wiki/icons';
import { useEffect, useRef, useState } from 'react';

interface ConfirmModalProps {
  open: boolean;
  /** 新增文档，可以选目录 */
  isNew: boolean;
  onCancel: () => void;
  /** 失败时 reject，弹窗保持打开 */
  onOk: (reason: string, token: string, parentId?: string) => Promise<void>;
}

const StyledInfoBox = styled(Box)(({ theme }) => ({
  display: 'flex',
  alignItems: 'flex-start',
  gap: theme.spacing(2),
  padding: theme.spacing(2),
  backgroundColor: theme.palette.background.paper2,
  borderRadius: theme.spacing(1.5),
  border: `1px solid ${theme.palette.divider}`,
  marginBottom: theme.spacing(2),
}));

const StyledIconBox = styled(Box)(({ theme }) => ({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  width: 40,
  height: 40,
  borderRadius: '50%',
  backgroundColor: theme.palette.primary.main,
  color: theme.palette.primary.contrastText,
  flexShrink: 0,
}));

const StyledContentBox = styled(Box)(({ theme }) => ({
  flex: 1,
  '& .title': {
    fontSize: 16,
    fontWeight: 600,
    color: theme.palette.text.primary,
    marginBottom: theme.spacing(0.5),
  },
  '& .description': {
    fontSize: 14,
    lineHeight: 1.5,
    color: theme.palette.text.secondary,
  },
}));

export const StyledFormLabel = styled(FormLabel)(({ theme }) => ({
  display: 'block',
  color: theme.palette.text.primary,
  fontSize: 14,
  fontWeight: 400,
  marginBottom: theme.spacing(1),
  [theme.breakpoints.down('sm')]: {
    fontSize: 14,
  },
}));

const ConfirmModal = ({ open, isNew, onCancel, onOk }: ConfirmModalProps) => {
  const basePath = useBasePath();
  const [reason, setReason] = useState('');
  const [reasonError, setReasonError] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const busy = useRef(false);
  const [folders, setFolders] = useState<ContributeFolder[]>([]);
  const [foldersFailed, setFoldersFailed] = useState(false);
  const [folder, setFolder] = useState<ContributeFolder | null>(null);

  useEffect(() => {
    setReason('');
    setReasonError(false);
  }, [open]);

  useEffect(() => {
    // 验证码的 wasm 用站内文件，不从公网 CDN 加载
    window.CAP_CUSTOM_WASM_URL =
      window.location.origin + `${basePath}/cap@0.0.6/cap_wasm.min.js`;
  }, [basePath]);

  useEffect(() => {
    if (!open || !isNew) return;
    // 正文已经写好，登录过期也不能跳走：当作目录加载失败，提交时再提示登录
    getShareV1NodeList({ isAlert: false, redirectOn401: false })
      .then(res => {
        const { navList, navDataMap } = parseNodeListResponse(res);
        setFolders(contributeFolders(navList, navDataMap));
        setFoldersFailed(false);
      })
      .catch(() => setFoldersFailed(true));
  }, [open, isNew]);

  const submit = async () => {
    let token = '';
    const Cap = (await import(`@cap.js/widget`)).default;
    const cap = new Cap({
      apiEndpoint: `${basePath}/share/v1/captcha/`,
    });
    try {
      const solution = await cap.solve();
      token = solution.token;
    } catch (error) {
      message.error('验证失败');
      return;
    }
    try {
      await onOk(reason.trim(), token, folder?.id);
    } catch {
      // 原因已经提示过；弹窗不关，内容和说明都保留
    }
  };

  const handleOk = async () => {
    // 按钮变成加载中之前又点了一下：各自验证完再发，第一次已经提交成功的话，
    // 第二次会被当成有意再提交一条
    if (busy.current) return;
    if (!reason.trim()) {
      setReasonError(true);
      return;
    }
    busy.current = true;
    setSubmitting(true);
    try {
      await submit();
    } finally {
      busy.current = false;
      setSubmitting(false);
    }
  };

  return (
    <Modal
      open={open}
      onCancel={onCancel}
      title='确认提交'
      okText='提交'
      okButtonProps={{ loading: submitting }}
      onOk={handleOk}
    >
      <StyledInfoBox>
        <StyledIconBox>
          <IconCorrection sx={{ fontSize: 20 }} />
        </StyledIconBox>
        <StyledContentBox>
          <Typography className='title'>文档贡献流程</Typography>
          <Typography className='description'>
            提交后进入审核，审核通过并由管理员发布后才会在前台展示，感谢你的贡献。
          </Typography>
        </StyledContentBox>
      </StyledInfoBox>

      {isNew && (
        <Box sx={{ mb: 2 }}>
          <StyledFormLabel>所在目录</StyledFormLabel>
          <Autocomplete
            size='small'
            options={folders}
            value={folder}
            onChange={(_, value) => setFolder(value)}
            getOptionKey={option => option.id}
            isOptionEqualToValue={(option, value) => option.id === value.id}
            noOptionsText='没有可选的目录'
            renderInput={params => (
              <TextField
                {...params}
                placeholder='不选则由审核人决定'
                helperText={
                  foldersFailed ? '目录加载失败，可以不选，由审核人决定' : ''
                }
              />
            )}
          />
        </Box>
      )}

      <StyledFormLabel required>更新说明</StyledFormLabel>
      <TextField
        fullWidth
        multiline
        rows={3}
        placeholder='请输入更新说明，帮助审核人员更好地理解您的修改...'
        value={reason}
        helperText={reasonError ? '请输入更新说明' : ''}
        error={reasonError}
        onChange={e => setReason(e.target.value)}
        slotProps={{ htmlInput: { maxLength: CONTRIBUTE_REASON_MAX } }}
        sx={{
          '& .MuiOutlinedInput-root': {
            borderRadius: 2,
          },
        }}
      />
    </Modal>
  );
};

export default ConfirmModal;
