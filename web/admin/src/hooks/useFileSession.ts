import { FILE_SESSION_RENEW_MS, openFileSession } from '@/utils/fileSession';
import { useEffect, useState } from 'react';

/**
 * Keeps the attachment cookie of this login alive while the console is open.
 * Returns false until the first one arrived (or failed): pictures requested
 * earlier would be refused and not be requested again.
 */
export const useFileSession = (token: string) => {
  const [openedFor, setOpenedFor] = useState('');

  useEffect(() => {
    if (!token) return;
    let stopped = false;
    const renew = () => openFileSession(token);
    renew().then(() => {
      if (!stopped) setOpenedFor(token);
    });
    const timer = setInterval(renew, FILE_SESSION_RENEW_MS);
    // timers do not run while the computer sleeps
    const onVisible = () => {
      if (!document.hidden) renew();
    };
    document.addEventListener('visibilitychange', onVisible);
    return () => {
      stopped = true;
      clearInterval(timer);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, [token]);

  return !token || openedFor === token;
};
