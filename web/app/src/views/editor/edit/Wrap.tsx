'use client';
import Emoji from '@/components/emoji';
import { useBasePath } from '@/hooks/useBasePath';
import { V1NodeDetailResp } from '@/request/types';
import {
  Editor,
  EditorMarkdown,
  MarkdownEditorRef,
  TocList,
  useTiptap,
  UseTiptapReturn,
} from '@ctzhian/tiptap';
import { message } from '@ctzhian/ui';
import { Box, Stack, TextField } from '@mui/material';
import { IconAShijian2, IconZiti } from '@panda-wiki/icons';
import IconPageview1 from '@panda-wiki/icons/IconPageview1';
import dayjs from 'dayjs';
import { useParams, useSearchParams } from 'next/navigation';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
} from 'react';
import { useWrapContext } from '..';
import { additionsProblem } from './additionsProblem';
import AIGenerate from './AIGenerate';
import ConfirmModal from './ConfirmModal';
import Header from './Header';
import Toc from './Toc';
import Toolbar from './Toolbar';

const UPLOAD_UNSUPPORTED = '贡献文档暂不支持上传图片、附件和音视频';
const FORMULA_UNSUPPORTED = '投稿暂不支持新增或修改公式，请在正文里用文字说明';

interface WrapProps {
  detail: V1NodeDetailResp;
}

const Wrap = ({ detail: defaultDetail = {} }: WrapProps) => {
  const searchParams = useSearchParams();
  const contentType = searchParams.get('contentType') || 'html';
  const { nodeDetail, setNodeDetail, onSave } = useWrapContext();
  const { id } = useParams();
  const baseUrl = useBasePath();
  const markdownEditorRef = useRef<MarkdownEditorRef>(null);
  const [characterCount, setCharacterCount] = useState(0);
  const [headings, setHeadings] = useState<TocList>([]);
  const [fixedToc, setFixedToc] = useState(false);
  const [selectionText, setSelectionText] = useState('');
  const [aiGenerateOpen, setAiGenerateOpen] = useState(false);
  const [isEditing, setIsEditing] = useState(false);
  const [confirmModalOpen, setConfirmModalOpen] = useState(false);

  const isMarkdown = useMemo(() => {
    if (!id && contentType === 'md') {
      return true;
    }
    return defaultDetail.meta?.content_type === 'md';
  }, [defaultDetail.meta?.content_type, contentType]);

  const updateDetail = (value: V1NodeDetailResp) => {
    setNodeDetail({
      ...nodeDetail,
      updated_at: dayjs().format('YYYY-MM-DD HH:mm:ss'),
      status: 1,
      ...value,
    });
  };

  const handleTocUpdate = (toc: TocList) => {
    setHeadings(toc);
  };

  const handleError = (error: Error) => {
    if (error.message) {
      message.error(error.message);
    }
  };

  const handleUpdate = ({ editor }: { editor: UseTiptapReturn['editor'] }) => {
    setIsEditing(true);
    setCharacterCount((editor.storage as any).characterCount.characters());
  };

  const editorRef = useTiptap({
    immediatelyRender: false,
    editable: !isMarkdown,
    contentType: isMarkdown ? 'markdown' : 'html',
    baseUrl: baseUrl,
    content: defaultDetail?.content || '',
    // “/”菜单里的上传和内嵌页面不能单独去掉，整个不用，可以插入的都在工具栏里；
    // 绘图保存后是一张上传的图片，这里也没有
    exclude: [
      'invisibleCharacters',
      'youtube',
      'mention',
      'slashCommands',
      'excalidraw',
    ],
    placeholder: '写点什么吧',
    onCreate: ({ editor: tiptapEditor }) => {
      setCharacterCount(
        (tiptapEditor.storage as any).characterCount.characters(),
      );
    },
    onError: handleError,
    onUpdate: handleUpdate,
    onTocUpdate: handleTocUpdate,
  });

  const handleAiGenerate = useCallback(() => {
    if (editorRef.editor) {
      const { from, to } = editorRef.editor.state.selection;
      const text = editorRef.editor.state.doc.textBetween(from, to, '\n');
      if (!text) {
        message.error('请先选择文本');
        return;
      }
      setSelectionText(text);
      setAiGenerateOpen(true);
    }
  }, [editorRef.editor]);

  const checkRequiredFields = useCallback(
    (content?: string) => {
      if (!nodeDetail?.name?.trim()) {
        message.error('请先输入文档名称');
        return false;
      }
      const contentToCheck =
        content !== undefined ? content : nodeDetail?.content;
      if (!contentToCheck?.trim()) {
        message.error('请先输入文档内容');
        return false;
      }
      return true;
    },
    [nodeDetail],
  );

  // 要提交的正文。Markdown 用输入框里的原文：从预览重新导出会改掉原来的
  // 写法，预览解析失败时导出的还是上一次能解析的内容
  const currentContent = () =>
    isMarkdown ? nodeDetail?.content || '' : editorRef.getContent();

  // “保存”按钮和 Ctrl/⌘+S 共用
  const handleSave = () => {
    const content = currentContent();
    if (!isMarkdown) {
      updateDetail({
        content,
      });
    }
    if (!checkRequiredFields(content) || !editorRef.editor) return;
    const { refused, warning } = additionsProblem(
      editorRef.editor,
      isMarkdown,
      defaultDetail.content || '',
      content,
    );
    if (refused) {
      message.error(refused, 10);
      return;
    }
    if (warning) message.warning(warning, 10);
    setConfirmModalOpen(true);
  };

  // 编辑器自带的快捷键 Ctrl/⌘+2～5 插入图片、视频、音频、附件的上传框，6、7 插入公式，
  // 这里不能用
  const refuseInsertKeys = (event: ReactKeyboardEvent) => {
    if (
      (event.ctrlKey || event.metaKey) &&
      !event.altKey &&
      !event.shiftKey &&
      ['2', '3', '4', '5', '6', '7'].includes(event.key)
    ) {
      event.preventDefault();
      event.stopPropagation();
      message.error(event.key > '5' ? FORMULA_UNSUPPORTED : UPLOAD_UNSUPPORTED);
    }
  };

  useEffect(() => {
    const handleGlobalSave = (event: KeyboardEvent) => {
      if ((event.ctrlKey || event.metaKey) && event.key === 's') {
        event.preventDefault();
        if (isMarkdown || editorRef.editor) handleSave();
      }
    };
    document.addEventListener('keydown', handleGlobalSave);
    return () => {
      document.removeEventListener('keydown', handleGlobalSave);
    };
  });

  useEffect(() => {
    return () => {
      if (editorRef) editorRef.editor?.destroy();
    };
  }, []);

  return (
    <>
      <Box
        sx={{
          position: 'fixed',
          top: 0,
          left: 0,
          right: 0,
          zIndex: 10,
          bgcolor: 'background.default',
          transition: 'left 0.3s ease-in-out',
        }}
      >
        <Header detail={nodeDetail!} handleSave={handleSave} />
        {!isMarkdown && <Toolbar editorRef={editorRef} />}
      </Box>
      <Box
        sx={{
          ...(fixedToc && {
            display: 'flex',
          }),
        }}
      >
        <Box
          sx={{
            width: `calc(100vw - 160px - ${fixedToc ? 292 : 0}px)`,
            p: isMarkdown ? '72px 80px' : '72px 80px 150px',
            mt: isMarkdown ? '56px' : '102px',
            mx: 'auto',
          }}
        >
          <Stack
            direction={'row'}
            alignItems={'center'}
            gap={1}
            sx={{ mb: 2, position: 'relative' }}
          >
            <Emoji
              type={2}
              sx={{ flexShrink: 0, width: 36, height: 36 }}
              iconSx={{ fontSize: 28 }}
              value={nodeDetail?.meta?.emoji}
              readOnly={!!id}
              onChange={value => {
                setNodeDetail({
                  ...nodeDetail,
                  meta: {
                    ...nodeDetail?.meta,
                    emoji: value,
                  },
                });
              }}
            />
            <TextField
              sx={{ flex: 1 }}
              value={nodeDetail?.name}
              placeholder='请输入文档名称'
              slotProps={{
                input: {
                  readOnly: !!id,
                  sx: {
                    fontSize: 28,
                    fontWeight: 'bold',
                    bgcolor: 'background.default',
                    '& input': {
                      p: 0,
                      lineHeight: '36px',
                      height: '36px',
                    },
                    '& fieldset': {
                      border: 'none !important',
                    },
                  },
                },
              }}
              onChange={e => {
                setNodeDetail({
                  ...nodeDetail,
                  name: e.target.value,
                });
              }}
            />
          </Stack>
          <Stack direction={'row'} alignItems={'center'} gap={2} sx={{ mb: 4 }}>
            {defaultDetail?.created_at && (
              <Stack
                direction={'row'}
                alignItems={'center'}
                gap={0.5}
                sx={{
                  fontSize: 12,
                  color: 'text.tertiary',
                  cursor: 'text',
                  ':hover': {
                    color: 'text.tertiary',
                  },
                }}
              >
                <IconAShijian2 />
                {dayjs(defaultDetail?.created_at).format(
                  'YYYY-MM-DD HH:mm:ss',
                )}{' '}
                创建
              </Stack>
            )}

            <Stack
              direction={'row'}
              alignItems={'center'}
              gap={0.5}
              sx={{ fontSize: 12, color: 'text.tertiary' }}
            >
              <IconZiti />
              {characterCount} 字
            </Stack>
            <Stack
              direction={'row'}
              alignItems={'center'}
              gap={0.5}
              sx={{ fontSize: 12, color: 'text.tertiary' }}
            >
              <IconPageview1 sx={{ fontSize: 12 }} />
              浏览量 {nodeDetail?.pv}
            </Stack>
          </Stack>
          <Box sx={{ mb: 2, fontSize: 12, color: 'text.tertiary' }}>
            暂不支持新增图片、附件、音视频和内嵌页面，也不支持新增或修改流程图和公式，只能保留原文里已有的；流程和公式请在正文里用文字说明。
          </Box>
          {editorRef.editor && (
            <Box sx={{ ...(fixedToc && { display: 'flex' }) }}>
              {isMarkdown ? (
                <EditorMarkdown
                  ref={markdownEditorRef}
                  editor={editorRef.editor}
                  // 清空后就是空的，不能又显示原文
                  value={nodeDetail?.content ?? defaultDetail?.content ?? ''}
                  placeholder='请输入文档内容'
                  onAceChange={value => {
                    updateDetail({
                      content: value,
                    });
                  }}
                  height='calc(100vh - 340px)'
                  // 不能用的不显示；粘贴和拖入文件明确提示，不插入内容
                  hiddenTools={[
                    'image',
                    'upload-file',
                    'flowchart',
                    'math',
                    'inline-math',
                    'block-math',
                  ]}
                  onUpload={() => {
                    message.error(UPLOAD_UNSUPPORTED);
                    return Promise.reject(new Error(UPLOAD_UNSUPPORTED));
                  }}
                />
              ) : (
                <Box
                  onKeyDownCapture={refuseInsertKeys}
                  sx={{
                    wordBreak: 'break-all',
                    // 自带的提示说可以输入“/”插入内容
                    '.tiptap.ProseMirror p.custom-placeholder-node:not(.is-editor-empty:first-of-type)::before':
                      { content: 'none' },
                    '.tiptap.ProseMirror': {
                      overflowX: 'hidden',
                      minHeight: 'calc(100vh - 102px - 48px)',
                    },
                    '.tableWrapper': {
                      width: '100%',
                      overflowX: 'auto',
                    },
                  }}
                >
                  <Editor editor={editorRef.editor} />
                </Box>
              )}
            </Box>
          )}
        </Box>
        <Toc
          headings={headings}
          fixed={fixedToc}
          setFixed={setFixedToc}
          isMarkdown={isMarkdown}
          scrollToHeading={
            isMarkdown
              ? headingText =>
                  markdownEditorRef.current?.scrollToHeading(headingText)
              : undefined
          }
        />
      </Box>

      <AIGenerate
        open={aiGenerateOpen}
        selectText={selectionText}
        onClose={() => setAiGenerateOpen(false)}
        editorRef={editorRef}
      />

      <ConfirmModal
        open={confirmModalOpen}
        isNew={!id}
        onCancel={() => setConfirmModalOpen(false)}
        onOk={async (reason, token, parentId) => {
          if (editorRef) {
            const value = currentContent();
            if (!isMarkdown) {
              updateDetail({
                content: value,
              });
            }
            await onSave(
              value,
              reason,
              token,
              isMarkdown ? 'md' : 'html',
              parentId,
            );
            setConfirmModalOpen(false);
          }
        }}
      />
    </>
  );
};

export default Wrap;
