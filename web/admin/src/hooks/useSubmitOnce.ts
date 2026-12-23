import { useRef, useState } from 'react';

/**
 * Runs one submission at a time. While one is on its way further calls do
 * nothing: a second click, or Enter, on a slow network would otherwise
 * create the same document twice. The same goes for a dialog that is closing:
 * it fades out for a moment, and its button still takes the second click of
 * a double click.
 *
 * @param submit resolves or rejects once the server answered; the request
 *   client has already shown the error of a rejected one
 * @param open whether the dialog it belongs to is open; leave it out when
 *   there is no dialog
 * @returns whether a submission is on its way, and the function to call
 */
export const useSubmitOnce = (submit: () => Promise<unknown>, open = true) => {
  const [submitting, setSubmitting] = useState(false);
  // the state is only up to date after the next render
  const busy = useRef(false);

  const run = async () => {
    if (!open || busy.current) return;
    busy.current = true;
    setSubmitting(true);
    try {
      await submit();
    } catch {
      // shown already; what was typed stays for another try
    } finally {
      busy.current = false;
      setSubmitting(false);
    }
  };

  return [submitting, run] as const;
};

/** Enter that is not the end of typing with an input method */
export const isSubmitKey = (e: React.KeyboardEvent) =>
  e.key === 'Enter' && !e.nativeEvent.isComposing && e.keyCode !== 229;
