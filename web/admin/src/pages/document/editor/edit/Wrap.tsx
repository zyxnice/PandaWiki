import { uploadFile } from '@/api';
import Emoji from '@/components/Emoji';
import { useFeatureValueSupported } from '@/hooks';
import { getApiV1NodeDetail, postApiV1CreationTabComplete } from '@/request';
import { NodeDraftDetail } from '@/request/nodeDraft';
import { V1NodeDetailResp } from '@/request/types';
import { useAppSelector } from '@/store';
import { completeIncompleteLinks } from '@/utils';
import { onBeforeLoginRedirect } from '@/utils/authRedirect';
import { BACKUP_FAILURE_TEXT } from '@/utils/draftBackup';
import {
  createDraftSession,
  DraftSession,
  DraftSessionState,
} from '@/utils/draftSession';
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
import { editPage } from '@panda-wiki/ui/contributeCheck';
import dayjs from 'dayjs';
import { debounce } from 'lodash-es';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate, useOutletContext } from 'react-router-dom';
import { WrapContext } from '..';
import AIGenerate from './AIGenerate';
import FullTextEditor from './FullTextEditor';
import Header from './Header';
import Summary from './Summary';
import Toc from './Toc';
import Toolbar from './Toolbar';

// what the user is told whenever the body cannot be read out of the editor
const UNREADABLE =
  '内容没有保存：正文里有编辑器无法转换的内容，请撤销或删除最近插入的内容后再保存';

interface WrapProps {
  detail: V1NodeDetailResp;
  /** this edit (utils/draftSaver); another one mounts another editor */
  editId: string;
  /** loads the latest draft again (remounts the editor) */
  onReload: () => void;
  /**
   * detail holds the title and body of the local backup the user chose to
   * restore; this is the draft on the server. Unsaved until saved. doc: the
   * body to restore instead of the one in detail (utils/draftBackup).
   */
  restoredFrom?: {
    name: string;
    content: string;
    doc?: string;
    writer?: string;
  } | null;
}

const Wrap = ({
  detail: defaultDetail,
  editId,
  onReload,
  restoredFrom = null,
}: WrapProps) => {
  const navigate = useNavigate();
  const { user } = useAppSelector(state => state.config);

  const {
    catalogOpen,
    setCatalogOpen,
    nodeDetail,
    setNodeDetail,
    draftSaver,
    currentDocRef,
    draftBackup,
    onDraftLeft,
    requestLeave,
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
    () => ({
      editId,
      nodeId: defaultDetail.id!,
      kbId: defaultDetail.kb_id!,
      contentType: defaultDetail.meta?.content_type || '',
      restoredFrom: restoredFrom?.writer,
    }),
    [
      editId,
      restoredFrom?.writer,
      defaultDetail.id,
      defaultDetail.kb_id,
      defaultDetail.meta?.content_type,
    ],
  );
  // title and body as last loaded or saved. The rich-text body is taken
  // from the editor once it has normalised the loaded HTML (null until
  // then), so that opening a document and leaving it saves nothing. A body
  // restored from the local backup counts as changed until it is saved.
  const savedRef = useRef<{ name: string; content: string | null }>(
    restoredFrom
      ? {
          name: restoredFrom.name,
          content: isMarkdown ? restoredFrom.content : null,
        }
      : {
          name: defaultDetail.name || '',
          content: isMarkdown ? defaultDetail.content || '' : null,
        },
  );
  const touchedRef = useRef(!!restoredFrom);
  // the last body that could be read out of the editor
  const lastBodyRef = useRef(defaultDetail.content || '');
  // why it cannot be read now, and whether the user was told since
  const unreadableRef = useRef<{ error: unknown } | null>(null);
  const toldRef = useRef(false);
  const [restoredDoc] = useState(() =>
    restoredFrom?.doc === undefined ? null : JSON.parse(restoredFrom.doc),
  );
  // the user typed, pasted or dropped into the rich-text editor: its updates
  // are edits even before the body baseline was taken
  const userInputRef = useRef(false);
  // the latest values for event handlers registered once
  const titleRef = useRef(title);
  titleRef.current = title;
  const summaryRef = useRef(summary);
  summaryRef.current = summary;
  const nodeDetailRef = useRef(nodeDetail);
  nodeDetailRef.current = nodeDetail;
  // local backup, failed saves and retries of this document (one per load)
  const sessionRef = useRef<DraftSession | null>(null);
  const [sessionState, setSessionState] = useState<DraftSessionState | null>(
    null,
  );
  const mountedRef = useRef(true);
  // the restored backup is not saved yet (header)
  const [restoredUnsaved, setRestoredUnsaved] = useState(!!restoredFrom);

  // the release history is implemented by this repository (see
  // IMPLEMENTED_FEATURES), not tied to the license edition
  const historyEnabled = useFeatureValueSupported('docVersionHistory');

  const debouncedUpdateSummary = useCallback(
    debounce((newSummary: string) => {
      draftSaver.saveMeta(draftTarget, { summary: newSummary }).then(res => {
        // typed on meanwhile: that is saved next
        if (res.status !== 'saved' || summaryRef.current !== newSummary) return;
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
      // nothing else unsaved: drops the backup and a failed state
      if (!isDirtyRef.current()) void sessionRef.current?.save();
    }
    return res.status === 'saved';
  };

  const debouncedUpdateTitle = useCallback(debounce(saveTitle, 500), [
    draftTarget,
  ]);

  // Also runs when a save comes back: from the latest detail, or it would put
  // back the title and body of when the save started. Not once this document
  // was left: the page shows another one, which would get this one's body.
  const updateDetail = (value: V1NodeDetailResp) => {
    if (!mountedRef.current) return;
    nodeDetailRef.current = {
      ...nodeDetailRef.current,
      updated_at: dayjs().format('YYYY-MM-DD HH:mm:ss'),
      status: 1,
      ...value,
    };
    setNodeDetail(nodeDetailRef.current);
  };

  const handleUpload = async (
    file: File,
    onProgress?: (progress: { progress: number }) => void,
    abortSignal?: AbortSignal,
  ) => {
    const formData = new FormData();
    formData.append('file', file);
    if (defaultDetail.kb_id) formData.append('kb_id', defaultDetail.kb_id);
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
    // only the preview, a moment after the edit (onAceChange)
    if (isMarkdown) return;
    // updates before the baseline are the editor's own clean-up of the
    // loaded content, unless the user already typed
    if (savedRef.current.content !== null || userInputRef.current) {
      touchedRef.current = true;
      setIsEditing(true);
      sessionRef.current?.changed();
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
    ...editPage(isMarkdown),
    immediatelyRender: true,
    content: restoredDoc ?? defaultDetail.content,
    // throws when it knows some node no more: the editor would open empty, and
    // saving that would replace the text (SourceFallback shows it instead)
    onBeforeCreate: ({ editor: tiptapEditor }) => {
      if (restoredDoc) tiptapEditor.schema.nodeFromJSON(restoredDoc);
    },
    baseUrl: window.__BASENAME__ || '',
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
            !restoredFrom &&
            !tiptapEditor.isDestroyed
          ) {
            savedRef.current.content = readBody();
            // without a baseline every update from now on is an edit
            if (savedRef.current.content === null) userInputRef.current = true;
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

  /**
   * The body as it is in the editor now, null when the editor cannot turn it
   * into text (a node of an extension that fails to render, say). Whatever
   * saves, keeps or compares the body reads it here: a throw on the way would
   * end a save, a backup or a leave check without a word.
   */
  const readBody = useCallback((): string | null => {
    try {
      lastBodyRef.current = isMarkdown
        ? nodeDetailRef.current?.content || ''
        : editorRef.getContent() || '';
    } catch (error) {
      unreadableRef.current = { error };
      return null;
    }
    unreadableRef.current = null;
    toldRef.current = false;
    return lastBodyRef.current;
  }, [editorRef, isMarkdown]);

  /** once until the body can be read again, or the user asks again */
  const tellUnreadable = useCallback(() => {
    if (toldRef.current) return;
    toldRef.current = true;
    console.error('the body cannot be read', unreadableRef.current?.error);
    message.error(UNREADABLE);
  }, []);

  const exportFile = (read: () => string, type: string) => {
    let value: string;
    try {
      value = read();
    } catch (error) {
      console.error('the body cannot be exported', error);
      message.error('没有导出：正文里有编辑器无法转换的内容');
      return;
    }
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
        exportFile(() => editorRef.getHTML() || '', type);
      } else if (type === 'md') {
        if (isMarkdown) {
          exportFile(() => nodeDetail?.content || '', type);
        } else if (editorRef) {
          exportFile(() => editorRef.getMarkdown() || '', type);
        }
      }
    },
    [editorRef, nodeDetail?.content, nodeDetail?.name, isMarkdown],
  );

  /**
   * title and body as they are in the editor now, to be saved or kept; null
   * when the body cannot be read, which the user is told
   */
  const currentDraft = useCallback(() => {
    const content = readBody();
    if (content !== null) return { name: titleRef.current || '', content };
    tellUnreadable();
    return null;
  }, [readBody, tellUnreadable]);

  /** what is kept in this browser instead: the body as the editor holds it */
  const unreadableDraft = () => {
    try {
      const doc = JSON.stringify(editorRef.getJSON());
      return {
        name: titleRef.current || '',
        content: lastBodyRef.current,
        doc,
      };
    } catch (error) {
      console.error('the body cannot be kept either', error);
      return null;
    }
  };

  const isDirty = useCallback(() => {
    const saved = savedRef.current;
    const content = readBody();
    if ((titleRef.current || '') !== saved.name) return true;
    // nothing to compare: whether anything was edited
    if (content === null || saved.content === null) return touchedRef.current;
    return content !== saved.content;
  }, [readBody]);

  // the session lives as long as the editor: it reads the latest callbacks
  const currentDraftRef = useRef(currentDraft);
  currentDraftRef.current = currentDraft;
  const unreadableDraftRef = useRef(unreadableDraft);
  unreadableDraftRef.current = unreadableDraft;
  const isDirtyRef = useRef(isDirty);
  isDirtyRef.current = isDirty;
  const onSavedRef = useRef((draft: { name: string; content: string }) => {
    savedRef.current = { ...draft };
  });
  onSavedRef.current = (draft: { name: string; content: string }) => {
    savedRef.current = { ...draft };
    // typed on since the save started? Asked again once the body cannot be
    // read and so not be compared
    touchedRef.current = readBody() !== draft.content;
    // saved after the editor was left: only the baseline (the layout
    // shows another document now)
    if (!mountedRef.current) return;
    setRestoredUnsaved(false);
    setIsEditing(isDirty());
    if (!isMarkdown) {
      updateDetail({ content: draft.content });
    } else {
      updateDetail({});
    }
  };

  /** the draft was changed elsewhere and nothing is unsaved here: loads it */
  const showLatest = useCallback(
    async (next = '') => {
      if (!mountedRef.current) return;
      message.info(`这篇文档已在其他地方更新，已载入最新内容${next}`);
      // loading waits for a summary that was just typed
      debouncedUpdateSummary.flush();
      // drops the backup of what was typed and undone
      await sessionRef.current?.save();
      if (mountedRef.current) onReload();
    },
    [debouncedUpdateSummary, onReload],
  );

  // one look at a time, however often Ctrl+S is pressed
  const checkRef = useRef<ReturnType<typeof draftSaver.check> | null>(null);
  const checkDraft = useCallback(() => {
    checkRef.current ??= draftSaver.check(draftTarget).finally(() => {
      checkRef.current = null;
    });
    return checkRef.current;
  }, [draftSaver, draftTarget]);

  /**
   * Saves title and body if they changed. byUser: asked for, not by itself
   * when the tab is left; told each time when the body cannot be read. If
   * nothing changed, looks whether somebody else
   * changed them since: then their text is shown instead of confirming a save,
   * or publishing what the user has not seen. explicit: the user asked to save
   * (button, Ctrl+S): confirm it; else it is for publishing, or the tab was
   * left. Resolves false when the save was refused (the conflict dialog is
   * shown) or failed (the header shows it; the text is kept in the editor and
   * in the local backup), when the latest text was loaded, or when it cannot
   * be told whether there is one.
   */
  const saveDraft = useCallback(
    async (explicit: boolean, byUser = true) => {
      const session = sessionRef.current;
      if (!editorRef?.editor || !session) return true;
      if (byUser) toldRef.current = false;
      const unsaved = () =>
        isDirty() || !!draftSaver.conflictOf(draftTarget.editId);
      if (!unsaved()) {
        // nothing was edited, but what is shown is not what could be saved
        if (explicit && !currentDraft()) return false;
        const found = await checkDraft();
        if (!mountedRef.current) return false;
        if (found === 'current') {
          if (explicit) message.success('保存成功');
          return true;
        }
        if (found !== 'changed') {
          // the other failures are told by the request
          if (found === 'timeout')
            message.error('服务器长时间没有响应，请稍后再试');
          return false;
        }
        if (!unsaved()) {
          await showLatest(explicit ? '' : '，请确认后再发布');
          return false;
        }
        // typed on meanwhile: saved below, which is refused as a conflict
      }
      // the full save includes the title
      debouncedUpdateTitle.cancel();
      const res = await session.save();
      if (res.status !== 'saved') return false;
      if (explicit) message.success('保存成功');
      return true;
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [
      editorRef,
      isDirty,
      currentDraft,
      draftSaver,
      draftTarget,
      checkDraft,
      showLatest,
    ],
  );

  /**
   * Saves the title and the icon of the rename dialog. Resolves false when
   * either was not saved: the dialog stays open, and saving it again saves
   * what is still missing (the icon is compared with the saved one).
   */
  const handleRename = async (name: string, emoji: string) => {
    setTitle(name);
    titleRef.current = name;
    updateDetail({ name });
    debouncedUpdateTitle.cancel();
    // both asked for now: once the document is left nothing more is saved
    const titleSaved = saveTitle(name);
    let emojiSaved = true;
    if (emoji !== (nodeDetailRef.current?.meta?.emoji || '')) {
      const res = await draftSaver.saveMeta(draftTarget, { emoji });
      emojiSaved = res.status === 'saved';
      if (emojiSaved) {
        updateDetail({ meta: { ...nodeDetailRef.current?.meta, emoji } });
      }
    }
    const saved = await titleSaved;
    // a title that was not saved is told by the save itself (the header, or
    // the dialog of a conflict); the icon has no other place
    if (!emojiSaved && mountedRef.current) {
      message.error(
        saved
          ? '标题已保存，图标保存失败，请重试'
          : '图标保存失败，标题也没有保存，请重试',
      );
    }
    return saved && emojiSaved;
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
              sessionRef.current?.changed();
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
          <Tooltip arrow title={historyEnabled ? '查看已发布的历史版本' : ''}>
            <Stack
              direction={'row'}
              alignItems={'center'}
              gap={0.5}
              sx={{
                fontSize: 12,
                color: 'text.tertiary',
                cursor: historyEnabled ? 'pointer' : 'text',
                ':hover': {
                  color: historyEnabled ? 'primary.main' : 'text.tertiary',
                },
              }}
              onClick={() => {
                if (historyEnabled) {
                  requestLeave(() =>
                    navigate(`/doc/editor/history/${defaultDetail.id}`),
                  );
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
          {/* 0: no visits, or they could not be counted in time */}
          {!!nodeDetail?.pv && (
            <Stack
              direction={'row'}
              alignItems={'center'}
              gap={0.5}
              sx={{ fontSize: 12, color: 'text.tertiary' }}
            >
              <IconPageview1 sx={{ fontSize: 12 }} />
              浏览量 {nodeDetail.pv}
            </Stack>
          )}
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

  // not on every change of nodeDetail (typing, a save that comes back): that
  // would undo what is being typed into the summary
  useEffect(() => {
    setSummary(nodeDetail?.meta?.summary || '');
  }, [nodeDetail?.meta?.summary]);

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

  // local backup, failed saves and retries (utils/draftSession). Leaving
  // without the leave check (browser back/forward) backs up and saves what
  // is unsaved; the editor is destroyed after its content was read.
  // That ends the edit for good, and only another load begins one. So this
  // must not run again for the same editor: under React's StrictMode (not used
  // here), or after a hot reload of this file in development, nothing could be
  // saved until the document is loaded again (the header says so).
  useEffect(() => {
    mountedRef.current = true;
    const session = createDraftSession({
      editId,
      userId: user?.id || '',
      kbId: draftTarget.kbId,
      nodeId: draftTarget.nodeId,
      contentType: defaultDetail.meta?.content_type || '',
      saver: draftSaver,
      backup: draftBackup,
      restoredWriter: restoredFrom?.writer,
      getDraft: () => currentDraftRef.current(),
      isDirty: () => isDirtyRef.current(),
      getUnreadable: () => unreadableDraftRef.current(),
      onLeftUnreadable: kept =>
        message.error(
          kept
            ? '刚才离开的文档没有保存：正文里有编辑器无法转换的内容。修改已暂存在本机，重新打开那篇文档时可以恢复'
            : '刚才离开的文档没有保存：正文里有编辑器无法转换的内容，最后的修改也没能暂存在本机',
        ),
      onLeftLost: () =>
        message.error(
          '刚才离开的文档没有保存：保存失败，最后的修改也没能暂存在本机',
        ),
      onLeft: kept => onDraftLeft(editId, kept),
      onSaved: draft => onSavedRef.current(draft),
      onState: setSessionState,
      onBeforeLoginRedirect,
    });
    sessionRef.current = session;
    return () => {
      mountedRef.current = false;
      sessionRef.current = null;
      // saved together with the body by the leave
      debouncedUpdateTitle.cancel();
      toldRef.current = true; // onLeftUnreadable tells instead
      // a summary just typed goes behind the title and body
      void session.leave(() => debouncedUpdateSummary.flush());
      if (editorRef) editorRef.editor.destroy();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // switching to another tab saves what changed. A refused save shows the
  // conflict dialog (when the user comes back). Closing the page is
  // handled by the layout (editor/index.tsx): it asks to confirm and never
  // saves on the way out.
  useEffect(() => {
    const handleVisibilityChange = () => {
      if (document.hidden) {
        if (isDirty() && !draftSaver.isHalted()) saveDraft(false, false);
        else void sessionRef.current?.flushBackup();
        return;
      }
      // back to this tab: if the draft was changed elsewhere (another tab,
      // another person) and nothing was edited here, show the latest one
      // now instead of conflicting on the next save
      const known = draftSaver.getVersion(draftTarget.editId);
      if (!known || isDirty() || draftSaver.conflictOf(draftTarget.editId)) {
        return;
      }
      getApiV1NodeDetail({ id: draftTarget.nodeId, kb_id: draftTarget.kbId })
        .then((res: NodeDraftDetail) => {
          if (
            res.version &&
            res.version !== draftSaver.getVersion(draftTarget.editId) &&
            !isDirty()
          ) {
            void showLatest();
          }
        })
        .catch(() => undefined);
    };
    // the network is back: a save that could not get through goes again
    const handleOnline = () => sessionRef.current?.online();
    document.addEventListener('visibilitychange', handleVisibilityChange);
    window.addEventListener('online', handleOnline);
    return () => {
      document.removeEventListener('visibilitychange', handleVisibilityChange);
      window.removeEventListener('online', handleOnline);
    };
  }, [isDirty, saveDraft, draftSaver, draftTarget, showLatest]);

  // the layout's leave check and conflict dialog read and reset this editor
  useEffect(() => {
    const markClean = () => {
      savedRef.current = { name: titleRef.current || '', content: readBody() };
      touchedRef.current = false;
    };
    const handle = {
      id: draftTarget.nodeId,
      editId: draftTarget.editId,
      getDraft: () => {
        toldRef.current = false; // asked for by the conflict dialog
        const draft = currentDraft();
        return (
          draft && { ...draft, contentType: defaultDetail.meta?.content_type }
        );
      },
      peek: () => ({
        name: titleRef.current || '',
        content: readBody(),
        contentType: defaultDetail.meta?.content_type,
      }),
      markSaved: (fields: { name?: string; content?: string }) => {
        savedRef.current = {
          name: fields.name ?? savedRef.current.name,
          content: fields.content ?? savedRef.current.content,
        };
        touchedRef.current = readBody() !== savedRef.current.content;
        setRestoredUnsaved(false);
        setIsEditing(isDirty());
        // nothing unsaved any more: drops the backup and the failed state
        void sessionRef.current?.save();
      },
      reload: (keepBackup?: boolean) => {
        // the user gave up their changes: nothing may be saved on the way
        debouncedUpdateTitle.cancel();
        debouncedUpdateSummary.cancel();
        markClean();
        void sessionRef.current?.discard(keepBackup);
        onReload();
      },
      isDirty,
      hasConflict: () => !!draftSaver.conflictOf(draftTarget.editId),
      save: () => {
        debouncedUpdateTitle.cancel();
        return (
          sessionRef.current?.save() ??
          Promise.resolve({
            status: 'saved' as const,
            version: '',
            changed: false,
          })
        );
      },
      discard: async (keepBackup?: boolean) => {
        debouncedUpdateTitle.cancel();
        markClean();
        await sessionRef.current?.discard(keepBackup);
      },
      flushBackup: () =>
        sessionRef.current?.flushBackup() ?? Promise.resolve(true),
      sessionState: () =>
        sessionRef.current?.getState() ?? {
          saving: false,
          failure: null,
          conflict: false,
          unreadable: false,
          retryAt: null,
          retriesExhausted: false,
          backup: 'none' as const,
          backupFailure: null,
        },
    };
    currentDocRef.current = handle;
    return () => {
      if (currentDocRef.current === handle) currentDocRef.current = null;
    };
  }, [currentDraft, readBody, isDirty, draftSaver, draftTarget, onReload]);

  // a failed local backup is said once (the header keeps showing it)
  const backupFailedRef = useRef(false);
  useEffect(() => {
    const failed = sessionState?.backup === 'failed';
    if (failed && !backupFailedRef.current) {
      message.warning(
        `本机暂存失败（${BACKUP_FAILURE_TEXT[sessionState?.backupFailure || 'error']}），未保存的修改只在当前页面中，请尽快保存或复制`,
      );
    }
    backupFailedRef.current = failed;
  }, [sessionState?.backup, sessionState?.backupFailure]);

  const saveStatus = useMemo((): {
    text: string;
    level: 'info' | 'warning' | 'error';
  } | null => {
    const st = sessionState;
    if (!st) {
      return restoredUnsaved
        ? { text: '未保存：已从本机恢复，保存后生效', level: 'warning' }
        : null;
    }
    const kept =
      st.backup === 'saved'
        ? '，已在本机暂存'
        : st.backup === 'failed'
          ? `，本机暂存失败（${BACKUP_FAILURE_TEXT[st.backupFailure || 'error']}）`
          : '';
    if (st.failure === 'unauthorized') {
      return { text: `未保存：登录已失效${kept}`, level: 'error' };
    }
    if (st.unreadable) {
      return {
        text: `未保存：正文里有无法保存的内容，请撤销或删除最近插入的内容${kept}`,
        level: 'error',
      };
    }
    // also while an automatic retry runs (its failure is still set)
    if (st.saving) {
      return { text: '保存中…', level: 'info' };
    }
    if (st.conflict) {
      return { text: `未保存：文档已在别处被修改${kept}`, level: 'warning' };
    }
    if (st.failure === 'unavailable' || st.failure === 'timeout') {
      const why =
        st.failure === 'timeout' ? '服务器长时间没有响应' : '无法连接服务器';
      return {
        text: st.retryAt
          ? `未保存：${why}，${dayjs(st.retryAt).format('HH:mm:ss')} 自动重试${kept}`
          : `未保存：${why}，自动重试已停止，请稍后手动保存${kept}`,
        level: 'error',
      };
    }
    if (st.failure === 'error') {
      return { text: `未保存：保存失败，请重试${kept}`, level: 'error' };
    }
    if (st.backup === 'failed') {
      return {
        text: `本机暂存失败（${BACKUP_FAILURE_TEXT[st.backupFailure || 'error']}），请及时保存`,
        level: 'warning',
      };
    }
    if (restoredUnsaved) {
      return { text: '未保存：已从本机恢复，保存后生效', level: 'warning' };
    }
    return null;
  }, [sessionState, restoredUnsaved]);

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
          saveStatus={saveStatus}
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
                sessionRef.current?.changed();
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
