// Shows one version of a document, or compares it with another one. Shared
// by the draft records page, the draft conflict dialog and the release
// history page: Markdown is compared as text (ReactDiffViewer), HTML with
// the editor's own diff (EditorDiff).
import { Editor, EditorDiff, useTiptap } from '@ctzhian/tiptap';
// the type of the showStructuredDiff command
import type {} from '@ctzhian/tiptap/dist/extension/extension/StructuredDiff';
import { Box } from '@mui/material';
import { Component, useEffect, useMemo, type ReactNode } from 'react';
import ReactDiffViewer from 'react-diff-viewer';
import { diffUnavailableReason, isMarkdown } from '@/utils/versionDiff';
import { unreviewedExtensions } from './unreviewed';

const noticeSx = {
  mb: 2,
  px: 1.5,
  py: 1,
  borderRadius: 1,
  fontSize: 12,
  color: 'warning.main',
  bgcolor: 'action.hover',
};

/**
 * Shows the stored text when a version cannot be displayed, so one bad
 * version neither empties the page nor hides its view and restore buttons.
 * Key it by the content: a new version starts without the error.
 */
class FallbackToSource extends Component<
  { source: string; children: ReactNode },
  { error: string | null }
> {
  state = { error: null as string | null };

  static getDerivedStateFromError(error: unknown) {
    return { error: String((error as Error)?.message || error) };
  }

  render() {
    if (this.state.error === null) return this.props.children;
    return (
      <>
        <Box sx={noticeSx}>
          这个版本无法按格式显示（{this.state.error.slice(0, 120)}
          ），下面显示原文
        </Box>
        <Box
          component='pre'
          sx={{
            m: 0,
            fontSize: 13,
            whiteSpace: 'pre-wrap',
            wordBreak: 'break-word',
          }}
        >
          {this.props.source}
        </Box>
      </>
    );
  }
}

/** One version, read-only. */
const VersionContent = ({
  content,
  contentType,
  unreviewed,
}: {
  content: string;
  contentType?: string;
  unreviewed?: boolean;
}) => {
  const md = isMarkdown(contentType);
  // a new editor per version (the content type and the content are read
  // when the editor is created)
  const key = `${md ? 'md' : 'html'}:${content}`;
  const Reader = unreviewed ? UnreviewedEditor : ReadOnlyEditor;
  return (
    <FallbackToSource key={key} source={content}>
      <Reader content={content} markdown={md} />
    </FallbackToSource>
  );
};

/**
 * The content is given when the editor is created, as the document editor
 * does, not set afterwards: the Markdown parser may give a list item that
 * does not start with a paragraph (a code fence or a quote right after the
 * list marker). Created with it, the editor shows it as it is; set
 * afterwards, the change is checked against the schema in the same step as
 * the heading ids are added, and throws.
 */
const ReadOnlyEditor = ({
  content,
  markdown,
}: {
  content: string;
  markdown: boolean;
}) => {
  const editorRef = useTiptap({
    content: content || '',
    contentType: markdown ? 'markdown' : 'html',
    editable: false,
    baseUrl: window.__BASENAME__ || '',
    immediatelyRender: true,
  });
  return <Editor editor={editorRef.editor} />;
};

/**
 * Shows content nobody has reviewed yet, or compares it with oldHtml the way
 * EditorDiff does, without loading anything from the sites its links name
 * and without drawing its flowcharts.
 */
const UnreviewedEditor = ({
  content,
  markdown = false,
  oldHtml,
}: {
  content: string;
  markdown?: boolean;
  oldHtml?: string;
}) => {
  const baseUrl = window.__BASENAME__ || '';
  const extensions = useMemo(() => unreviewedExtensions(baseUrl), [baseUrl]);
  const { editor } = useTiptap({
    content: content || '',
    contentType: markdown ? 'markdown' : 'html',
    editable: false,
    baseUrl,
    extensions,
    immediatelyRender: true,
  });
  useEffect(() => {
    if (!editor || oldHtml === undefined) return;
    editor.commands.showStructuredDiff(oldHtml, content);
  }, [editor, oldHtml, content]);
  return <Editor editor={editor} />;
};

interface VersionDiffProps {
  /** the older side; without it only newContent is shown */
  oldContent?: string;
  oldContentType?: string;
  newContent: string;
  newContentType?: string;
  /** column titles of the Markdown diff */
  oldTitle?: string;
  newTitle?: string;
  /**
   * for content from readers: links with their address and without the icon
   * of the site they name, flowcharts as source code
   */
  unreviewed?: boolean;
}

/** Compares oldContent with newContent, or shows newContent alone. */
const VersionDiff = ({
  oldContent,
  oldContentType,
  newContent,
  newContentType,
  oldTitle,
  newTitle,
  unreviewed,
}: VersionDiffProps) => {
  const version = (
    <VersionContent
      content={newContent}
      contentType={newContentType}
      unreviewed={unreviewed}
    />
  );
  if (oldContent === undefined) return version;
  const reason = diffUnavailableReason(
    oldContent,
    newContent,
    oldContentType,
    newContentType,
  );
  if (reason) {
    return (
      <>
        <Box sx={noticeSx}>
          {reason}，下面只显示{newTitle || '这个版本'}
        </Box>
        {version}
      </>
    );
  }
  if (isMarkdown(newContentType)) {
    return (
      <Box sx={{ overflowX: 'auto', fontSize: 12 }}>
        <ReactDiffViewer
          oldValue={oldContent}
          newValue={newContent}
          leftTitle={oldTitle}
          rightTitle={newTitle}
        />
      </Box>
    );
  }
  return (
    <FallbackToSource key={`${oldContent}\n${newContent}`} source={newContent}>
      {unreviewed ? (
        <UnreviewedEditor content={newContent} oldHtml={oldContent} />
      ) : (
        <EditorDiff
          oldHtml={oldContent}
          newHtml={newContent}
          baseUrl={window.__BASENAME__ || ''}
        />
      )}
    </FallbackToSource>
  );
};

export default VersionDiff;
