'use client';

import { useEffect } from 'react';
import { GlobalStyles } from '@mui/material';
import { useCopyProtection } from '@/hooks/useCopyProtection';
import { copyText } from '@/utils';
import {
  CODE_BLOCK_COPY_BUTTON,
  COPY_PROTECTED_ATTR,
  handleClipboardEvent,
  copySourceHref,
  handleCodeCopyClick,
} from '@/utils/copyProtection';

const PROTECTED = `[${COPY_PROTECTED_ATTR}]`;

/**
 * Applies the knowledge base copy setting to every element marked with
 * data-copy-protected (document body and summary, AI answers). Listeners sit
 * on window in the capture phase so they run before the read-only editor and
 * the code block button handle the event themselves.
 */
const CopyProtection = () => {
  const { mode } = useCopyProtection();

  useEffect(() => {
    if (mode === 'none') return;
    const onClipboard = (e: ClipboardEvent) => {
      handleClipboardEvent(
        e,
        mode,
        copySourceHref(window.location.href),
        document,
      );
    };
    const onClick = (e: MouseEvent) => {
      // the payload already carries the page address: copy it as is
      handleCodeCopyClick(e, mode, copySourceHref(window.location.href), text =>
        copyText(text),
      );
    };
    window.addEventListener('copy', onClipboard, true);
    window.addEventListener('cut', onClipboard, true);
    window.addEventListener('click', onClick, true);
    return () => {
      window.removeEventListener('copy', onClipboard, true);
      window.removeEventListener('cut', onClipboard, true);
      window.removeEventListener('click', onClick, true);
    };
  }, [mode]);

  if (mode !== 'disabled') return null;
  // Disabled: protected text cannot be selected (also stops dragging it out)
  // and copy affordances inside it are hidden.
  return (
    <GlobalStyles
      styles={{
        [PROTECTED]: {
          userSelect: 'none',
          WebkitUserSelect: 'none',
          WebkitTouchCallout: 'none',
        },
        [`${PROTECTED} ${CODE_BLOCK_COPY_BUTTON}, ${PROTECTED} .codeblock-toolbar > .MuiStack-root > .MuiDivider-root`]:
          { display: 'none !important' },
        [`${PROTECTED} pre.hljs, ${PROTECTED} code`]: {
          cursor: 'auto !important',
        },
      }}
    />
  );
};

export default CopyProtection;
