// How long content takes to be drawn, counted frame by frame. Kept free of
// UI imports and of clocks so it can be unit tested.

/** 预览画完最多用多久（毫秒），超过就不能采纳 */
export const DRAW_LIMIT = 5000;
/** 这么久没有动静就是画完了；公式、提示等在正文显示以后 0.1 秒左右才画 */
const QUIET = 500;
/** 中间停这么久是在等图片等联网加载，不算用时 */
const PAUSE = 200;
/** 一帧用了这么久，说明页面一直在忙 */
const BUSY = 50;
/** 正文或流程图一直没有画出来时最多等多久 */
const GIVE_UP = 30_000;

export type DrawResult = 'done' | 'slow' | 'failed';

export class DrawMeter {
  private last: number;
  private quiet = 0;
  private waited = 0;
  /** 画的用时：页面在忙的时间，加上中间很短的停顿 */
  used = 0;

  constructor(now: number) {
    this.last = now;
  }

  /**
   * 每一帧调用一次，有结果以后不用再调用
   * @param changed 上一帧以来正文有没有变化
   * @param waiting 正文或者流程图还没有画出来
   */
  frame(
    now: number,
    changed: boolean,
    waiting: boolean,
  ): DrawResult | undefined {
    const gap = now - this.last;
    this.last = now;
    if (changed || gap > BUSY) {
      this.used += gap + (this.quiet <= PAUSE ? this.quiet : 0);
      this.quiet = 0;
    } else this.quiet += gap;
    if (this.used > DRAW_LIMIT) return 'slow';
    if (!waiting) return this.quiet >= QUIET ? 'done' : undefined;
    this.waited += gap;
    return this.waited > GIVE_UP ? 'failed' : undefined;
  }
}
