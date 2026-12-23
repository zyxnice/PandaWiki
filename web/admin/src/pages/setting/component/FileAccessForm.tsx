import {
  getFileAccess,
  putFileAccess,
  type FileAccess,
  type FileAccessMode,
} from '@/request/fileAccess';
import { useAppSelector } from '@/store';
import {
  FILE_ACCESS_MODES,
  backfillText,
  canChooseFileMode,
  fileDenyReasonText,
} from '@/utils/fileAccess';
import { message } from '@ctzhian/ui';
import {
  Alert,
  Box,
  FormControlLabel,
  Link,
  Radio,
  RadioGroup,
  Stack,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableRow,
  styled,
} from '@mui/material';
import { useEffect, useState } from 'react';
import { FormItem, SettingCardItem } from './Common';

/** How often the progress is read again while older content is registered. */
const BACKFILL_POLL_MS = 10_000;

const StyledNote = styled('div')(({ theme }) => ({
  fontSize: 12,
  lineHeight: '20px',
  color: theme.palette.text.tertiary,
}));

/** Who may open the pictures and attachments of the documents. */
const FileAccessForm = () => {
  const { kb_id } = useAppSelector(state => state.config);
  const [access, setAccess] = useState<FileAccess | null>(null);
  // the mode chosen but not saved yet
  const [chosen, setChosen] = useState<FileAccessMode | null>(null);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!kb_id) return;
    let stale = false;
    setAccess(null);
    setChosen(null);
    getFileAccess({ kb_id }).then(
      res => {
        if (!stale) setAccess(res);
      },
      () => undefined,
    );
    return () => {
      stale = true;
    };
  }, [kb_id]);

  // the progress, and once it is done the documents it found
  const waiting = !!access?.supported && !access.backfill.done;
  useEffect(() => {
    if (!kb_id || !waiting) return;
    let stale = false;
    const timer = setInterval(() => {
      getFileAccess({ kb_id, brief: true })
        .then(res =>
          res.backfill.done
            ? getFileAccess({ kb_id })
            : { backfill: res.backfill },
        )
        .then(
          res => {
            if (!stale) setAccess(prev => prev && { ...prev, ...res });
          },
          () => undefined,
        );
    }, BACKFILL_POLL_MS);
    return () => {
      stale = true;
      clearInterval(timer);
    };
  }, [kb_id, waiting]);

  const save = () => {
    if (!kb_id || !chosen || saving) return;
    setSaving(true);
    putFileAccess({ kb_id, mode: chosen })
      .then(() => {
        message.success('保存成功');
        setAccess(prev => prev && { ...prev, mode: chosen });
        setChosen(null);
      })
      // the reason is shown by the request client
      .catch(() => undefined)
      .finally(() => setSaving(false));
  };

  if (!access) return null;

  const mode = chosen ?? access.mode;
  const pending = access.supported ? backfillText(access.backfill) : '';

  return (
    <SettingCardItem
      title='附件访问控制'
      isEdit={chosen !== null && chosen !== access.mode}
      onSubmit={save}
    >
      <FormItem label='图片和附件链接'>
        <RadioGroup
          row
          value={mode}
          onChange={e => setChosen(e.target.value as FileAccessMode)}
        >
          {FILE_ACCESS_MODES.map(item => (
            <FormControlLabel
              key={item.value}
              value={item.value}
              control={<Radio size='small' />}
              label={<Box sx={{ width: 100 }}>{item.label}</Box>}
              disabled={!canChooseFileMode(item.value, access)}
            />
          ))}
        </RadioGroup>
      </FormItem>
      <StyledNote>
        {FILE_ACCESS_MODES.find(item => item.value === mode)?.note}
        保存后立即生效，可以随时切回。
      </StyledNote>
      {!access.supported && (
        <Alert severity='info'>
          当前部署的附件由反向代理直接从对象存储读取，不经过 API
          服务，只能保持关闭。
        </Alert>
      )}
      {pending && <Alert severity='info'>{pending}</Alert>}
      {access.unusable.length > 0 && (
        <Alert severity='warning'>
          <Box>
            下面的文档引用了本知识库不能使用的文件（例如从其他知识库复制来的链接），强制模式下读者看不到这些文件。请在文档里重新上传。
          </Box>
          <Stack direction='row' flexWrap='wrap' columnGap={2}>
            {access.unusable.map(node => (
              <Link
                key={node.node_id}
                component='button'
                type='button'
                onClick={() =>
                  window.open(`/doc/editor/${node.node_id}`, '_blank')
                }
              >
                {node.name || '未命名文档'}（{node.files} 个文件）
              </Link>
            ))}
          </Stack>
        </Alert>
      )}
      {access.denied.length > 0 && (
        <Box>
          <StyledNote>
            近 7
            天的统计（“本来会被拦截”为观察期间放行的，“已拦截”为强制期间拒绝的）
          </StyledNote>
          <Table size='small' sx={{ width: 'auto', minWidth: 560 }}>
            <TableHead>
              <TableRow>
                <TableCell>原因</TableCell>
                <TableCell align='right'>本来会被拦截</TableCell>
                <TableCell align='right'>已拦截</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {access.denied.map(item => (
                <TableRow key={item.reason}>
                  <TableCell>{fileDenyReasonText(item.reason)}</TableCell>
                  <TableCell align='right'>{item.observed}</TableCell>
                  <TableCell align='right'>{item.refused}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </Box>
      )}
      {access.denied.length === 0 && access.mode !== 'off' && (
        <StyledNote>近 7 天没有被拦截（或本来会被拦截）的请求。</StyledNote>
      )}
    </SettingCardItem>
  );
};

export default FileAccessForm;
