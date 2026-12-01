import type { Metadata } from 'next';
import type { ReactNode } from 'react';
import { canonicalUrl } from '@/lib/shared';
import './v3-launch.css';

export const metadata: Metadata = {
  title: 'WuKongIM v3.0.0 正式发布 — 一个二进制，撑起整个实时通信底座',
  description:
    'WuKongIM v3.0.0 正式版发布：原生 256 哈希槽集群内核、全内置存储与 Raft 复制、零外部依赖、AI 流式消息与内嵌 Manager 控制台。',
  alternates: {
    canonical: canonicalUrl('/v3'),
  },
  openGraph: {
    title: 'WuKongIM v3.0.0 正式发布',
    description:
      '一个二进制，撑起整个实时通信底座。零外部数据库、缓存或消息队列依赖，单节点起跑，无缝扩展为生产集群。',
    url: canonicalUrl('/v3'),
    type: 'website',
  },
  icons: {
    icon: '/v3/assets/logo.png',
  },
};

export default function V3LaunchLayout({ children }: { children: ReactNode }) {
  return (
    <html lang="zh-CN" data-theme="dark" data-v3-launch="true" suppressHydrationWarning>
      <body>{children}</body>
    </html>
  );
}
