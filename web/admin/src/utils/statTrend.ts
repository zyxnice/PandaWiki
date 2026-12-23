// The daily trend of the statistics page (Statistic/Trend.tsx): a day nothing
// was recorded of is shown as "no data", never as 0, and a day with missing
// hours says so.
import type { StatTrendDay } from '@/request/statTrend';

export type TrendMetric =
  | 'page_visit_count'
  | 'conversation_count'
  | 'session_count'
  | 'ip_count';

/**
 * - full: every hour of the day so far was recorded
 * - partial: some hours are missing, the figure is too low
 * - none: no hour was recorded, there is no figure
 */
export type TrendState = 'full' | 'partial' | 'none';

export const trendState = (day: StatTrendDay): TrendState => {
  if (day.hours === 0) return 'none';
  return day.hours < day.expected_hours ? 'partial' : 'full';
};

/** The figure of a day, null when there is none. */
export const trendValue = (
  day: StatTrendDay,
  metric: TrendMetric,
): number | null => (trendState(day) === 'none' ? null : (day[metric] ?? null));

/** What the tooltip says about a day besides its figures. */
export const trendNote = (day: StatTrendDay, isToday: boolean): string => {
  switch (trendState(day)) {
    case 'none':
      return isToday ? '今天还没有汇总的数据' : '没有数据';
    case 'partial':
      return `数据不完整：${day.expected_hours} 小时中缺 ${
        day.expected_hours - day.hours
      } 小时`;
    default:
      return isToday ? '今天，截至上一个整点' : '';
  }
};

/** One sentence about the days without or with incomplete data, '' when there are none. */
export const trendSummary = (days: StatTrendDay[]): string => {
  const past = days.slice(0, -1); // today is never complete
  const none = past.filter(day => trendState(day) === 'none').length;
  const partial = past.filter(day => trendState(day) === 'partial').length;
  const parts = [];
  if (none > 0) parts.push(`${none} 天没有数据`);
  if (partial > 0) parts.push(`${partial} 天数据不完整`);
  if (!parts.length) return '';
  return `其中 ${parts.join('，')}，上面的合计只包含有数据的时段；没有数据不等于没有访问。`;
};

/** Minutes the browser's time zone is ahead of UTC (480 for UTC+8). */
export const timezoneOffset = (now = new Date()) => -now.getTimezoneOffset();
