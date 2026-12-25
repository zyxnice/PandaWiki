// Shows one version of a document, or compares it with another one. Shared
// by the draft records page, the draft conflict dialog and the release
// history page: Markdown is compared as text (ReactDiffViewer), HTML with
// the editor's own diff (EditorDiff).
import { Editor, EditorDiff, useTiptap } from '@ctzhian/tiptap';
import { Box } from '@mui/material';
import { useCallback, useState, type ReactNode } from 'react';
import ReactDiffViewer from 'react-diff-viewer';
import SourceFallback from '@/components/SourceFallback';
import { diffUnavailableReason, isMarkdown } from '@/utils/versionDiff';

const noticeSx = {
  mb: 2,
  px: 1.5,
  py: 1,
  borderRadius: 1,
  fontSize: 12,
  color: 'warning.main',
  bgcolor: 'action.hover',
};

// shown when a version cannot be displayed: its text follows
const UNREADABLE_NOTICE = '这个版本含有无法按格式显示的内容，下面显示原文';

/** SourceFallback with the notice of a version, for contribution previews. */
export const FallbackToSource = ({
  source,
  onFailed,
  children,
}: {
  source: string;
  onFailed?: () => void;
  children: ReactNode;
}) => (
  <SourceFallback
    source={source}
    notice={UNREADABLE_NOTICE}
    onFailed={onFailed}
  >
    {children}
  </SourceFallback>
);

/** One version, read-only. */
const VersionContent = ({
  content,
  contentType,
}: {
  content: string;
  contentType?: string;
}) => {
  const md = isMarkdown(contentType);
  // a new editor per version (the content type and the content are read
  // when the editor is created); without it the previous version stays
  const key = `${md ? 'md' : 'html'}:${content}`;
  return (
    <SourceFallback key={key} source={content} notice={UNREADABLE_NOTICE}>
      <ReadOnlyEditor content={content} markdown={md} />
    </SourceFallback>
  );
};

/**
 * The content is given when the editor is created, as the document editor
 * does, not set afterwards.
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

interface VersionDiffProps {
  /** the older side; without it only newContent is shown */
  oldContent?: string;
  oldContentType?: string;
  newContent: string;
  newContentType?: string;
  /** column titles of the Markdown diff */
  oldTitle?: string;
  newTitle?: string;
}

/** Compares oldContent with newContent, or shows newContent alone. */
const VersionDiff = ({
  oldContent,
  oldContentType,
  newContent,
  newContentType,
  oldTitle,
  newTitle,
}: VersionDiffProps) => {
  if (oldContent === undefined) {
    return <VersionContent content={newContent} contentType={newContentType} />;
  }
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
        <VersionContent content={newContent} contentType={newContentType} />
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
    // a new diff per pair of versions, as for VersionContent (a key that
    // tells every pair apart)
    <SourceFallback
      key={JSON.stringify([oldContent, newContent])}
      source={newContent}
      notice={UNREADABLE_NOTICE}
    >
      <HtmlDiff
        oldContent={oldContent}
        newContent={newContent}
        newTitle={newTitle}
      />
    </SourceFallback>
  );
};

/**
 * The editor's diff of two HTML versions. When they cannot be compared (the
 * older one cannot be read; the newer one shows, or SourceFallback takes
 * over) it says so instead of looking like nothing changed.
 */
const HtmlDiff = ({
  oldContent,
  newContent,
  newTitle,
}: {
  oldContent: string;
  newContent: string;
  newTitle?: string;
}) => {
  const [failed, setFailed] = useState(false);
  const onError = useCallback((error: unknown) => {
    console.error('versions could not be compared', error);
    setFailed(true);
  }, []);
  return (
    <>
      {failed && (
        <Box sx={noticeSx}>
          旧的版本含有无法按格式显示的内容，没能对比，下面只显示
          {newTitle || '这个版本'}
        </Box>
      )}
      <EditorDiff
        oldHtml={oldContent}
        newHtml={newContent}
        baseUrl={window.__BASENAME__ || ''}
        onError={onError}
      />
    </>
  );
};

export default VersionDiff;
