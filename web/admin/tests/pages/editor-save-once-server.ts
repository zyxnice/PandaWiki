// After tests/pages/editor-fallback-setup.ts, whose server answers at once:
// here saves take as long as in production, and one can be refused or lost.
import axios, { type AxiosAdapter } from 'axios';

/** what the next saves get; 'ok' once it is empty */
export const answers: ('ok' | 'conflict' | 'unavailable')[] = [];
export const SAVE_TIME = 600;

const conflict = {
  success: false,
  code: 40009,
  message: '文档已被其他人修改',
  data: {
    current_version: 'theirs',
    editor_id: 'u2',
    editor_account: 'other',
    updated_at: '2026-01-01T00:00:00Z',
  },
};

const answerAtOnce = axios.defaults.adapter as AxiosAdapter;
axios.defaults.adapter = async config => {
  const response = await answerAtOnce(config);
  if (String(config.method).toUpperCase() !== 'PUT') return response;
  const answer = answers.shift();
  await new Promise(resolve => setTimeout(resolve, SAVE_TIME));
  if (answer === 'conflict') return { ...response, data: conflict };
  if (answer === 'unavailable')
    throw Object.assign(new Error('503'), {
      config,
      response: { ...response, status: 503, data: {} },
    });
  return response;
};
