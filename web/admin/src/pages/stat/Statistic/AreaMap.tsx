import { TrendData } from '@/api';
import { getApiV1StatGeoCount } from '@/request/Stat';
import Nodata from '@/assets/images/nodata.png';
import Card from '@/components/Card';
import MapChart from '@/components/MapChart';
import { ChinaProvinceSortName } from '@/constant/area';
import { Box, Stack } from '@mui/material';
import { useMemo } from 'react';
import { ActiveTab, TimeList } from '.';
import { emptyText, useStat } from './useStat';

const AreaMap = ({ tab }: { tab: ActiveTab }) => {
  const { data, state } = useStat(tab, getApiV1StatGeoCount);
  const list = useMemo<TrendData[]>(() => {
    const provinces = new Map<string, number>();
    for (const [key, count] of Object.entries(
      (data || {}) as Record<string, number>,
    )) {
      const province = key.split('|')[1];
      const name = ChinaProvinceSortName[province] || province;
      if (name) provinces.set(name, (provinces.get(name) || 0) + count);
    }
    return Array.from(provinces, ([name, count]) => ({ name, count })).sort(
      (a, b) => b.count - a.count,
    );
  }, [data]);

  return (
    <Card
      sx={{
        flex: 1,
        bgcolor: 'background.paper3',
        position: 'relative',
      }}
    >
      <MapChart map='china' data={list} tooltipText={'用户数量'} />
      <Box
        sx={{
          position: 'absolute',
          left: 16,
          top: 16,
          fontSize: 16,
          fontWeight: 'bold',
        }}
      >
        用户分布
      </Box>
      <Box
        sx={{
          position: 'absolute',
          top: 16,
          right: 232,
          fontSize: 12,
          width: 100,
          textAlign: 'right',
          color: 'text.tertiary',
        }}
      >
        {TimeList.find(item => item.value === tab)?.label || ''}
      </Box>
      <Card
        sx={{
          bgcolor: '#fff',
          p: 2,
          position: 'absolute',
          width: 200,
          height: 260,
          overflow: 'auto',
          right: 16,
          top: 16,
        }}
      >
        {list.length > 0 ? (
          <Stack gap={1.5}>
            {list.map(it => (
              <Stack
                direction='row'
                alignItems='center'
                justifyContent={'space-between'}
                gap={2}
                key={it.name}
                sx={{ fontSize: 12 }}
              >
                <Stack>{it.name}</Stack>
                <Box sx={{ fontWeight: 700 }}>{it.count}</Box>
              </Stack>
            ))}
          </Stack>
        ) : (
          <Stack
            alignItems={'center'}
            justifyContent={'center'}
            sx={{ height: '100%', fontSize: 12, color: 'text.disabled' }}
          >
            <img src={Nodata} width={100} />
            {emptyText(state)}
          </Stack>
        )}
      </Card>
    </Card>
  );
};

export default AreaMap;
