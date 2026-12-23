'use client';

import { postDocumentFeedback } from '@/request/documentFeedback';
import {
  DOC_FEEDBACK_TYPES,
  docFeedbackContent,
  docFeedbackProblem,
} from '@/utils/docFeedback';
import { message, Modal } from '@ctzhian/ui';
import { Box, Button, Chip, Stack, TextField } from '@mui/material';
import { useState } from 'react';

/**
 * "文档反馈": tells the administrators what is wrong with this document.
 * Shown when the knowledge base has turned it on; not the feedback on AI
 * answers (components/feedback).
 */
const DocFeedback = ({
  docId,
  basePath,
}: {
  docId: string;
  basePath: string;
}) => {
  const [open, setOpen] = useState(false);
  const [sending, setSending] = useState(false);
  const [type, setType] = useState('');
  const [detail, setDetail] = useState('');
  const [suggestion, setSuggestion] = useState('');

  const content = docFeedbackContent(type, detail);

  const submit = async () => {
    const problem = docFeedbackProblem(content, suggestion);
    if (problem) {
      message.error(problem);
      return;
    }
    setSending(true);
    try {
      let token = '';
      try {
        const Cap = (await import('@cap.js/widget')).default;
        const cap = new Cap({ apiEndpoint: `${basePath}/share/v1/captcha/` });
        token = (await cap.solve()).token;
      } catch {
        message.error('验证失败');
        return;
      }
      await postDocumentFeedback({
        node_id: docId,
        content,
        correction_suggestion: suggestion.trim(),
        captcha_token: token,
      });
      message.success('反馈已提交，感谢你的意见');
      setOpen(false);
      setType('');
      setDetail('');
      setSuggestion('');
    } catch {
      // the request client has shown why; what was typed is kept
    } finally {
      setSending(false);
    }
  };

  return (
    <Stack
      direction='row'
      alignItems='center'
      sx={{ mt: 4, fontSize: 14, color: 'text.tertiary' }}
    >
      这篇文档有问题？
      <Button size='small' onClick={() => setOpen(true)}>
        文档反馈
      </Button>
      <Modal
        open={open}
        onCancel={() => setOpen(false)}
        title='文档反馈'
        okText='提交'
        cancelText='取消'
        onOk={submit}
        okButtonProps={{ loading: sending }}
        cancelButtonProps={{ sx: { color: 'text.primary' } }}
      >
        <Box sx={{ fontSize: 14, color: 'text.secondary', mb: 2 }}>
          反馈只有知识库的管理人员能看到，不会公开显示。
        </Box>
        <Stack direction='row' flexWrap='wrap' gap={1} sx={{ mb: 2 }}>
          {DOC_FEEDBACK_TYPES.map(item => (
            <Chip
              key={item}
              label={item}
              variant='outlined'
              color={type === item ? 'primary' : 'default'}
              aria-pressed={type === item}
              onClick={() => setType(type === item ? '' : item)}
            />
          ))}
        </Stack>
        <TextField
          fullWidth
          multiline
          rows={4}
          size='small'
          label='说明'
          placeholder='哪里有问题，或者哪里看不懂'
          value={detail}
          onChange={e => setDetail(e.target.value)}
          sx={{ mb: 2 }}
        />
        <TextField
          fullWidth
          multiline
          rows={3}
          size='small'
          label='修改建议（可不填）'
          value={suggestion}
          onChange={e => setSuggestion(e.target.value)}
        />
      </Modal>
    </Stack>
  );
};

export default DocFeedback;
