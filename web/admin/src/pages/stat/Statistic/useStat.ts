import { useAppSelector } from '@/store';
import { useEffect, useState } from 'react';
import { ActiveTab } from '.';

export type StatState = 'loading' | 'failed' | 'done';

/**
 * Loads one figure of the open knowledge base for the selected period. The
 * figures of another period are never shown under this one: they are
 * dropped when the period changes, also when their response comes late.
 */
export const useStat = <T>(
  tab: ActiveTab,
  request: (query: { kb_id: string; day: ActiveTab }) => Promise<T>,
): { data: T | null; state: StatState } => {
  const { kb_id = '' } = useAppSelector(state => state.config);
  const [result, setResult] = useState<{ data: T | null; state: StatState }>({
    data: null,
    state: 'loading',
  });

  useEffect(() => {
    if (!kb_id) return;
    let stale = false;
    setResult({ data: null, state: 'loading' });
    request({ kb_id, day: tab }).then(
      data => {
        if (!stale) setResult({ data, state: 'done' });
      },
      () => {
        // the request client showed why
        if (!stale) setResult({ data: null, state: 'failed' });
      },
    );
    return () => {
      stale = true;
    };
  }, [tab, kb_id]);

  return result;
};

/** What an empty card says: only a finished request means there is no data. */
export const emptyText = (state: StatState) =>
  ({ loading: '加载中', failed: '加载失败，请稍后重试', done: '暂无数据' })[
    state
  ];
