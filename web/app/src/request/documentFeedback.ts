// Hand-written wrapper for sending feedback on a document (backend
// handler/share/document_feedback.go) - not the feedback on AI answers. The
// path is the one of the generated pro client
// (request/pro/DocumentFeedback.ts), implemented by this repository: a JSON
// body with a solved captcha, no screenshot.
import httpRequest, { ContentType } from './httpClient';

export const postDocumentFeedback = (body: {
  node_id: string;
  /** plain text, 1 to 1000 characters */
  content: string;
  /** plain text, at most 1000 characters */
  correction_suggestion: string;
  captcha_token: string;
}) =>
  httpRequest({
    path: '/share/pro/v1/document/feedback',
    method: 'POST',
    body,
    type: ContentType.Json,
    format: 'json',
  });
