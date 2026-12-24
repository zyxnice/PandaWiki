import type { DomainNodeContentChunkSSE } from '@/request/types';

/** Similar documents listed when no document matches. */
export const RELATED_MAX = 5;

/**
 * The results of the document search as the page lists them: a line above
 * the list, the documents, and those under "可能相关" below them. Documents
 * that contain the search text (match: direct) come before those that are
 * only similar (related). A retrieval service that cannot tell leaves match
 * out: then everything is listed as it came.
 *
 * Numbers and texts are about the documents in the answer only; the API
 * leaves out those the reader cannot open and does not say so.
 */
export const groupSearchResults = (results: DomainNodeContentChunkSSE[]) => {
  const direct = results.filter(it => it.match === 'direct');
  const related = results.filter(it => it.match === 'related');
  if (direct.length + related.length < results.length)
    return { hint: `共找到 ${results.length} 个结果`, main: results, more: [] };
  if (direct.length === 0)
    return {
      hint: '没有找到直接匹配，下面是可能相关的内容',
      main: related.slice(0, RELATED_MAX),
      more: [],
    };
  return {
    hint: `找到 ${direct.length} 个直接匹配的结果`,
    main: direct,
    more: related,
  };
};
