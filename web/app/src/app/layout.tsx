import CopyProtection from '@/components/copyProtection';
import ErrorComponent from '@/components/error';
import { ReaderMcpProvider } from '@/components/readerMcp';
import WaterMarkProvider from '@/components/watermark/WaterMarkProvider';
import StoreProvider from '@/provider';
import { ThemeStoreProvider } from '@/provider/themeStore';
import { getShareV1AppWebInfo } from '@/request/ShareApp';
import { getShareProV1AuthInfo } from '@/request/pro/ShareAuth';
import Script from 'next/script';
import { Box } from '@mui/material';
import { AppRouterCacheProvider } from '@mui/material-nextjs/v16-appRouter';
import type { Metadata, Viewport } from 'next';
import localFont from 'next/font/local';
import { headers, cookies } from 'next/headers';
import { getSelectorsByUserAgent } from 'react-device-detect';
import { getBasePath, getImagePath } from '@/utils';
import { basePathScript } from '@/utils/basePathScript';
import { resolveSourceCodeUrl } from '@/utils/sourceCodeUrl';
import {
  SHARE_PAGE_HEADER,
  SHARE_PAGE_TITLE,
  shareKbDetail,
} from '@/utils/shareLink';
import './globals.css';

const gilory = localFont({
  variable: '--font-gilory',
  src: [
    {
      path: '../assets/fonts/gilroy-bold-700.otf',
      weight: '700',
    },
    {
      path: '../assets/fonts/gilroy-medium-500.otf',
      weight: '400',
    },
    {
      path: '../assets/fonts/gilroy-regular-400.otf',
      weight: '300',
    },
  ],
});

export const viewport: Viewport = {
  width: 'device-width',
  initialScale: 1,
  maximumScale: 1,
  userScalable: false,
};

// 对外分享页（中间件加了 SHARE_PAGE_HEADER）：外人拿到的链接，预览卡片和页面
// 源码里不出现知识库的标题、简介、关键词和图标
const isSharePage = async () =>
  (await headers()).get(SHARE_PAGE_HEADER) === '1';

export async function generateMetadata(): Promise<Metadata> {
  const kbDetail: any = await getShareV1AppWebInfo();
  const basePath = getBasePath(kbDetail?.base_url || '');
  if (await isSharePage()) {
    return {
      metadataBase: new URL(process.env.TARGET || ''),
      title: SHARE_PAGE_TITLE,
      icons: { icon: `${basePath}/favicon.png` },
      openGraph: { title: SHARE_PAGE_TITLE },
    };
  }
  const icon = getImagePath(kbDetail?.settings?.icon || '', basePath);
  return {
    metadataBase: new URL(process.env.TARGET || ''),
    title: kbDetail?.settings?.title || 'Panda-Wiki',
    description: kbDetail?.settings?.desc || '',
    keywords: kbDetail?.settings?.keyword || '',
    icons: {
      icon: icon || `${basePath}/favicon.png`,
    },
    openGraph: {
      title: kbDetail?.settings?.title || 'Panda-Wiki',
      description: kbDetail?.settings?.desc || '',
      images: icon ? [icon] : [],
    },
  };
}

const Layout = async ({
  children,
}: Readonly<{
  children: React.ReactNode;
}>) => {
  const headersList = await headers();
  const userAgent = headersList.get('user-agent');
  const cookieStore = await cookies();
  const themeMode = (cookieStore.get('theme_mode')?.value || 'light') as
    | 'light'
    | 'dark';

  let error: any = null;

  const [kbDetailResolve, authInfoResolve] = await Promise.allSettled([
    getShareV1AppWebInfo(),
    getShareProV1AuthInfo({}),
  ]);

  const authInfo: any =
    authInfoResolve.status === 'fulfilled' ? authInfoResolve.value : undefined;
  const siteInfo: any =
    kbDetailResolve.status === 'fulfilled' ? kbDetailResolve.value : undefined;
  const kbDetail: any = (await isSharePage())
    ? shareKbDetail(siteInfo)
    : siteInfo;

  if (
    authInfoResolve.status === 'rejected' &&
    authInfoResolve.reason.code === 403
  ) {
    error = authInfoResolve.reason;
  }

  const { isMobile } = getSelectorsByUserAgent(userAgent || '') || {
    isMobile: false,
  };

  const basePath = getBasePath(kbDetail?.base_url || '');
  const sourceCodeUrl = resolveSourceCodeUrl(process.env.SOURCE_CODE_URL);

  return (
    <html lang='en'>
      <Script
        id='base-path'
        dangerouslySetInnerHTML={{
          __html: basePathScript(basePath),
        }}
      />
      <body
        className={`${gilory.variable} ${themeMode === 'dark' ? 'dark' : 'light'}`}
      >
        <AppRouterCacheProvider>
          <ThemeStoreProvider themeMode={themeMode}>
            <StoreProvider
              kbDetail={kbDetail}
              themeMode={themeMode || 'light'}
              mobile={isMobile}
              authInfo={authInfo}
              sourceCodeUrl={sourceCodeUrl}
            >
              <Box
                sx={{
                  bgcolor: 'background.paper',
                  height: error ? '100vh' : 'auto',
                }}
                id='app-theme-root'
              >
                {error ? (
                  <ErrorComponent error={error} />
                ) : (
                  <ReaderMcpProvider>{children}</ReaderMcpProvider>
                )}
              </Box>
              <WaterMarkProvider />
              <CopyProtection />
            </StoreProvider>
          </ThemeStoreProvider>
        </AppRouterCacheProvider>
      </body>
    </html>
  );
};

export default Layout;
