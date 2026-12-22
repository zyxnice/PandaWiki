import { uploadFile } from '@/api';
import Emoji from '@/components/Emoji';
import { BUSINESS_VERSION_PERMISSION } from '@/constant/version';
import { getApiV1NodeDetail, postApiV1CreationTabComplete } from '@/request';
import { NodeDraftDetail } from '@/request/nodeDraft';
import { V1NodeDetailResp } from '@/request/types';
import { useAppSelector } from '@/store';
import { completeIncompleteLinks } from '@/utils';
import {
  EditorMarkdown,
  MarkdownEditorRef,
  TocList,
  useTiptap,
  UseTiptapReturn,
} from '@ctzhian/tiptap';
import { message } from '@ctzhian/ui';
import { Box, Stack, TextField, Tooltip } from '@mui/material';
import {
  IconAShijian2,
  IconDJzhinengzhaiyao,
  IconTianjiawendang,
  IconZiti,
} from '@panda-wiki/icons';
import IconPageview1 from '@panda-wiki/icons/IconPageview1';
import dayjs from 'dayjs';
import { debounce } from 'lodash-es';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  useLocation,
  useNavigate,
  useOutletContext,
  useParams,
} from 'react-router-dom';
import { WrapContext } from '..';
import AIGenerate from './AIGenerate';
import FullTextEditor from './FullTextEditor';
import Header from './Header';
import Summary from './Summary';
import Toc from './Toc';
import Toolbar from './Toolbar';

interface WrapProps {
  detail: V1NodeDetailResp;
  /** loads the latest draft again (remounts the editor) */
  onReload: () => void;
}

const Wrap = ({ detail: defaultDetail, onReload }: WrapProps) => {
  const { id = '' } = useParams();
  const navigate = useNavigate();
  const { license } = useAppSelector(state => state.config);

  const state = useLocation().state as { node?: V1NodeDetailResp };
  const {
    catalogOpen,
    setCatalogOpen,
    nodeDetail,
    setNodeDetail,
    draftSaver,
    currentDocRef,
    catalogData,
    saveCurrentDocRef,
  } = useOutletContext<WrapContext>();

  const storageTocOpen = localStorage.getItem('toc-open');

  const postApiV1CreationTabCompleteController = useRef<AbortController | null>(
    null,
  );

  const markdownEditorRef = useRef<MarkdownEditorRef>(null);

  const isMarkdown = useMemo(() => {
    return defaultDetail.meta?.content_type === 'md';
  }, [defaultDetail.meta?.content_type]);

  const [title, setTitle] = useState(nodeDetail?.name || defaultDetail.name);
  const [summary, setSummary] = useState(
    nodeDetail?.meta?.summary || defaultDetail.meta?.summary || '',
  );
  const [characterCount, setCharacterCount] = useState(0);
  const [headings, setHeadings] = useState<TocList>([]);
  const [fixedToc, setFixedToc] = useState(!!storageTocOpen);
  const [selectionText, setSelectionText] = useState('');
  const [aiGenerateOpen, setAiGenerateOpen] = useState(false);
  const [showSummary, setShowSummary] = useState(false);
  // touched since the last save (header state); whether there is anything
  // to save is decided by isDirty()
  const [isEditing, setIsEditing] = useState(false);
  const draftTarget = useMemo(
    () => ({ nodeId: defaultDetail.id!, kbId: defaultDetail.kb_id! }),
    [defaultDetail.id, defaultDetail.kb_id],
  );
  // title and body as last loaded or saved. The rich-text body is taken
  // from the editor once it has normalised the loaded HTML (null until
  // then), so that opening a document and leaving it saves nothing.
  const savedRef = useRef<{ name: string; content: string | null }>({
    name: defaultDetail.name || '',
    content: isMarkdown ? defaultDetail.content || '' : null,
  });
  const touchedRef = useRef(false);
  // the user typed, pasted or dropped into the rich-text editor: its updates
  // are edits even before the body baseline was taken
  const userInputRef = useRef(false);
  // the latest values for event handlers registered once
  const titleRef = useRef(title);
  titleRef.current = title;
  const nodeDetailRef = useRef(nodeDetail);
  nodeDetailRef.current = nodeDetail;

  const isBusiness = useMemo(() => {
    return BUSINESS_VERSION_PERMISSION.includes(license.edition!);
  }, [license]);

  const debouncedUpdateSummary = useCallback(
    debounce((newSummary: string) => {
      draftSaver.saveMeta(draftTarget, { summary: newSummary }).then(res => {
        if (res.status !== 'saved') return;
        updateDetail({
          meta: {
            ...nodeDetailRef.current?.meta,
            summary: newSummary,
          },
        });
      });
    }, 500),
    [draftTarget],
  );

  // the title autosaves on its own, with the version check
  const saveTitle = async (newTitle: string) => {
    const res = await draftSaver.save(draftTarget, { name: newTitle });
    if (res.status === 'saved') {
      savedRef.current = { ...savedRef.current, name: newTitle };
    }
    return res.status === 'saved';
  };

  const debouncedUpdateTitle = useCallback(debounce(saveTitle, 500), [
    draftTarget,
  ]);

  const updateDetail = (value: V1NodeDetailResp) => {
    setNodeDetail({
      ...nodeDetail,
      updated_at: dayjs().format('YYYY-MM-DD HH:mm:ss'),
      status: 1,
      ...value,
    });
  };

  const handleUpload = async (
    file: File,
    onProgress?: (progress: { progress: number }) => void,
    abortSignal?: AbortSignal,
  ) => {
    const formData = new FormData();
    formData.append('file', file);
    const { key } = await uploadFile(formData, {
      onUploadProgress: ({ progress }) => {
        onProgress?.({ progress: progress / 100 });
      },
      abortSignal,
    });
    return Promise.resolve('/static-file/' + key);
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
    setCharacterCount((editor.storage as any).characterCount.characters());
    // updates before the baseline are the editor's own clean-up of the
    // loaded content, unless the user already typed
    if (savedRef.current.content !== null || userInputRef.current) {
      touchedRef.current = true;
      setIsEditing(true);
    }
  };

  const handleAiWritingGetSuggestion = async ({
    prefix,
    suffix,
  }: {
    prefix: string;
    suffix: string;
  }): Promise<string> => {
    if (postApiV1CreationTabCompleteController.current) {
      postApiV1CreationTabCompleteController.current.abort();
    }
    postApiV1CreationTabCompleteController.current = new AbortController();
    const signal = postApiV1CreationTabCompleteController.current.signal;

    const suggestion = await postApiV1CreationTabComplete(
      {
        prefix: prefix.length > 300 ? prefix.slice(-300) : prefix,
        suffix: suffix.slice(0, 300),
      },
      {
        signal,
      },
    );
    return new Promise(resolve => {
      resolve(suggestion || '');
    });
  };

  const editorRef = useTiptap({
    editable: !isMarkdown,
    contentType: isMarkdown ? 'markdown' : 'html',
    immediatelyRender: true,
    content: defaultDetail.content,
    baseUrl: window.__BASENAME__ || '',
    exclude: ['invisibleCharacters', 'youtube', 'mention'],
    onCreate: ({ editor: tiptapEditor }) => {
      const characterCount = (
        tiptapEditor.storage as any
      ).characterCount.characters();
      setCharacterCount(characterCount);
      if (!isMarkdown) {
        const markInput = () => {
          userInputRef.current = true;
        };
        for (const type of ['beforeinput', 'keydown', 'paste', 'drop']) {
          tiptapEditor.view.dom.addEventListener(type, markInput, true);
        }
        // after the editor's own clean-up of the loaded content (math
        // migration runs at 100ms). If the user already typed, there is no
        // clean baseline: the body counts as changed until it is saved.
        setTimeout(() => {
          if (
            savedRef.current.content === null &&
            !userInputRef.current &&
            !tiptapEditor.isDestroyed
          ) {
            savedRef.current.content = tiptapEditor.getHTML() || '';
          }
        }, 300);
      }
    },
    onError: handleError,
    onUpload: handleUpload,
    onUpdate: handleUpdate,
    onTocUpdate: handleTocUpdate,
    onAiWritingGetSuggestion: handleAiWritingGetSuggestion,
  });

  const exportFile = (value: string, type: string) => {
    if (!value) return;
    const completed = completeIncompleteLinks(value);
    let content = completed;
    let mimeType = `text/${type}`;
    if (type === 'html') {
      mimeType = 'text/html;charset=utf-8';
      const safeTitle = (nodeDetail?.name || '')
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;');
      content = `<!DOCTYPE html>\n<html>\n<head>\n<meta charset="utf-8" />\n<title>${safeTitle}</title>\n</head>\n<body>\n${completed}\n</body>\n</html>`;
    } else if (type === 'md') {
      mimeType = 'text/markdown;charset=utf-8';
    }
    const blob = new Blob([content], { type: mimeType });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `${nodeDetail?.name}.${type}`;
    a.click();
    URL.revokeObjectURL(url);
    message.success('导出成功');
  };

  const handleExport = useCallback(
    async (type: string) => {
      if (type === 'html') {
        const value = editorRef.getHTML() || '';
        exportFile(value, type);
      } else if (type === 'md') {
        if (isMarkdown) {
          const value = nodeDetail?.content || '';
          exportFile(value, type);
        } else if (editorRef) {
          const value = editorRef.getMarkdown() || '';
          exportFile(value, type);
        }
      }
    },
    [editorRef, nodeDetail?.content, nodeDetail?.name, isMarkdown],
  );

  /** title and body as they are in the editor now */
  const currentDraft = useCallback(() => {
    const content = isMarkdown
      ? nodeDetailRef.current?.content || ''
      : editorRef.getContent() || '';
    return { name: titleRef.current || '', content };
  }, [editorRef, isMarkdown]);

  const isDirty = useCallback(() => {
    const saved = savedRef.current;
    const draft = currentDraft();
    if (draft.name !== saved.name) return true;
    if (saved.content === null) return touchedRef.current;
    return draft.content !== saved.content;
  }, [currentDraft]);

  /**
   * Saves title and body if they changed. explicit: the user asked (button,
   * Ctrl+S): confirm it. Resolves false when the save was refused (the
   * conflict dialog is shown) or failed.
   */
  const saveDraft = useCallback(
    async (explicit: boolean) => {
      if (!editorRef?.editor) return true;
      if (!isDirty()) {
        if (explicit) message.success('保存成功');
        return true;
      }
      // the full save includes the title
      debouncedUpdateTitle.cancel();
      const draft = currentDraft();
      const res = await draftSaver.save(draftTarget, draft);
      if (res.status !== 'saved') return false;
      savedRef.current = { ...draft };
      touchedRef.current = false;
      setIsEditing(isDirty());
      if (!isMarkdown) {
        updateDetail({ content: draft.content });
      } else {
        updateDetail({});
      }
      if (explicit) message.success('保存成功');
      return true;
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [editorRef, isDirty, currentDraft, draftSaver, draftTarget, isMarkdown],
  );

  const handleRename = async (name: string, emoji: string) => {
    setTitle(name);
    titleRef.current = name;
    updateDetail({ name });
    debouncedUpdateTitle.cancel();
    const ok = await saveTitle(name);
    if (ok && emoji !== (nodeDetailRef.current?.meta?.emoji || '')) {
      const res = await draftSaver.saveMeta(draftTarget, { emoji });
      if (res.status === 'saved') {
        updateDetail({ meta: { ...nodeDetailRef.current?.meta, emoji } });
      }
    }
    return ok;
  };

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

  const handleGlobalKeydown = useCallback(
    (event: KeyboardEvent) => {
      if ((event.ctrlKey || event.metaKey) && event.key === 's') {
        event.preventDefault();
        saveDraft(true);
      }
      if ((event.ctrlKey || event.metaKey) && event.key === 'b') {
        event.preventDefault();
        setCatalogOpen(!catalogOpen);
      }
    },
    [saveDraft, catalogOpen, setCatalogOpen],
  );

  const renderEditorTitleEmojiSummary = () => {
    return (
      <>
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
            onChange={value => {
              draftSaver.saveMeta(draftTarget, { emoji: value }).then(res => {
                if (res.status !== 'saved') return;
                updateDetail({
                  meta: {
                    ...nodeDetailRef.current?.meta,
                    emoji: value,
                  },
                });
              });
            }}
          />
          <TextField
            sx={{ flex: 1 }}
            value={title}
            slotProps={{
              input: {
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
              setTitle(e.target.value);
              titleRef.current = e.target.value;
              setIsEditing(true);
              updateDetail({
                name: e.target.value,
              });
              debouncedUpdateTitle(e.target.value);
            }}
          />
        </Stack>
        <Stack direction={'row'} alignItems={'center'} gap={2} sx={{ mb: 4 }}>
          {nodeDetail?.editor_account && (
            <Tooltip
              arrow
              title={
                nodeDetail?.creator_account || nodeDetail?.publisher_account ? (
                  <Stack>
                    {nodeDetail?.creator_account && (
                      <Box>创建：{nodeDetail?.creator_account}</Box>
                    )}
                    {nodeDetail?.publisher_account && (
                      <Box>上次发布：{nodeDetail?.publisher_account}</Box>
                    )}
                  </Stack>
                ) : null
              }
            >
              <Stack
                direction={'row'}
                alignItems={'center'}
                gap={0.5}
                sx={{
                  cursor: 'pointer',
                  fontSize: 12,
                  color: 'text.tertiary',
                }}
              >
                <IconTianjiawendang sx={{ fontSize: 9 }} />
                {nodeDetail?.editor_account} 编辑
              </Stack>
            </Tooltip>
          )}
          <Tooltip arrow title={isBusiness ? '查看历史版本' : ''}>
            <Stack
              direction={'row'}
              alignItems={'center'}
              gap={0.5}
              sx={{
                fontSize: 12,
                color: 'text.tertiary',
                cursor: isBusiness ? 'pointer' : 'text',
                ':hover': {
                  color: isBusiness ? 'primary.main' : 'text.tertiary',
                },
              }}
              onClick={() => {
                if (isBusiness) {
                  navigate(`/doc/editor/history/${defaultDetail.id}`);
                }
              }}
            >
              <IconAShijian2 sx={{ fontSize: 12 }} />
              {dayjs(defaultDetail.created_at).format(
                'YYYY-MM-DD HH:mm:ss',
              )}{' '}
              创建
            </Stack>
          </Tooltip>
          <Stack
            direction={'row'}
            alignItems={'center'}
            gap={0.5}
            sx={{ fontSize: 12, color: 'text.tertiary' }}
          >
            <IconZiti sx={{ fontSize: 12 }} />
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
        <Box
          sx={{
            mb: 6,
            border: '1px solid',
            borderColor: 'divider',
            borderRadius: '10px',
            bgcolor: 'background.paper2',
            p: 2,
            position: 'relative',
            '.ai-generate-summary-left-icon': {
              opacity: '0',
              transition: 'opacity 0.3s ease-in-out',
            },
            ':hover': {
              '.ai-generate-summary-left-icon': {
                opacity: '1',
              },
            },
            '.MuiInputBase-root': {
              p: 0,
            },
          }}
        >
          <Stack
            className='ai-generate-summary-left-icon'
            direction={'row'}
            alignItems={'center'}
            gap={0.5}
            onClick={() => setShowSummary(true)}
            sx={{
              position: 'absolute',
              top: -18,
              left: 0,
              zIndex: 1,
              lineHeight: '18px',
              cursor: 'pointer',
              fontSize: 12,
              color: 'text.tertiary',
              ':hover': {
                color: 'text.primary',
              },
            }}
          >
            <IconDJzhinengzhaiyao sx={{ fontSize: 12 }} />
            文档摘要
          </Stack>
          {nodeDetail?.meta?.summary ? (
            <TextField
              value={summary}
              multiline
              fullWidth
              placeholder='暂无摘要，可在此处输入摘要'
              slotProps={{
                input: {
                  sx: {
                    bgcolor: 'background.paper2',
                    fontSize: 14,
                    lineHeight: '28px',
                    letterSpacing: '1px',
                    fontWeight: 'normal',
                    color: 'text.secondary',
                    '& fieldset': {
                      border: 'none !important',
                    },
                  },
                },
              }}
              onChange={e => {
                setSummary(e.target.value);
                debouncedUpdateSummary(e.target.value);
              }}
            />
          ) : (
            <Box sx={{ fontSize: 12, color: 'text.tertiary' }}>
              暂无摘要，点击
              <Box
                component='span'
                sx={{ color: 'primary.main', cursor: 'pointer' }}
                onClick={() => setShowSummary(true)}
              >
                生成摘要
              </Box>
            </Box>
          )}
        </Box>
      </>
    );
  };

  useEffect(() => {
    setSummary(nodeDetail?.meta?.summary || '');
  }, [nodeDetail]);

  useEffect(() => {
    setTitle(defaultDetail?.name || '');
    setSummary(defaultDetail?.meta?.summary || '');
    setIsEditing(false);
  }, [defaultDetail]);

  useEffect(() => {
    document.addEventListener('keydown', handleGlobalKeydown);
    return () => {
      document.removeEventListener('keydown', handleGlobalKeydown);
    };
  }, [handleGlobalKeydown]);

  // back from the release history's "restore": the draft was written there
  useEffect(() => {
    if (state && state.node && editorRef.editor) {
      const newContent = state.node.content || nodeDetail?.content || '';
      const newSummary =
        state.node.meta?.summary || nodeDetail?.meta?.summary || '';
      const newEmoji = state.node.meta?.emoji || nodeDetail?.meta?.emoji || '';
      updateDetail({
        name: state.node.name || nodeDetail?.name || '',
        meta: {
          summary: newSummary,
          emoji: newEmoji,
        },
        content: newContent,
      });
      editorRef.setContent(newContent);
      savedRef.current = {
        ...savedRef.current,
        content: isMarkdown ? newContent : editorRef.getContent(),
      };
      touchedRef.current = false;
      setIsEditing(false);
      navigate(`/doc/editor/${defaultDetail.id}`);
    }
  }, [state, editorRef.editor]);

  // closing the page or switching to another tab saves what changed. A
  // refused save shows the conflict dialog (when the user comes back);
  // closing with unsaved changes asks the browser to confirm first, so a
  // save that cannot finish never loses them silently.
  useEffect(() => {
    const handleTabClose = (event: BeforeUnloadEvent) => {
      if (!isDirty() && !draftSaver.conflictOf(draftTarget.nodeId)) return;
      event.preventDefault();
      event.returnValue = '';
      if (isDirty()) saveDraft(false);
    };
    const handleVisibilityChange = () => {
      if (document.hidden) {
        if (isDirty()) saveDraft(false);
        return;
      }
      // back to this tab: if the draft was changed elsewhere (another tab,
      // another person) and nothing was edited here, show the latest one
      // now instead of conflicting on the next save
      const known = draftSaver.getVersion(draftTarget.nodeId);
      if (!known || isDirty() || draftSaver.conflictOf(draftTarget.nodeId)) {
        return;
      }
      getApiV1NodeDetail({ id: draftTarget.nodeId, kb_id: draftTarget.kbId })
        .then((res: NodeDraftDetail) => {
          if (
            res.version &&
            res.version !== draftSaver.getVersion(draftTarget.nodeId) &&
            !isDirty()
          ) {
            message.info('这篇文档已在其他地方更新，已载入最新内容');
            onReload();
          }
        })
        .catch(() => undefined);
    };
    window.addEventListener('beforeunload', handleTabClose);
    document.addEventListener('visibilitychange', handleVisibilityChange);
    return () => {
      window.removeEventListener('beforeunload', handleTabClose);
      document.removeEventListener('visibilitychange', handleVisibilityChange);
    };
  }, [isDirty, saveDraft, draftSaver, draftTarget, onReload]);

  useEffect(() => {
    return () => {
      // a pending title save still goes out (switching documents)
      debouncedUpdateTitle.flush();
      if (editorRef) editorRef.editor.destroy();
    };
  }, []);

  useEffect(() => {
    saveCurrentDocRef.current = async () => {
      await saveDraft(false);
    };
    return () => {
      saveCurrentDocRef.current = null;
    };
  }, [saveDraft, saveCurrentDocRef]);

  // the conflict dialog (editor/index.tsx) reads and resets this editor
  useEffect(() => {
    const handle = {
      id: draftTarget.nodeId,
      getDraft: () => ({
        ...currentDraft(),
        contentType: defaultDetail.meta?.content_type,
      }),
      markSaved: (fields: { name?: string; content?: string }) => {
        savedRef.current = {
          name: fields.name ?? savedRef.current.name,
          content: fields.content ?? savedRef.current.content,
        };
        touchedRef.current = false;
        setIsEditing(isDirty());
      },
      reload: () => {
        // the user gave up their changes: nothing may be saved on the way
        debouncedUpdateTitle.cancel();
        debouncedUpdateSummary.cancel();
        savedRef.current = { ...currentDraft() };
        onReload();
      },
    };
    currentDocRef.current = handle;
    return () => {
      if (currentDocRef.current === handle) currentDocRef.current = null;
    };
  }, [currentDraft, isDirty, draftTarget, onReload]);

  // switching to another document saves this one first, only if it changed
  useEffect(() => {
    if (id !== defaultDetail.id) {
      // 检查当前文档是否存在于目录数据中（避免保存已删除的文档）
      const checkDocExists = (items: typeof catalogData): boolean => {
        for (const item of items) {
          if (item.id === defaultDetail.id) return true;
          if (item.children && checkDocExists(item.children)) return true;
        }
        return false;
      };

      // 只有文档存在且有修改时才执行保存
      if (checkDocExists(catalogData) && isDirty()) {
        saveDraft(false);
      }
    }
  }, [id, catalogData, defaultDetail.id, isDirty, saveDraft]);

  return (
    <>
      <Box
        sx={{
          position: 'fixed',
          top: 0,
          left: catalogOpen ? 292 : 0,
          right: 0,
          zIndex: 10,
          bgcolor: 'background.default',
          transition: 'left 0.3s ease-in-out',
        }}
      >
        <Header
          edit={isEditing}
          detail={nodeDetail!}
          updateDetail={updateDetail}
          handleSave={saveDraft}
          handleRename={handleRename}
          handleExport={handleExport}
        />
        {!isMarkdown && (
          <Toolbar editorRef={editorRef} handleAiGenerate={handleAiGenerate} />
        )}
      </Box>
      <Box
        sx={{ ...(fixedToc && { display: 'flex' }) }}
        onKeyDown={event => {
          if ((event.ctrlKey || event.metaKey) && event.key === 's') {
            return;
          }
          if (
            isMarkdown &&
            (event.ctrlKey || event.metaKey) &&
            event.key === 'b'
          ) {
            return;
          }
          event.stopPropagation();
        }}
      >
        {isMarkdown ? (
          <Box
            sx={{
              mt: '56px',
              px: 10,
              pt: 4,
              pb: 3,
              flex: 1,
            }}
          >
            <Box>{renderEditorTitleEmojiSummary()}</Box>
            <EditorMarkdown
              ref={markdownEditorRef}
              editor={editorRef.editor}
              value={nodeDetail?.content || ''}
              onUpload={handleUpload}
              placeholder='请输入文档内容'
              onAceChange={value => {
                touchedRef.current = true;
                setIsEditing(true);
                updateDetail({
                  content: value,
                });
              }}
              height='calc(100vh - 127px)'
            />
          </Box>
        ) : (
          <FullTextEditor
            editor={editorRef.editor}
            fixed={fixedToc}
            header={renderEditorTitleEmojiSummary()}
          />
        )}
      </Box>
      <Toc
        headings={headings}
        fixed={fixedToc}
        isMarkdown={isMarkdown}
        setFixed={setFixedToc}
        setShowSummary={setShowSummary}
        scrollToHeading={
          isMarkdown
            ? headingText =>
                markdownEditorRef.current?.scrollToHeading(headingText)
            : undefined
        }
      />
      <AIGenerate
        open={aiGenerateOpen}
        selectText={selectionText}
        onClose={() => setAiGenerateOpen(false)}
        editorRef={editorRef}
      />
      <Summary
        open={showSummary}
        updateDetail={updateDetail}
        onClose={() => setShowSummary(false)}
      />
    </>
  );
};

export default Wrap;
