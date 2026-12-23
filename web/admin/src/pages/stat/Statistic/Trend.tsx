import Card from '@/components/Card';
import { getStatTrend, StatTrendDay } from '@/request/statTrend';
import {
  timezoneOffset,
  TrendMetric,
  trendNote,
  trendState,
  trendSummary,
  trendValue,
} from '@/utils/statTrend';
import {
  Box,
  Stack,
  ToggleButton,
  ToggleButtonGroup,
  useTheme,
} from '@mui/material';
import * as echarts from 'echarts';
import { useEffect, useRef, useState } from 'react';
import { ActiveTab } from '.';
import { emptyText, useStat } from './useStat';

const METRICS: { value: TrendMetric; label: string }[] = [
  { value: 'page_visit_count', label: '访问次数' },
  { value: 'conversation_count', label: '问答次数' },
  { value: 'session_count', label: '访问用户数' },
  { value: 'ip_count', label: '来源 IP 数' },
];

const FULL_COLOR = '#3248F2';
const PARTIAL_COLOR = '#A8B2F9';
const NONE_COLOR = '#E9EBF0';

const LegendItem = ({ color, label }: { color: string; label: string }) => (
  <Stack direction='row' alignItems='center' gap={0.5}>
    <Box sx={{ width: 8, height: 8, borderRadius: '2px', bgcolor: color }} />
    {label}
  </Stack>
);

const TrendChart = ({
  days,
  metric,
}: {
  days: StatTrendDay[];
  metric: TrendMetric;
}) => {
  const theme = useTheme();
  const ref = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!ref.current) return;
    const chart = echarts.init(ref.current, null, { renderer: 'svg' });
    const label = METRICS.find(it => it.value === metric)!.label;
    const axisText = { color: theme.palette.text.secondary, fontSize: 12 };
    chart.setOption({
      grid: { left: 0, right: 0, top: 12, bottom: 0, containLabel: true },
      tooltip: {
        trigger: 'axis',
        axisPointer: { type: 'shadow' },
        confine: true,
        formatter: (params: { dataIndex: number }[]) => {
          const day = days[params[0]?.dataIndex];
          if (!day) return '';
          const note = trendNote(day, params[0].dataIndex === days.length - 1);
          const rows =
            trendState(day) === 'none'
              ? ''
              : METRICS.map(
                  it =>
                    `<div style="display:flex;gap:24px;justify-content:space-between">${it.label}<b>${trendValue(day, it.value)}</b></div>`,
                ).join('');
          return `<div style="min-width:140px"><div>${day.date}</div>${rows}${
            note ? `<div>${note}</div>` : ''
          }</div>`;
        },
      },
      xAxis: {
        type: 'category',
        data: days.map(day => day.date.slice(5)),
        axisLine: { lineStyle: { color: theme.palette.divider } },
        axisTick: { show: false },
        axisLabel: axisText,
      },
      yAxis: [
        {
          type: 'value',
          minInterval: 1,
          axisLabel: axisText,
          splitLine: { lineStyle: { color: '#F2F3F5' } },
        },
        // only the height of the gray bands of days without data
        { type: 'value', min: 0, max: 1, show: false },
      ],
      series: [
        {
          name: label,
          type: 'bar',
          barMaxWidth: 24,
          barCategoryGap: '30%',
          emphasis: { disabled: true }, // the lighter colors mean something here
          data: days.map(day => ({
            value: trendValue(day, metric) ?? '-',
            itemStyle: {
              color: trendState(day) === 'partial' ? PARTIAL_COLOR : FULL_COLOR,
              borderRadius: [4, 4, 0, 0],
            },
          })),
        },
        {
          name: '没有数据',
          type: 'bar',
          yAxisIndex: 1,
          barGap: '-100%',
          barMaxWidth: 24,
          silent: true,
          emphasis: { disabled: true },
          itemStyle: { color: NONE_COLOR },
          data: days.map(day => (trendState(day) === 'none' ? 1 : '-')),
        },
      ],
    });
    const resize = () => chart.resize();
    window.addEventListener('resize', resize);
    return () => {
      window.removeEventListener('resize', resize);
      chart.dispose();
    };
  }, [days, metric, theme]);

  return <div ref={ref} style={{ width: '100%', height: 220 }} />;
};

/** Visits and questions by calendar day. */
const Trend = ({ tab }: { tab: Exclude<ActiveTab, 1> }) => {
  const [metric, setMetric] = useState<TrendMetric>('page_visit_count');
  const { data, state } = useStat(tab, ({ kb_id }) =>
    getStatTrend({ kb_id, day: tab, tz_offset: timezoneOffset() }),
  );
  const hasData = !!data?.some(day => trendState(day) !== 'none');
  const summary = data ? trendSummary(data) : '';

  return (
    <Card sx={{ p: 2, mt: 2, boxShadow: '0px 4px 8px rgba(0, 0, 0, 0.1)' }}>
      <Stack
        direction='row'
        alignItems='center'
        justifyContent='space-between'
        sx={{ mb: 2 }}
      >
        <Box sx={{ fontSize: 16, fontWeight: 'bold' }}>按天趋势</Box>
        <ToggleButtonGroup
          exclusive
          size='small'
          value={metric}
          onChange={(_, value: TrendMetric | null) => value && setMetric(value)}
        >
          {METRICS.map(it => (
            <ToggleButton
              key={it.value}
              value={it.value}
              sx={{ py: 0.25, fontSize: 12 }}
            >
              {it.label}
            </ToggleButton>
          ))}
        </ToggleButtonGroup>
      </Stack>
      {data && hasData ? (
        <TrendChart days={data} metric={metric} />
      ) : (
        <Stack
          alignItems='center'
          justifyContent='center'
          sx={{ height: 220, fontSize: 12, color: 'text.disabled' }}
        >
          {state === 'done' ? '这段时间没有数据' : emptyText(state)}
        </Stack>
      )}
      <Stack
        direction='row'
        flexWrap='wrap'
        columnGap={2}
        sx={{ mt: 1, fontSize: 12, lineHeight: '20px', color: 'text.tertiary' }}
      >
        <LegendItem color={FULL_COLOR} label='数据完整' />
        <LegendItem color={PARTIAL_COLOR} label='缺少部分小时，数字偏低' />
        <LegendItem color={NONE_COLOR} label='没有数据' />
        <span>按你电脑的时区划分日期，今天截至上一个整点。{summary}</span>
      </Stack>
    </Card>
  );
};

export default Trend;
