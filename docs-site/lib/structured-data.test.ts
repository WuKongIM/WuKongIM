import { describe, expect, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import HomePage, {
  generateMetadata as generateHomeMetadata,
} from '../app/[lang]/(home)/page';
import robots from '../app/robots';
import {
  aiSearchCrawlerAgents,
  buildDocPageJsonLd,
  buildSoftwareApplicationJsonLd,
  resolveDocPageMetadata,
  resolveLatestReleaseDate,
  serializeJsonLd,
} from './structured-data';
import type { NavigationEntry } from './navigation';

describe('GEO structured data, SEO metadata decoupling, and AI crawler contracts', () => {
  test('extracts the exact YYYY-MM-DD release date from CHANGELOG.md and rejects malformed dates', () => {
    const date = resolveLatestReleaseDate(`
## [Unreleased]

## [v3.4.6] - 2026-12-30

## [v3.4.5] - 2026-12-29
`);
    expect(date).toBe('2026-12-30');

    expect(() => resolveLatestReleaseDate('## [Unreleased]\n')).toThrow(
      'does not contain an exact release heading',
    );
    expect(() =>
      resolveLatestReleaseDate('## [v3.4.6] - 2026-13-40\n'),
    ).toThrow('invalid calendar date');
  });

  test('escapes HTML-breaking characters in JSON-LD while preserving valid JSON round-trip', () => {
    const payload = {
      '@context': 'https://schema.org',
      headline: 'Safe </script><script>alert(1)&test\u2028\u2029',
    };
    const serialized = serializeJsonLd(payload);

    expect(serialized).not.toContain('</script>');
    expect(serialized).not.toContain('<script>');
    expect(serialized).toContain('\\u003c/script\\u003e');
    expect(serialized).toContain('\\u0026');
    expect(serialized).not.toContain('\u2028');
    expect(serialized).not.toContain('\u2029');
    expect(JSON.parse(serialized)).toEqual(payload);
  });

  test('builds SoftwareApplication JSON-LD anchored to v3 single-binary cluster facts', () => {
    for (const locale of ['en', 'zh'] as const) {
      const ld = buildSoftwareApplicationJsonLd({
        locale,
        releaseTag: 'v3.4.6',
        dateModified: '2026-12-30',
      });

      expect(ld['@context']).toBe('https://schema.org');
      expect(ld['@type']).toBe('SoftwareApplication');
      expect(ld.name).toBe('WuKongIM');
      expect(ld.softwareVersion).toBe('v3.4.6');
      expect(ld.dateModified).toBe('2026-12-30');
      expect(ld.license).toBe('https://www.apache.org/licenses/LICENSE-2.0');
      expect(ld.isAccessibleForFree).toBe(true);
      expect(ld.applicationCategory).toBe('DeveloperApplication');
      expect(ld.codeRepository).toBe('https://github.com/WuKongIM/WuKongIM');
      expect(ld.url).toBe(`https://docs.githubim.com/${locale}/`);

      const serialized = JSON.stringify(ld);
      for (const required of [
        '256',
        'Multi-Raft',
        'Pebble',
        'WuKongEasySDK',
        'POST /message/event',
        'ChannelTypeAgentGroup',
        'wkagentmcp',
        'https://docs.githubim.com/llms.txt',
        'https://docs.githubim.com/contracts/product-http.openapi.json',
      ]) {
        expect(serialized).toContain(required);
      }
      for (const forbidden of [
        'standalone',
        'local cluster',
        'Product HTTP',
        '/message/event/sync',
        'wukongimuniappsdk',
      ]) {
        expect(serialized.toLowerCase()).not.toContain(forbidden.toLowerCase());
      }
    }
  });

  test('builds TechArticle and optional FAQPage @graph JSON-LD and rejects blank FAQ items', () => {
    const graphDoc = buildDocPageJsonLd({
      locale: 'en',
      url: 'https://docs.githubim.com/en/guide/product-overview/vs-openim/',
      headline: 'WuKongIM vs OpenIM: Single-Binary Go Engine vs Multi-Service IM Stack',
      description: 'Compare runtime footprint, database dependencies, and durable AI streaming.',
      releaseTag: 'v3.4.6',
      dateModified: '2026-12-30',
      faq: [
        {
          question: 'Does WuKongIM require MongoDB, MySQL, Redis, Kafka, or Etcd?',
          answer:
            'No. WuKongIM embeds Pebble storage and 256-hash-slot Multi-Raft replication in one Go binary.',
        },
      ],
    });

    expect(graphDoc['@context']).toBe('https://schema.org');
    expect(Array.isArray(graphDoc['@graph'])).toBe(true);
    expect(graphDoc['@graph']).toHaveLength(2);
    expect(graphDoc['@graph'][0]['@type']).toBe('TechArticle');
    expect(graphDoc['@graph'][1]['@type']).toBe('FAQPage');

    const withoutFaq = buildDocPageJsonLd({
      locale: 'zh',
      url: 'https://docs.githubim.com/zh/guide/core-concepts/messages/',
      headline: '消息',
      description: '消息生命周期与序号语义。',
      releaseTag: 'v3.4.6',
      dateModified: '2026-12-30',
    });
    expect(withoutFaq['@graph']).toHaveLength(1);
    expect(withoutFaq['@graph'][0]['@type']).toBe('TechArticle');

    expect(() =>
      buildDocPageJsonLd({
        locale: 'en',
        url: 'https://docs.githubim.com/en/guide/product-overview/comparison/',
        headline: 'Comparison',
        description: 'Desc',
        releaseTag: 'v3.4.6',
        dateModified: '2026-12-30',
        faq: [{ question: '   ', answer: 'Valid answer' }],
      }),
    ).toThrow('FAQ question and answer must be non-empty');
  });

  test('decouples long search-intent seoTitle/seoDescription from concise sidebar navigation labels', () => {
    const entry: NavigationEntry = {
      locale: 'en',
      domain: 'guide',
      slugs: ['product-overview', 'vs-openim'],
      url: '/en/guide/product-overview/vs-openim',
      label: 'vs OpenIM & Multi-Service IM',
      description: 'Short sidebar summary.',
      status: 'published',
      kind: 'page',
    };

    const overridden = resolveDocPageMetadata(
      entry,
      {
        title: 'WuKongIM vs OpenIM',
        description: 'Page lead description.',
        seoTitle:
          'WuKongIM vs OpenIM: Single-Binary Go Messaging Engine vs Multi-Service IM Stack',
        seoDescription:
          'Compare WuKongIM single-binary Pebble + 256-slot Multi-Raft against OpenIM microservices, MongoDB, Redis, and Kafka.',
        keywords: ['OpenIM alternative', 'single-binary Go IM', 'durable AI streaming'],
      },
      false,
    );

    expect(overridden.title).toBe(
      'WuKongIM vs OpenIM: Single-Binary Go Messaging Engine vs Multi-Service IM Stack',
    );
    expect(overridden.description).toContain('MongoDB, Redis, and Kafka');
    expect(overridden.keywords).toEqual([
      'OpenIM alternative',
      'single-binary Go IM',
      'durable AI streaming',
    ]);
    expect(overridden.openGraph?.title).toBe(overridden.title ?? undefined);
    expect(overridden.alternates?.canonical).toBe(
      'https://docs.githubim.com/en/guide/product-overview/vs-openim/',
    );
    expect(overridden.alternates?.languages).toEqual({
      zh: 'https://docs.githubim.com/zh/guide/product-overview/vs-openim/',
      en: 'https://docs.githubim.com/en/guide/product-overview/vs-openim/',
    });

    const fallback = resolveDocPageMetadata(
      entry,
      {
        title: 'Page Title',
        description: 'Page Description',
      },
      false,
    );
    expect(fallback.title).toBe('Page Title');
    expect(fallback.description).toBe('Page Description');

    const plannedEntry: NavigationEntry = { ...entry, status: 'planned' };
    const plannedMeta = resolveDocPageMetadata(plannedEntry, undefined, false);
    expect(plannedMeta.title).toBe(entry.label);
    expect(plannedMeta.openGraph).toBeUndefined();
    expect(plannedMeta.robots).toEqual({
      index: false,
      follow: true,
      googleBot: { index: false, follow: true },
    });
  });

  test('equips localized homepages with category-rich SEO metadata and embedded SoftwareApplication JSON-LD', async () => {
    const [enMeta, zhMeta, enHtml, zhHtml] = await Promise.all([
      generateHomeMetadata({ params: Promise.resolve({ lang: 'en' }) }),
      generateHomeMetadata({ params: Promise.resolve({ lang: 'zh' }) }),
      HomePage({ params: Promise.resolve({ lang: 'en' }) }).then(renderToStaticMarkup),
      HomePage({ params: Promise.resolve({ lang: 'zh' }) }).then(renderToStaticMarkup),
    ]);

    expect(String(enMeta.title)).toContain('Single-Binary Go');
    expect(String(enMeta.title)).toContain('AI Streaming');
    expect(String(enMeta.description)).toContain('256');
    expect(String(enMeta.description)).toContain('Pebble');
    expect(String(zhMeta.title)).toContain('单二进制');
    expect(String(zhMeta.title)).toContain('AI 流式');
    expect(String(zhMeta.description)).toContain('256');

    for (const html of [enHtml, zhHtml]) {
      expect(html).toContain('type="application/ld+json"');
      expect(html).toContain('"@type":"SoftwareApplication"');
      expect(html).toContain('https://docs.githubim.com/llms.txt');
    }
  });

  test('explicitly welcomes major AI search crawlers in production while keeping preview strictly disallowed', () => {
    const prevDocsPreview = process.env.DOCS_PREVIEW;
    const prevVercelEnv = process.env.VERCEL_ENV;
    try {
      process.env.DOCS_PREVIEW = 'false';
      process.env.VERCEL_ENV = 'production';
      const prodRobots = robots();
      const rules = Array.isArray(prodRobots.rules) ? prodRobots.rules : [prodRobots.rules];
      const allowedAgents = new Set(
        rules.flatMap((rule) =>
          Array.isArray(rule.userAgent) ? rule.userAgent : [rule.userAgent],
        ),
      );

      expect(allowedAgents.has('*')).toBe(true);
      for (const bot of aiSearchCrawlerAgents) {
        expect(allowedAgents.has(bot), `robots.ts missing explicit AI bot ${bot}`).toBe(true);
      }
      for (const rule of rules) {
        expect(rule.allow).toBe('/');
      }

      process.env.DOCS_PREVIEW = 'true';
      const previewRobots = robots();
      expect(previewRobots.rules).toEqual({ userAgent: '*', disallow: '/' });
    } finally {
      if (prevDocsPreview === undefined) delete process.env.DOCS_PREVIEW;
      else process.env.DOCS_PREVIEW = prevDocsPreview;
      if (prevVercelEnv === undefined) delete process.env.VERCEL_ENV;
      else process.env.VERCEL_ENV = prevVercelEnv;
    }
  });
});
