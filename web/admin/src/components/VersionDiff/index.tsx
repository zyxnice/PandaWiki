// Shows one version of a document, or compares it with another one. Shared
// by the draft records page, the draft conflict dialog and the release
// history page: Markdown is compared as text (ReactDiffViewer), HTML with
// the editor's own diff (EditorDiff).
import { Editor, EditorDiff, useTiptap } from '@ctzhian/tiptap';
import { Box } from '@mui/material';
import { useEffect } from 'react';
import ReactDiffViewer from 'react-diff-viewer';

/**
 * Comparing very long documents can freeze the page: above this many
 * characters (both sides together) the versions are shown without a diff.
 */
const DIFF_MAX_LENGTH = 300_000;

const isMarkdown = (contentType?: string) => contentType === 'md';

/** Why two versions cannot be compared, or '' when they can. */
const diffUnavailableReason = (
  oldContent: string,
  newContent: string,
  oldContentType?: string,
  newContentType?: string,
): string => {
  if (isMarkdown(oldContentType) !== isMarkdown(newContentType)) {
    return '两个版本的内容格式不同（Markdown / 富文本），无法对比';
  }
  if (oldContent.length + newContent.length > DIFF_MAX_LENGTH) {
    return '内容较长，为避免页面卡顿未做逐行对比';
  }
  return '';
};

/** One version, read-only. */
const VersionContent = ({
  content,
  contentType,
}: {
  content: string;
  contentType?: string;
}) => {
  const md = isMarkdown(contentType);
  return (
    // the editor's content type is fixed when it is created
    <ReadOnlyEditor key={md ? 'md' : 'html'} content={content} markdown={md} />
  );
};

const ReadOnlyEditor = ({
  content,
  markdown,
}: {
  content: string;
  markdown: boolean;
}) => {
  const editorRef = useTiptap({
    content: '',
    contentType: markdown ? 'markdown' : 'html',
    editable: false,
    baseUrl: window.__BASENAME__ || '',
    immediatelyRender: true,
  });
  useEffect(() => {
    editorRef.setContent(content || '');
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [content, editorRef.editor]);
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
        <Box
          sx={{
            mb: 2,
            px: 1.5,
            py: 1,
            borderRadius: 1,
            fontSize: 12,
            color: 'warning.main',
            bgcolor: 'action.hover',
          }}
        >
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
    <EditorDiff
      oldHtml={oldContent}
      newHtml={newContent}
      baseUrl={window.__BASENAME__ || ''}
    />
  );
};

export default VersionDiff;
