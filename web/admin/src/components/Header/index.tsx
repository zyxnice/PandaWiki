import { getApiV1KnowledgeBaseDetail } from '@/request/KnowledgeBase';
import { useAppSelector, useAppDispatch } from '@/store';
import { setKbDetail } from '@/store/slices/config';
import { DraftBackup, getBrowserDraftBackup } from '@/utils/draftBackup';
import { closeFileSession } from '@/utils/fileSession';
import ErrorOutlineIcon from '@mui/icons-material/ErrorOutline';
import {
  Box,
  Button,
  Checkbox,
  FormControlLabel,
  IconButton,
  Stack,
  Tooltip,
} from '@mui/material';
import { message, Modal } from '@ctzhian/ui';
import { useEffect, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import System from '../System';
import Bread from './Bread';
import { IconDengchu } from '@panda-wiki/icons';

const Header = () => {
  const navigate = useNavigate();
  const { kb_id, user } = useAppSelector(state => state.config);
  const dispatch = useAppDispatch();
  const [wikiUrl, setWikiUrl] = useState<string>('');
  const [logoutConfirmOpen, setLogoutConfirmOpen] = useState(false);
  // documents with changes of this user never saved, kept in this browser
  const [unsavedBackups, setUnsavedBackups] = useState<DraftBackup[]>([]);
  const [clearBackups, setClearBackups] = useState(false);

  useEffect(() => {
    if (!logoutConfirmOpen) return;
    setClearBackups(false);
    getBrowserDraftBackup()
      .listForUser(user?.id || '')
      .then(setUnsavedBackups)
      .catch(() => setUnsavedBackups([]));
  }, [logoutConfirmOpen, user?.id]);

  useEffect(() => {
    if (kb_id) {
      getApiV1KnowledgeBaseDetail({ id: kb_id }).then(res => {
        dispatch(setKbDetail(res));
        if (res.access_settings?.base_url) {
          setWikiUrl(res.access_settings.base_url);
        } else {
          let defaultUrl: string = '';
          const host = res.access_settings?.hosts?.[0] || '';
          if (!host) return;

          if (
            res.access_settings?.ssl_ports &&
            res.access_settings?.ssl_ports.length > 0
          ) {
            defaultUrl = res.access_settings.ssl_ports.includes(443)
              ? `https://${host}`
              : `https://${host}:${res.access_settings.ssl_ports[0]}`;
          } else if (
            res.access_settings?.ports &&
            res.access_settings?.ports.length > 0
          ) {
            defaultUrl = res.access_settings.ports.includes(80)
              ? `http://${host}`
              : `http://${host}:${res.access_settings.ports[0]}`;
          }
          setWikiUrl(defaultUrl);
        }
      });
    }
  }, [kb_id]);

  return (
    <Stack
      direction={'row'}
      alignItems={'center'}
      justifyContent={'space-between'}
      sx={{
        minWidth: '900px',
        position: 'fixed',
        pl: '170px',
        py: 2,
        pr: 2,
        zIndex: 998,
        width: '100%',
        bgcolor: 'background.paper2',
      }}
    >
      <Bread />
      <Stack direction={'row'} alignItems={'center'} gap={2}>
        <Button
          size='small'
          variant='contained'
          color='dark'
          onClick={() => {
            if (wikiUrl) {
              window.open(wikiUrl, '_blank');
            }
          }}
        >
          访问 Wiki 网站
        </Button>
        <System />
        <Tooltip arrow title='退出登录'>
          <IconButton
            size='small'
            sx={{
              bgcolor: 'background.paper',
              width: '24px',
              height: '24px',
              '&:hover': {
                color: 'primary.main',
              },
            }}
            onClick={() => {
              setLogoutConfirmOpen(true);
            }}
          >
            <IconDengchu sx={{ fontSize: 18 }} />
          </IconButton>
        </Tooltip>
      </Stack>
      <Modal
        open={logoutConfirmOpen}
        onCancel={() => setLogoutConfirmOpen(false)}
        onOk={async () => {
          if (clearBackups && user?.id) {
            await getBrowserDraftBackup()
              .removeForUser(user.id)
              .catch(() => undefined);
          }
          message.success('退出登录成功，请重新登录');
          setTimeout(() => {
            closeFileSession();
            localStorage.removeItem('panda_wiki_token');
            navigate('/login');
          }, 1500);
        }}
        cancelButtonProps={{
          variant: 'outlined',
          sx: { '&:hover': { borderColor: 'grey.300' } },
        }}
        okButtonProps={{
          variant: 'contained',
          sx: {
            bgcolor: 'primary.main',
            '&:hover': { bgcolor: 'primary.dark' },
          },
        }}
        title={
          <Stack direction='column' gap={3}>
            <Stack direction='row' alignItems='center' gap={1}>
              <ErrorOutlineIcon sx={{ color: 'error.main', fontSize: 24 }} />
              <span style={{ fontWeight: 'bold' }}>确定要退出当前账号？</span>
            </Stack>
          </Stack>
        }
        transitionDuration={300}
      >
        {unsavedBackups.length > 0 && (
          <Box sx={{ fontSize: 14, lineHeight: 1.8 }}>
            <Box sx={{ color: 'warning.main' }}>
              这个浏览器里还有你 {unsavedBackups.length}{' '}
              篇文档的修改没有保存到服务器：
              {unsavedBackups
                .slice(0, 3)
                .map(b => `「${b.name || '无标题'}」`)
                .join('、')}
              {unsavedBackups.length > 3 ? ' 等' : ''}。
            </Box>
            退出后这些内容仍留在这个浏览器里（最多保留 7
            天），你重新登录并打开这些文档时可以恢复。如果这是共用电脑，请勾选下面的清除。
            <FormControlLabel
              sx={{ display: 'flex', mt: 1 }}
              control={
                <Checkbox
                  size='small'
                  checked={clearBackups}
                  onChange={e => setClearBackups(e.target.checked)}
                />
              }
              label={
                <Box sx={{ fontSize: 14 }}>
                  同时从这个浏览器清除（清除后无法找回）
                </Box>
              }
            />
          </Box>
        )}
      </Modal>
    </Stack>
  );
};

export default Header;
