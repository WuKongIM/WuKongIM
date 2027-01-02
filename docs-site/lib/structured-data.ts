import { existsSync, readFileSync } from 'node:fs';
import path from 'node:path';
import type { Metadata } from 'next';
import type { Locale, NavigationEntry } from './navigation';
import { canonicalUrl, getRobotsMetadata, isPreviewBuild, resolveSiteUrl, siteUrl } from './shared';

/** Major AI search, answer-engine, and grounding user-agents welcomed on public docs. */
export const aiSearchCrawlerAgents = [
  'GPTBot',
  'OAI-SearchBot',
  'ChatGPT-User',
  'ClaudeBot',
  'Claude-SearchBot',
  'PerplexityBot',
  'Google-Extended',
  'Applebot-Extended',
] as const;

export interface StructuredFaqItem {
  question: string;
  answer: string;
}

export interface DocPageMetadataFields {
  title?: string;
  description?: string;
  seoTitle?: string;
  seoDescription?: string;
  keywords?: string[];
  faq?: StructuredFaqItem[];
}

const releaseDateHeadingPattern = /^## \[(v[^\]\r\n]+)\] - (\d{4})-(\d{2})-(\d{2})$/gm;

function assertValidCalendarDate(yearRaw: string, monthRaw: string, dayRaw: string): string {
  const year = Number(yearRaw);
  const month = Number(monthRaw);
  const day = Number(dayRaw);
  const candidate = new Date(Date.UTC(year, month - 1, day));
  if (
    !Number.isInteger(year) ||
    !Number.isInteger(month) ||
    !Number.isInteger(day) ||
    candidate.getUTCFullYear() !== year ||
    candidate.getUTCMonth() !== month - 1 ||
    candidate.getUTCDate() !== day
  ) {
    throw new Error(`CHANGELOG.md release heading has an invalid calendar date: ${yearRaw}-${monthRaw}-${dayRaw}`);
  }
  return `${yearRaw}-${monthRaw}-${dayRaw}`;
}

/**
 * Resolves the deterministic YYYY-MM-DD publication date of the latest release
 * heading in CHANGELOG.md so JSON-LD freshness never depends on wall-clock build time.
 */
export function resolveLatestReleaseDate(changelog: string): string {
  const firstMatch = releaseDateHeadingPattern.exec(changelog);
  releaseDateHeadingPattern.lastIndex = 0;
  if (!firstMatch) {
    throw new Error('CHANGELOG.md does not contain an exact release heading');
  }
  return assertValidCalendarDate(firstMatch[2], firstMatch[3], firstMatch[4]);
}

/** Loads the latest release YYYY-MM-DD date from the repository root CHANGELOG.md. */
export function loadCurrentReleaseDate(): string {
  const cwd = process.cwd();
  const cwdChangelog = path.join(cwd, 'CHANGELOG.md');
  const changelogPath = existsSync(cwdChangelog)
    ? cwdChangelog
    : path.join(cwd, '..', 'CHANGELOG.md');
  return resolveLatestReleaseDate(readFileSync(changelogPath, 'utf8'));
}

/**
 * Serializes a JSON-LD object safely for inline `<script type="application/ld+json">`
 * blocks by escaping `<`, `>`, `&`, and Unicode line separators.
 */
export function serializeJsonLd(value: unknown): string {
  return JSON.stringify(value)
    .replaceAll('<', '\\u003c')
    .replaceAll('>', '\\u003e')
    .replaceAll('&', '\\u0026')
    .replaceAll('\u2028', '\\u2028')
    .replaceAll('\u2029', '\\u2029');
}

export interface SoftwareApplicationJsonLdOptions {
  locale: Locale;
  releaseTag: string;
  dateModified: string;
  siteOrigin?: string;
}

/**
 * Builds Schema.org SoftwareApplication JSON-LD anchoring WuKongIM v3 entity
 * identity, single-binary cluster architecture, SDKs, and machine-readable specs.
 */
export function buildSoftwareApplicationJsonLd({
  locale,
  releaseTag,
  dateModified,
  siteOrigin = siteUrl,
}: SoftwareApplicationJsonLdOptions) {
  const origin = resolveSiteUrl(siteOrigin);
  const llmsUrl = new URL('/llms.txt', `${origin}/`).toString();
  const openApiUrl = new URL('/contracts/product-http.openapi.json', `${origin}/`).toString();

  return {
    '@context': 'https://schema.org',
    '@type': 'SoftwareApplication',
    name: 'WuKongIM',
    alternateName: 'WuKongIM v3',
    softwareVersion: releaseTag,
    dateModified,
    inLanguage: locale === 'zh' ? 'zh-CN' : 'en',
    applicationCategory: 'DeveloperApplication',
    applicationSubCategory:
      locale === 'zh'
        ? '开源单二进制实时消息、持久化 AI 流式与多 Agent 协同基础设施'
        : 'Open-Source Single-Binary Real-Time Messaging, Durable AI Streaming, and Multi-Agent Infrastructure',
    operatingSystem: 'Linux, macOS, Docker',
    programmingLanguage: 'Go',
    isAccessibleForFree: true,
    license: 'https://www.apache.org/licenses/LICENSE-2.0',
    codeRepository: 'https://github.com/WuKongIM/WuKongIM',
    url: canonicalUrl(`/${locale}`, origin),
    description:
      locale === 'zh'
        ? 'Apache-2.0 开源的自托管单二进制 Go 实时消息与持久化 AI 流式引擎：内置 Pebble 存储与 256 哈希槽 Multi-Raft 复制，单节点集群到多节点集群统一路径，无需 MySQL、Redis、Kafka 或 Etcd。'
        : 'Apache-2.0 open-source, self-hosted single-binary Go real-time messaging and durable AI streaming engine with built-in Pebble storage and 256-hash-slot Multi-Raft replication from a single-node cluster to multi-node clusters — no MySQL, Redis, Kafka, or Etcd required.',
    featureList:
      locale === 'zh'
        ? [
            '单二进制零外部中间件：内置 Pebble 存储与 256 哈希槽 Multi-Raft 一致性复制（无需 MySQL、Redis、Kafka 或 Etcd）',
            '统一集群模型：单机部署即为 256 槽单节点集群，在线平滑扩缩为多节点集群',
            '持久化 AI 流式回复（setting=2 + POST /message/event + POST /channel/messagesync 刷新与断线快照恢复）',
            '原生多 Agent 协同群聊（ChannelTypeAgentGroup = 12、wake_uids 选择性唤醒、Chain Guard 防循环与 wkagentmcp MCP 桥接）',
            '主推轻量 WuKongEasySDK（Web、iOS、Android、Flutter、HarmonyOS、Python、Rust、C#、C++）搭配受信业务后端 WuKongIM HTTP API',
            '经机器审计的云端实测：1,000,000 TCP + 300,000 WebSocket 并发长连接与 35,000 msg/s 三副本强一致吞吐',
          ]
        : [
            'Single Go binary with zero external middleware: built-in Pebble storage and 256-hash-slot Multi-Raft replication (no MySQL, Redis, Kafka, or Etcd)',
            'Unified cluster semantics from a 256-slot single-node cluster to multi-node clusters',
            'Durable AI streaming replies (setting=2 anchor + POST /message/event + POST /channel/messagesync reconnect recovery)',
            'Native multi-agent rooms (ChannelTypeAgentGroup = 12, wake_uids Selective Wakeup, Chain Guard loop protection, and wkagentmcp MCP server)',
            'Recommended thin WuKongEasySDK (Web, iOS, Android, Flutter, HarmonyOS, Python, Rust, C#, C++) paired with a trusted backend calling the WuKongIM HTTP API',
            'Audited cloud benchmark: 1,000,000 TCP + 300,000 WebSocket live connections and 35,000 msg/s 3-replica Raft throughput',
          ],
    subjectOf: [
      {
        '@type': 'DigitalDocument',
        name: 'WuKongIM v3 LLM Orientation & Route Index',
        url: llmsUrl,
      },
      {
        '@type': 'WebAPI',
        name: 'WuKongIM HTTP API OpenAPI 3.1 Specification',
        documentation: openApiUrl,
      },
    ],
  };
}

export interface DocPageJsonLdOptions {
  locale: Locale;
  url: string;
  headline: string;
  description: string;
  releaseTag: string;
  dateModified: string;
  faq?: readonly StructuredFaqItem[];
  siteOrigin?: string;
}

/**
 * Builds a Schema.org `@graph` containing `TechArticle` and an optional
 * `FAQPage` when structured Q&A pairs are present in page frontmatter.
 */
export function buildDocPageJsonLd({
  locale,
  url,
  headline,
  description,
  releaseTag,
  dateModified,
  faq,
  siteOrigin = siteUrl,
}: DocPageJsonLdOptions) {
  const origin = resolveSiteUrl(siteOrigin);
  const graph: Array<Record<string, unknown>> = [
    {
      '@type': 'TechArticle',
      headline,
      description,
      inLanguage: locale === 'zh' ? 'zh-CN' : 'en',
      url,
      dateModified,
      isPartOf: {
        '@type': 'WebSite',
        name: 'WuKongIM Docs',
        url: canonicalUrl(`/${locale}`, origin),
      },
      about: {
        '@type': 'SoftwareApplication',
        name: 'WuKongIM',
        softwareVersion: releaseTag,
        license: 'https://www.apache.org/licenses/LICENSE-2.0',
        codeRepository: 'https://github.com/WuKongIM/WuKongIM',
      },
    },
  ];

  if (faq && faq.length > 0) {
    const mainEntity = faq.map((item) => {
      const question = item.question.trim();
      const answer = item.answer.trim();
      if (!question || !answer) {
        throw new Error('FAQ question and answer must be non-empty');
      }
      return {
        '@type': 'Question',
        name: question,
        acceptedAnswer: {
          '@type': 'Answer',
          text: answer,
        },
      };
    });

    graph.push({
      '@type': 'FAQPage',
      url,
      inLanguage: locale === 'zh' ? 'zh-CN' : 'en',
      mainEntity,
    });
  }

  return {
    '@context': 'https://schema.org',
    '@graph': graph,
  };
}

/**
 * Resolves Next.js page Metadata while decoupling long search-intent
 * `seoTitle` / `seoDescription` fields from concise sidebar navigation labels.
 */
export function resolveDocPageMetadata(
  entry: NavigationEntry,
  pageData?: DocPageMetadataFields,
  preview = isPreviewBuild(),
  siteOrigin = siteUrl,
): Metadata {
  const isPublished = entry.status === 'published';
  const title = isPublished
    ? pageData?.seoTitle?.trim() || pageData?.title?.trim() || entry.label
    : entry.label;
  const description = isPublished
    ? pageData?.seoDescription?.trim() || pageData?.description?.trim() || entry.description
    : entry.description;
  const canonical = canonicalUrl(entry.url, siteOrigin);

  return {
    title,
    description,
    keywords: isPublished && pageData?.keywords?.length ? pageData.keywords : undefined,
    alternates: {
      canonical,
      languages: {
        zh: canonicalUrl(entry.url.replace(`/${entry.locale}/`, '/zh/'), siteOrigin),
        en: canonicalUrl(entry.url.replace(`/${entry.locale}/`, '/en/'), siteOrigin),
      },
    },
    robots: getRobotsMetadata(isPublished, preview),
    openGraph: isPublished
      ? {
          type: 'article',
          url: canonical,
          title,
          description,
        }
      : undefined,
  };
}
