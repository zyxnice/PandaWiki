import { Box, Stack, useMediaQuery } from '@mui/material';
import { CusTabs } from '@ctzhian/ui';
import { useMemo, useState } from 'react';
import AreaMap from './AreaMap';
import ClientStat from './ClientStat';
import HostReferer from './HostReferer';
import HotDocs from './HotDocs';
import QAReferer from './QAReferer';
import RTVisitor from './RTVisitor';
import StatNote from './StatNote';
import Trend from './Trend';
import TypeCount from './TypeCount';
import { useAppSelector } from '@/store';
import { VersionCanUse } from '@/components/VersionMask';
import { useFeatureValueSupported } from '@/hooks';
import {
  BUSINESS_VERSION_PERMISSION,
  PROFESSION_VERSION_PERMISSION,
} from '@/constant/version';

export const TimeList = [
  { label: '近 24 小时', value: 1 },
  { label: '近 7 天', value: 7 },
  { label: '近 30 天', value: 30 },
  { label: '近 90 天', value: 90 },
];

export type ActiveTab = 1 | 7 | 30 | 90;

const Statistic = () => {
  const { license } = useAppSelector(state => state.config);
  // implemented by this repository (IMPLEMENTED_FEATURES), not tied to the
  // license edition
  const enabled = useFeatureValueSupported('trafficAnalysis');
  const [tab, setTab] = useState<ActiveTab>(1);
  const isWideScreen = useMediaQuery('(min-width:1190px)');

  const timeList = useMemo(() => {
    const isPro =
      enabled || PROFESSION_VERSION_PERMISSION.includes(license.edition!);
    const isBusiness =
      enabled || BUSINESS_VERSION_PERMISSION.includes(license.edition!);
    return [
      { label: '近 24 小时', value: 1, disabled: false },
      {
        label: (
          <Stack
            direction={'row'}
            alignItems={'center'}
            gap={0.5}
            sx={{ lineHeight: 1 }}
          >
            <span>近 7 天</span>
            <VersionCanUse
              permission={enabled ? undefined : PROFESSION_VERSION_PERMISSION}
              mode='icon'
            />
          </Stack>
        ),
        value: 7,
        disabled: !isPro,
      },
      {
        label: (
          <Stack
            direction={'row'}
            alignItems={'center'}
            gap={0.5}
            sx={{ lineHeight: 1 }}
          >
            <span>近 30 天</span>
            <VersionCanUse
              permission={enabled ? undefined : BUSINESS_VERSION_PERMISSION}
              mode='icon'
            />
          </Stack>
        ),
        value: 30,
        disabled: !isBusiness,
      },
      {
        label: (
          <Stack
            direction={'row'}
            alignItems={'center'}
            gap={0.5}
            sx={{ lineHeight: 1 }}
          >
            <span>近 90 天</span>
            <VersionCanUse
              permission={enabled ? undefined : BUSINESS_VERSION_PERMISSION}
              mode='icon'
            />
          </Stack>
        ),
        value: 90,
        disabled: !isBusiness,
      },
    ];
  }, [license, enabled]);

  return (
    <Box sx={{ p: 2 }}>
      <RTVisitor isWideScreen={isWideScreen} />
      <Box sx={{ py: 2 }}>
        <CusTabs
          list={timeList}
          value={tab}
          change={(value: ActiveTab) => setTab(value)}
        />
      </Box>
      <TypeCount tab={tab} />
      <StatNote tab={tab} />
      {tab !== 1 && <Trend tab={tab} />}
      <Stack
        direction={isWideScreen ? 'row' : 'column'}
        gap={2}
        alignItems={'stretch'}
        sx={{ my: 2 }}
      >
        <AreaMap tab={tab} />
        <Box sx={{ width: isWideScreen ? 400 : '100%' }}>
          <QAReferer tab={tab} />
        </Box>
      </Stack>
      <Stack
        direction={isWideScreen ? 'row' : 'column'}
        gap={2}
        alignItems={'stretch'}
      >
        <Box sx={{ width: isWideScreen ? 340 : '100%', flexShrink: 0 }}>
          <HostReferer tab={tab} />
        </Box>
        <Box sx={{ width: isWideScreen ? 340 : '100%', flexShrink: 0 }}>
          <HotDocs tab={tab} />
        </Box>
        <Box sx={{ width: isWideScreen ? 340 : '100%', flex: 1 }}>
          <ClientStat tab={tab} />
        </Box>
      </Stack>
    </Box>
  );
};

export default Statistic;
