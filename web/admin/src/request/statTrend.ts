// Hand-written wrapper for the daily trend of the statistics page (backend
// handler/v1/stat.go, StatTrend).
import httpRequest from './httpClient';

/** The figures of one calendar day; null when nothing was recorded that day. */
export type StatTrendDay = {
  /** YYYY-MM-DD */
  date: string;
  /** hours with data */
  hours: number;
  /** hours there should be: 24, today the hours that are over */
  expected_hours: number;
  page_visit_count: number | null;
  conversation_count: number | null;
  /** added up from hourly counts, like the IP count */
  session_count: number | null;
  ip_count: number | null;
};

/** The last `day` calendar days including today, oldest first. */
export const getStatTrend = (query: {
  kb_id: string;
  day: 7 | 30 | 90;
  /** minutes the time zone of the days is ahead of UTC */
  tz_offset: number;
}) =>
  httpRequest<StatTrendDay[]>({
    path: '/api/v1/stat/trend',
    method: 'GET',
    query,
    format: 'json',
  });
