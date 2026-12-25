import { copyText } from '@/utils';
import {
  addServerCommand,
  readerKeyVariable,
  saveKeyCommand,
  type AiTool,
  type AiToolOS,
} from '@/utils/readerMcp';
import { NewReaderKey } from '@/request/readerMcp';
import {
  Alert,
  Box,
  Button,
  Stack,
  ToggleButton,
  ToggleButtonGroup,
} from '@mui/material';
import { ReactNode, useState } from 'react';

const Hint = ({ children }: { children: ReactNode }) => (
  <Box sx={{ fontSize: 12, lineHeight: '20px', color: 'text.secondary' }}>
    {children}
  </Box>
);

const Copyable = ({
  text,
  label,
  onCopy,
}: {
  text: string;
  label: string;
  onCopy: () => void;
}) => (
  <Stack direction='row' alignItems='flex-start' gap={1}>
    <Box
      component='code'
      sx={{
        flex: 1,
        minWidth: 0,
        p: 1.5,
        fontSize: 12,
        lineHeight: '18px',
        fontFamily: 'monospace',
        color: 'text.primary',
        bgcolor: 'background.paper3',
        borderRadius: '6px',
        whiteSpace: 'pre-wrap',
        overflowWrap: 'anywhere',
      }}
    >
      {text}
    </Box>
    <Button size='small' aria-label={label} onClick={onCopy}>
      复制
    </Button>
  </Stack>
);

const Choice = <T extends string>({
  label,
  value,
  options,
  onChange,
}: {
  label: string;
  value: T;
  options: [T, string][];
  onChange: (value: T) => void;
}) => (
  <ToggleButtonGroup
    exclusive
    size='small'
    color='primary'
    aria-label={label}
    value={value}
    onChange={(_, chosen: T | null) => chosen && onChange(chosen)}
  >
    {options.map(([option, name]) => (
      <ToggleButton
        key={option}
        value={option}
        sx={{ px: 1.5, py: 0.5, textTransform: 'none' }}
      >
        {name}
      </ToggleButton>
    ))}
  </ToggleButtonGroup>
);

/**
 * 新建成功：密钥只显示这一次。管理员可以在页面里加统计代码，它能读到页面上的
 * 文字，所以这里只显示圆点，点「复制」才把密钥放进剪贴板；复制不了时才显示出来。
 */
const KeyCreated = ({
  created,
  url,
}: {
  created: NewReaderKey;
  url: string;
}) => {
  const [tool, setTool] = useState<AiTool>('claude');
  const [os, setOS] = useState<AiToolOS>(() =>
    /windows/i.test(navigator.userAgent) ? 'windows' : 'unix',
  );
  const [shown, setShown] = useState(false);
  const save = saveKeyCommand(os, created.kb_id);
  const add = addServerCommand(tool, url, created.kb_id);

  return (
    <Stack gap={2} sx={{ fontSize: 14 }}>
      <Alert severity='warning'>密钥只显示这一次，请现在保存。</Alert>
      <Copyable
        text={shown ? created.token : 'pwread_••••••••'}
        label='复制密钥'
        onCopy={() => copyText(created.token, undefined, () => setShown(true))}
      />
      <Hint>
        这是你个人的密钥，不要发给别人，不要写进代码仓库。别人用它看到的内容和你一样。
      </Hint>
      <Stack direction='row' flexWrap='wrap' gap={1}>
        <Choice
          label='AI 工具'
          value={tool}
          onChange={setTool}
          options={[
            ['claude', 'Claude Code'],
            ['codex', 'Codex'],
          ]}
        />
        <Choice
          label='电脑系统'
          value={os}
          onChange={setOS}
          options={[
            ['unix', 'Mac / Linux'],
            ['windows', 'Windows'],
          ]}
        />
      </Stack>
      <Stack gap={1}>
        <Box>1. 运行下面的命令，按提示粘贴密钥。</Box>
        <Copyable
          text={save}
          label='复制第 1 步的命令'
          onCopy={() => copyText(save)}
        />
        <Hint>
          {os === 'windows'
            ? '在 PowerShell 里运行，不要用命令提示符（CMD）。粘贴后显示一串 *；如果只有一个 *，改用鼠标右键粘贴。密钥保存在当前 Windows 用户的环境变量里。'
            : `粘贴后看不到内容，这是正常的。只对当前终端有效；想一直有效，用编辑器把 export ${readerKeyVariable(created.kb_id)}=密钥 写进 ~/.zshrc 或 ~/.bashrc，并确保这个文件只有自己能读。`}
        </Hint>
      </Stack>
      <Stack gap={1}>
        <Box>2. 运行下面的命令，添加知识库。</Box>
        <Copyable
          text={add}
          label='复制第 2 步的命令'
          onCopy={() => copyText(add)}
        />
        <Hint>这台电脑以前添加过这个知识库的，跳过这一步。</Hint>
      </Stack>
      <Stack gap={1}>
        <Box>3. 重新打开 AI 工具，试着问：“在知识库里找一下报销流程”。</Box>
        <Hint>
          {os === 'windows'
            ? '先关闭所有终端和编辑器再打开，否则读不到新的密钥。'
            : '要在第 1 步的那个终端里打开。'}
        </Hint>
      </Stack>
    </Stack>
  );
};

export default KeyCreated;
