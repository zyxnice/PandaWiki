import type { NextConfig } from 'next';

// Document content can come from imports, crawlers or the API, not only the
// editor, so the browser itself must refuse anything but http(s) pages in
// iframes (no data:/blob: documents) and plugins (<object>/<embed>).
// Only frame-src and object-src: no script policy, which would break Next.js
// and the admin-configured statistics code. frame-ancestors is not set, so the
// widget can still be embedded by other sites. /share (API) and /static-file
// (uploads, incl. PDFs opened directly) are excluded: they are not pages.
const CONTENT_SECURITY_POLICY = "frame-src http: https:; object-src 'none'";
const CSP_SOURCE = '/:path((?!(?:[^/]+/)?(?:share|static-file)/).*)';

const nextConfig: NextConfig = {
  distDir: 'dist',
  reactStrictMode: false,
  allowedDevOrigins: ['10.10.18.71'],
  output: 'standalone',
  assetPrefix: '/panda-wiki-app-assets',
  logging: {
    fetches: {
      fullUrl: true,
    },
  },
  images: {
    unoptimized: true,
  },
  transpilePackages: ['mermaid'],
  async headers() {
    return [
      {
        source: CSP_SOURCE,
        headers: [
          { key: 'Content-Security-Policy', value: CONTENT_SECURITY_POLICY },
        ],
      },
      {
        source: '/cap@0.0.6/:path*',
        headers: [
          {
            key: 'Cache-Control',
            value: 'public, max-age=31536000, must-revalidate',
          },
        ],
      },
    ];
  },
  async rewrites() {
    const rewritesPath = [];
    if (process.env.NODE_ENV === 'development') {
      rewritesPath.push(
        ...[
          {
            source: '/static-file/:path*',
            destination: `${process.env.STATIC_FILE_TARGET}/static-file/:path*`,
            basePath: false as const,
          },
          {
            source: '/:basePath/static-file/:path*',
            destination: `${process.env.STATIC_FILE_TARGET}/static-file/:path*`,
            basePath: false as const,
          },
          {
            source: '/share/v1/:path*',
            destination: `${process.env.TARGET}/share/v1/:path*`,
            basePath: false as const,
          },
          {
            source: '/:basePath/cap@0.0.6/:path*',
            destination: 'http://127.0.0.1:3010/cap@0.0.6/:path*',
            basePath: false as const,
          },
        ],
      );
    }
    // 知识库地址带路径时，页面按 /wiki/cap@0.0.6/... 加载验证码文件
    rewritesPath.push({
      source: '/:basePath/cap@0.0.6/:path*',
      destination: '/cap@0.0.6/:path*',
    });
    return rewritesPath;
  },
};

// No Sentry (withSentryConfig): it uploaded source maps to the upstream
// vendor's Sentry at build time and added a /monitoring tunnel that forwarded
// browser error reports and session replays there. This build sends nothing
// to external services.
export default nextConfig;
