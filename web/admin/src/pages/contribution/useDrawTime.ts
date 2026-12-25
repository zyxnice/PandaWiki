import { DrawMeter, type DrawResult } from '@/utils/drawTime';
import { useEffect, useRef, useState } from 'react';

/**
 * 量子组件从开始渲染到全部画完用了多久。start 要在它们渲染之前取。页面在后台时浏览器不画，
 * 量不准：onHidden 时由调用的地方重新渲染、重新量。
 */
export function useDrawTime(
  start: number,
  isWaiting: (box: HTMLElement) => boolean,
  onDrawn: (result: DrawResult) => void,
  onHidden: () => void,
) {
  const box = useRef<HTMLDivElement>(null);
  const [isDone, setIsDone] = useState(false);
  useEffect(() => {
    const element = box.current;
    if (!element || isDone) return;
    if (document.hidden) return onHidden();
    const meter = new DrawMeter(start);
    let changed = true;
    // 图片、音视频加载时自己的变化不算
    const changes = new MutationObserver(records => {
      changed ||= records.some(
        ({ target }) =>
          !(target instanceof Element && target.closest('img, video, audio')),
      );
    });
    changes.observe(element, {
      childList: true,
      subtree: true,
      characterData: true,
    });
    let frame = 0;
    const next = () => {
      const result = meter.frame(
        performance.now(),
        changed,
        isWaiting(element),
      );
      changed = false;
      if (!result) {
        frame = requestAnimationFrame(next);
        return;
      }
      setIsDone(true);
      console.info(`preview: ${result}, ${Math.round(meter.used)} ms`);
      onDrawn(result);
    };
    frame = requestAnimationFrame(next);
    const onChange = () => document.hidden && onHidden();
    document.addEventListener('visibilitychange', onChange);
    return () => {
      cancelAnimationFrame(frame);
      changes.disconnect();
      document.removeEventListener('visibilitychange', onChange);
    };
  }, [start, isDone, isWaiting, onDrawn, onHidden]);
  return { box, isDone };
}
