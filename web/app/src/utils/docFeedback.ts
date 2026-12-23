// Feedback on a document (not on an AI answer): what the reader picks and
// types becomes one plain text. The backend checks the same limits.

/** Quick choices of the feedback dialog; none is required. */
export const DOC_FEEDBACK_TYPES = [
  '内容有误',
  '看不懂',
  '内容过时',
  '缺少内容',
  '其他',
];

/** Characters of the problem (with its type) and of the suggestion. */
export const DOC_FEEDBACK_MAX = 1000;

/** "【内容有误】第 3 步…"; '' when nothing was picked or typed. */
export const docFeedbackContent = (type: string, detail: string) =>
  `${type ? `【${type}】` : ''}${detail.trim()}`;

/** Characters as the backend counts them (an emoji is not two). */
const length = (text: string) => Array.from(text.trim()).length;

/** Why the feedback cannot be sent yet, '' when it can. */
export const docFeedbackProblem = (content: string, suggestion: string) => {
  if (!content.trim()) return '请选择问题类型或填写说明';
  if (length(content) > DOC_FEEDBACK_MAX)
    return `反馈内容不能超过 ${DOC_FEEDBACK_MAX} 字`;
  if (length(suggestion) > DOC_FEEDBACK_MAX)
    return `修改建议不能超过 ${DOC_FEEDBACK_MAX} 字`;
  return '';
};

/** The entry is shown on documents (not folders) when the switch is on. */
export const docFeedbackEnabled = (
  settings: { document_feedback_is_enabled?: boolean } | null | undefined,
  nodeType: number | undefined,
) => settings?.document_feedback_is_enabled === true && nodeType === 2;
