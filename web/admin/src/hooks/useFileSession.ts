import { keepFileSession } from '@/utils/fileSession';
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
    const session = keepFileSession(token);
    session.ready.then(() => {
      if (!stopped) setOpenedFor(token);
    });
    return () => {
      stopped = true;
      session.stop();
    };
  }, [token]);

  return !token || openedFor === token;
};
