// Hand-written wrapper for approving and rejecting comments (backend
// handler/v1/comment.go). The path is the one of the generated pro client
// (request/pro/Comment.ts), implemented by this repository; kb_id is
// required: comments of another knowledge base refuse the whole batch.
import httpRequest from './httpClient';

export const postCommentModerate = (body: {
  kb_id: string;
  /** 1 to 100 comments, all of them are changed or none */
  ids: string[];
  /** 1: approve (readers see it), -1: reject */
  status: 1 | -1;
}) =>
  httpRequest<null>({
    path: '/api/pro/v1/comment_moderate',
    method: 'POST',
    body,
    format: 'json',
  });
