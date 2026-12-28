import ShareLinkView from '@/views/shareLink';
import type { Metadata } from 'next';

// 对外分享页：内容都在浏览器里按 # 后面的标识取，服务端只给页面框架，
// 不经过 CDN、页面缓存。不让搜索引擎收录，跳出去时不带地址。
export const metadata: Metadata = {
  title: '分享的文档',
  robots: { index: false, follow: false, nocache: true },
  referrer: 'no-referrer',
};

export const dynamic = 'force-dynamic';

export default function SharePage() {
  return <ShareLinkView />;
}
