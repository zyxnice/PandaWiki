// Whether two versions of a document can be compared (components/VersionDiff).

/**
 * Comparing very long documents can freeze the page: above this many
 * characters (both sides together) the versions are shown without a diff.
 */
export const DIFF_MAX_LENGTH = 300_000;

export const isMarkdown = (contentType?: string) => contentType === 'md';

/** Why two versions cannot be compared, or '' when they can. */
export const diffUnavailableReason = (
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
