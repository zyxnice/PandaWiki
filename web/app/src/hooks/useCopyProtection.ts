'use client';

import { useCallback } from 'react';
import { useStore } from '@/provider';
import { copyText } from '@/utils';
import { copyMode, copyPayload, copySourceHref } from '@/utils/copyProtection';

/**
 * Copy setting of the knowledge base for copy buttons on document bodies and
 * AI answers. `mode` is "disabled" when such buttons must be hidden; `copy`
 * copies with the page address appended in "append" mode and does nothing
 * (returns false) in "disabled" mode.
 */
export function useCopyProtection() {
  const { kbDetail } = useStore();
  const mode = copyMode(kbDetail?.settings?.copy_setting);

  const copy = useCallback(
    (text: string, callback?: () => void) => {
      const payload = copyPayload(
        text,
        mode,
        copySourceHref(window.location.href),
      );
      if (payload === null) return false;
      copyText(payload, callback);
      return true;
    },
    [mode],
  );

  return { mode, copy };
}

export default useCopyProtection;
