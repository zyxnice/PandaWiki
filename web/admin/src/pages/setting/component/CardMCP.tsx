// "MCP 设置": this repository's MCP service (POST /api/mcp on the admin
// console domain), with which AI tools maintain document drafts. Shows its
// state and address and leads to the personal keys. Whether it is on is
// decided by the deployment (MCP_ENABLED), so there is no switch here.
import ShowText from '@/components/ShowText';
import { getMCPServiceStatus } from '@/request/mcpToken';
import {
  mcpEndpointURL,
  mcpServiceState,
  MCPServiceState,
} from '@/utils/mcpToken';
import { Box, Button, Chip, Stack } from '@mui/material';
import { useEffect, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { FormItem, SettingCardItem } from './Common';

const STATES = {
  loading: { label: '读取中', color: 'default', text: '' },
  on: { label: '已开启', color: 'success', text: '可以用密钥连接。' },
  off: {
    label: '已关闭',
    color: 'warning',
    text: '由部署配置关闭（MCP_ENABLED=false），密钥暂时不能使用；要开启请联系部署管理员。',
  },
  failed: {
    label: '读取失败',
    color: 'error',
    text: '没有读到服务状态，不代表服务已关闭。',
  },
} as const;

const CardMCP = () => {
  const navigate = useNavigate();
  const [state, setState] = useState<MCPServiceState>('loading');
  const [path, setPath] = useState<string>();

  const load = () => {
    setState('loading');
    getMCPServiceStatus()
      .then(res => {
        setState(mcpServiceState(res));
        setPath(res?.path);
      })
      .catch(() => setState('failed'));
  };

  useEffect(load, []);

  const { label, color, text } = STATES[state];

  return (
    <Box sx={{ width: '100%', maxWidth: 1000, margin: 'auto', pb: 4 }}>
      <SettingCardItem title='给维护人：编辑草稿'>
        <Box sx={{ fontSize: 14, color: 'text.secondary' }}>
          用 Claude Code、Codex 等 AI
          工具搜索、阅读、新建和修改文档草稿，发布仍在后台做。
        </Box>
        <FormItem label='服务状态'>
          <Stack
            direction='row'
            alignItems='center'
            flexWrap='wrap'
            gap={1}
            sx={{ flex: 1, minWidth: 0, fontSize: 14 }}
          >
            <Chip size='small' variant='outlined' label={label} color={color} />
            <Box>{text}</Box>
            {state === 'failed' && (
              <Button size='small' onClick={load}>
                重新读取
              </Button>
            )}
          </Stack>
        </FormItem>
        <FormItem label='服务地址'>
          <ShowText
            text={[mcpEndpointURL(window.location.origin, path)]}
            noEllipsis
            forceCopy
          />
        </FormItem>
        <FormItem label='连接密钥'>
          <Stack
            direction='row'
            alignItems='center'
            flexWrap='wrap'
            gap={1}
            sx={{ flex: 1, minWidth: 0, fontSize: 14 }}
          >
            <Button
              variant='contained'
              size='small'
              onClick={() => navigate('/mcp-keys')}
            >
              去创建密钥
            </Button>
            <Box>
              每个人在「我的 MCP 密钥」页创建自己的密钥
              {state === 'on'
                ? '，客户端配置方法也在那里。'
                : '；服务开启时，那里才显示客户端配置方法。'}
            </Box>
          </Stack>
        </FormItem>
      </SettingCardItem>
    </Box>
  );
};

export default CardMCP;
