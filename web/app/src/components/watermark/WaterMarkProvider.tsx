'use client';
import React, { useMemo, useState } from 'react';
import dayjs from 'dayjs';
import { usePathname } from 'next/navigation';
import Watermark from './index';
import { useStore } from '@/provider';
import {
  watermarkLines,
  watermarkOpacity,
  watermarkSkipped,
} from '@/utils/watermark';

/**
 * Full-page watermark over every front-end page (documents, QA modal, widget,
 * mobile QA page, feedback) except the login page. It is a fixed layer above
 * dialogs that ignores the pointer, so clicks and scrolling go through.
 *
 * Shown only for the "hidden" and "visible" settings; a missing or unknown
 * setting means no watermark. Text: "<name> <time>" (the WeCom member's name,
 * or "访客"), then the custom text. The time is taken from the visitor's
 * computer when the page is opened.
 */
const WaterMarkProvider = () => {
  const { kbDetail, authInfo } = useStore();
  const pathname = usePathname();
  // fixed when the page opens; the text is only drawn into a canvas in the
  // browser, so a different server time never reaches the rendered HTML
  const [time] = useState(() => dayjs().format('YYYY-MM-DD HH:mm:ss'));

  const username = authInfo?.username;
  const custom = kbDetail?.settings?.watermark_content;
  // same array between renders, so the tile is drawn once
  const lines = useMemo(
    () => watermarkLines(username, time, custom),
    [username, time, custom],
  );

  const opacity = watermarkOpacity(kbDetail?.settings?.watermark_setting);
  if (opacity === null || watermarkSkipped(pathname)) return null;

  return <Watermark fullPage content={lines} opacity={opacity} />;
};

export default WaterMarkProvider;
