'use client';
import { EditorToolbar, UseTiptapReturn } from '@ctzhian/tiptap';
import EditorInsert from '@ctzhian/tiptap/dist/component/Toolbar/EditorInsert';
import type { MenuItem } from '@ctzhian/tiptap/dist/type';
import { Box, Stack } from '@mui/material';
import { cloneElement } from 'react';

interface ToolbarProps {
  editorRef: UseTiptapReturn;
  handleAiGenerate?: () => void;
}

/**
 * “插入”菜单里可以用的项。贡献文档不能上传文件，也不能内嵌新的页面和加流程图（审核时
 * 不能采纳），所以图片、视频、音频、附件、绘图、流程图、Bilibili 和 Iframe 不放出来。
 */
const INSERT_KEYS = new Set<MenuItem['key']>([
  'current-node',
  'emotion',
  'style',
  'blockquote',
  'flipGrid',
  'table',
  'highlight',
  'details',
  'separator',
  'programmer',
  'code',
  'math',
]);

const Toolbar = ({ editorRef, handleAiGenerate }: ToolbarProps) => {
  // 自带的“插入”不能配置菜单项：隐藏它，换成过滤后的
  const insert = editorRef.editor && EditorInsert({ editor: editorRef.editor });

  return (
    <Box
      sx={{
        width: 'auto',
        border: '1px solid',
        borderColor: 'divider',
        borderRadius: '10px',
        bgcolor: 'background.default',
        px: 0.5,
        mx: 1,
      }}
    >
      {insert && (
        <Stack
          direction='row'
          alignItems='center'
          justifyContent='center'
          sx={{
            // 工具栏最前面的两个：自带的“插入”和它后面的分隔线
            '.editor-toolbar > .MuiStack-root > :nth-child(-n + 2)': {
              display: 'none',
            },
          }}
        >
          {cloneElement(insert, {
            list: (insert.props.list as MenuItem[]).filter(item =>
              INSERT_KEYS.has(item.key),
            ),
          })}
          <EditorToolbar editor={editorRef.editor} />
        </Stack>
      )}
    </Box>
  );
};

export default Toolbar;
