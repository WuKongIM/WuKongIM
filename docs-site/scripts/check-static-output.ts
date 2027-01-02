import { fileURLToPath } from 'node:url';
import {
  domains,
  getAllNavigationEntries,
  getIndexedNavigationEntries,
  locales,
  type Locale,
} from '../lib/navigation';
import {
  productHTTPOpenAPIContractFiles,
  productHTTPManagementOpenAPIGroups,
  productHTTPMessagingOpenAPIGroups,
  productHTTPOpenAPIContracts,
  productHTTPOpenAPIReferenceGroups,
  productHTTPOpenAPIReferenceOperations,
  type ProductHTTPOpenAPIOperation,
} from '../lib/product-http-openapi';
import {
  currentImageTagToken,
  currentReleaseTagToken,
  resolveReleaseVersion,
} from '../lib/release-version';
import { canonicalUrl, isPreviewBuild, siteUrl } from '../lib/shared';
import { easySdkPlatforms, easySdkReleases } from '../lib/easy-sdk-version';
import { requiredLLMPreambleFacts } from '../lib/llms-txt';
import { nodeTransportServices } from '../lib/api-surface-contracts';
import {
  RSC_REFRESH_ORIGIN,
  RSC_REFRESH_URLS_FILE,
  findRSCRefreshURLInventoryIssues,
} from './generate-rsc-refresh-urls';

const out = new URL('../out/', import.meta.url);

export interface StaticHtmlPage {
  filePath: string;
  html: string;
}

export interface BrokenInternalLink {
  from: string;
  href: string;
  resolvedPath: string;
}

export interface StaticRoutePayloadIssue {
  route: string;
  outputPath: string;
  reason: 'missing' | 'empty' | 'html' | 'not-rsc';
}

function pageRoute(filePath: string): string {
  const normalized = filePath.replaceAll('\\', '/');
  if (normalized === 'index.html') return '/';
  if (normalized.endsWith('/index.html')) {
    return `/${normalized.slice(0, -'index.html'.length)}`;
  }
  return `/${normalized}`;
}

function outputCandidates(pathname: string): string[] {
  let decoded: string;
  try {
    decoded = decodeURIComponent(pathname);
  } catch {
    decoded = pathname;
  }

  const relative = decoded.replace(/^\/+/, '');
  if (!relative) return ['index.html'];
  if (relative.endsWith('/')) return [`${relative}index.html`];
  return [relative, `${relative}/index.html`];
}

/** Finds document links whose resolved path has no matching static-export artifact. */
export function findBrokenInternalLinks(
  pages: StaticHtmlPage[],
  outputPaths: ReadonlySet<string>,
): BrokenInternalLink[] {
  const broken = new Map<string, BrokenInternalLink>();

  for (const page of pages) {
    const base = new URL(pageRoute(page.filePath), 'https://static-output.invalid');
    const links = page.html.matchAll(
      /<a\b[^>]*\bhref=(?:"([^"]*)"|'([^']*)'|([^\s>]+))/gi,
    );

    for (const match of links) {
      const href = (match[1] ?? match[2] ?? match[3] ?? '').replaceAll('&amp;', '&');
      if (!href || href.startsWith('#') || href.startsWith('//')) continue;

      let resolved: URL;
      try {
        resolved = new URL(href, base);
      } catch {
        continue;
      }
      if (resolved.origin !== base.origin) continue;
      if (outputCandidates(resolved.pathname).some((candidate) => outputPaths.has(candidate))) {
        continue;
      }

      const finding = {
        from: page.filePath,
        href,
        resolvedPath: resolved.pathname,
      };
      broken.set(`${finding.from}\n${finding.href}\n${finding.resolvedPath}`, finding);
    }
  }

  return [...broken.values()].sort((a, b) =>
    `${a.from}\n${a.href}`.localeCompare(`${b.from}\n${b.href}`),
  );
}

function staticRoutePayloadPath(route: string): string {
  const relative = route.replace(/^\/+|\/+$/g, '');
  return relative ? `${relative}/index.txt` : 'index.txt';
}

/** Finds client routes that cannot be served from a distinct static RSC object. */
export function findStaticRoutePayloadIssues(
  routes: readonly string[],
  payloads: ReadonlyMap<string, string>,
): StaticRoutePayloadIssue[] {
  const issues: StaticRoutePayloadIssue[] = [];

  for (const route of routes) {
    const outputPath = staticRoutePayloadPath(route);
    const payload = payloads.get(outputPath);
    if (payload === undefined) {
      issues.push({ route, outputPath, reason: 'missing' });
      continue;
    }
    if (payload.length === 0) {
      issues.push({ route, outputPath, reason: 'empty' });
      continue;
    }

    const normalized = payload.trimStart();
    if (/^(?:<!doctype\s+html|<html\b)/i.test(normalized)) {
      issues.push({ route, outputPath, reason: 'html' });
      continue;
    }
    if (!/(?:^|\n)[0-9a-f]+:/.test(payload)) {
      issues.push({ route, outputPath, reason: 'not-rsc' });
    }
  }

  return issues;
}

/** Performs a small structural accessibility check; it is not a WCAG certification. */
export function getBasicAccessibilityIssues(html: string, locale: Locale): string[] {
  const issues: string[] = [];
  const htmlLanguage = html.match(
    /<html\b[^>]*\blang=(?:"([^"]+)"|'([^']+)'|([^\s>]+))/i,
  );
  const actualLanguage = htmlLanguage?.[1] ?? htmlLanguage?.[2] ?? htmlLanguage?.[3];
  if (actualLanguage !== locale) issues.push(`expected html lang=${locale}`);

  const mainCount = [...html.matchAll(/<main\b/gi)].length;
  if (mainCount !== 1) issues.push('expected exactly one main landmark');

  const headingCount = [...html.matchAll(/<h1\b/gi)].length;
  if (headingCount !== 1) issues.push('expected exactly one h1');

  for (const image of html.matchAll(/<img\b[^>]*>/gi)) {
    if (!/\balt\s*=/.test(image[0])) {
      issues.push('image is missing alt text');
      break;
    }
  }

  return issues;
}

async function text(path: string) {
  const file = Bun.file(new URL(path, out));
  if (!(await file.exists())) throw new Error(`missing static output: ${path}`);
  return file.text();
}

async function exists(path: string) {
  return Bun.file(new URL(path, out)).exists();
}

function visibleHtml(html: string) {
  return html.replace(/<script\b[\s\S]*?<\/script>/gi, '');
}

async function loadOutputInventory() {
  const outputPaths: string[] = [];
  const htmlPages: StaticHtmlPage[] = [];
  const staticRoutePayloads = new Map<string, string>();
  const cwd = fileURLToPath(out);

  for await (const filePath of new Bun.Glob('**/*').scan({ cwd, onlyFiles: true })) {
    const normalized = filePath.replaceAll('\\', '/');
    outputPaths.push(normalized);
    if (normalized.endsWith('.html')) {
      htmlPages.push({ filePath: normalized, html: await text(normalized) });
    }
    if (normalized === 'index.txt' || normalized.endsWith('/index.txt')) {
      staticRoutePayloads.set(normalized, await text(normalized));
    }
  }

  return {
    outputPaths: new Set(outputPaths),
    htmlPages,
    staticRoutePayloads,
  };
}

function normalizedRoute(pathname: string) {
  if (pathname === '/') return pathname;
  return pathname.replace(/\/+$/, '');
}

export async function checkStaticOutput() {
  const preview = isPreviewBuild();
  const releaseVersion = resolveReleaseVersion(
    await Bun.file(new URL('../../CHANGELOG.md', import.meta.url)).text(),
    process.env.DOCS_RELEASE_TAG,
  );

  for (const locale of locales) {
    const home = await text(`${locale}/index.html`);
    if (!home.includes(`href="/${locale}/sdk/easy/javascript/getting-started/"`)) {
      throw new Error(`${locale} home is missing the primary EasySDK Web entry`);
    }
    if (
      !home.includes('type="application/ld+json"') ||
      !home.includes('"@type":"SoftwareApplication"')
    ) {
      throw new Error(`${locale} home is missing SoftwareApplication JSON-LD`);
    }
    if (
      home.includes('phase-one') ||
      home.includes('Navigation ready · detailed content planned') ||
      home.includes('菜单骨架已就绪，正文规划中')
    ) {
      throw new Error(`${locale} home still contains obsolete phase-one publication copy`);
    }
    for (const domain of domains) {
      if (!home.includes(`href="/${locale}/${domain.key}/"`)) {
        throw new Error(`${locale} home is missing the ${domain.key} documentation entry`);
      }
    }

    for (const domain of domains) {
      await text(`${locale}/${domain.key}/index.html`);
    }

    for (const linuxOutput of [
      await text(`${locale}/server/deployment/linux/index.html`),
      await text(`llms.mdx/${locale}/server/deployment/linux/content.md`),
    ]) {
      if (
        !linuxOutput.includes(releaseVersion.tag) ||
        linuxOutput.includes(currentReleaseTagToken)
      ) {
        throw new Error(`${locale} Linux deployment did not resolve the current release tag`);
      }
    }
    for (const dockerOutput of [
      await text(`${locale}/server/deployment/docker/index.html`),
      await text(`llms.mdx/${locale}/server/deployment/docker/content.md`),
    ]) {
      if (
        !dockerOutput.includes(
          `ghcr.io/wukongim/wukongim:${releaseVersion.imageTag}`,
        ) ||
        dockerOutput.includes(currentImageTagToken)
      ) {
        throw new Error(`${locale} Docker deployment did not resolve the current image tag`);
      }
    }
  }

  const plannedRoutes = locales.flatMap((locale) =>
    getAllNavigationEntries(locale)
      .filter((entry) => entry.status === 'planned')
      .map((entry) => entry.url),
  );
  for (const route of plannedRoutes) {
    const planned = await text(`${route.slice(1)}/index.html`);
    if (!/<meta name="robots" content="[^"]*noindex/.test(planned)) {
      throw new Error(`planned page must carry a noindex directive: ${route}`);
    }
  }

  const compatibility = JSON.parse(await text('compatibility.json')) as {
    schema?: string;
    channel?: string;
    source_revision?: string;
    verified?: boolean;
    verification?: {
      status?: 'verified' | 'missing' | 'malformed' | 'mismatch';
      receipt_schema?: string;
    } | null;
    topology?: string;
    hash_slot_count?: number;
    sdk?: { package?: string; version?: string };
    sample?: {
      scenario?: string;
      node_requirement?: string;
      package_lock_sha256?: string;
    };
    runtime?: {
      node?: string;
      package_manager?: string;
      browser?: {
        engine?: string;
        playwright_package?: string;
        playwright_version?: string;
        revision?: string;
        browser_version?: string;
        other_browsers?: string;
      };
    };
    contracts?: { openapi?: string; compatibility?: string };
  };
  const requireVerified = process.env.WK_DOCS_REQUIRE_VERIFIED === '1';
  const verificationHasExactShape =
    compatibility.verification !== undefined &&
    compatibility.verification !== null &&
    typeof compatibility.verification === 'object' &&
    !Array.isArray(compatibility.verification) &&
    Object.keys(compatibility.verification).sort().join(',') === 'receipt_schema,status';
  const verificationIsConsistent =
    verificationHasExactShape &&
    typeof compatibility.verified === 'boolean' &&
    ['verified', 'missing', 'malformed', 'mismatch'].includes(
      compatibility.verification?.status ?? '',
    ) &&
    compatibility.verification?.receipt_schema ===
      'wukongim.docs.golden-path-verification/v1' &&
    compatibility.verified === (compatibility.verification?.status === 'verified');
  const verificationMeetsBuildMode = requireVerified
    ? compatibility.verified === true && compatibility.verification?.status === 'verified'
    : compatibility.verified === false && compatibility.verification?.status === 'missing';
  if (
    compatibility.schema !== 'wukongim.docs.compatibility/v1' ||
    compatibility.channel !== 'v3-beta-snapshot' ||
    !/^[a-f0-9]{40}([a-f0-9]{24})?$/.test(compatibility.source_revision ?? '') ||
    !verificationIsConsistent ||
    !verificationMeetsBuildMode ||
    compatibility.topology !== 'single-node cluster' ||
    compatibility.hash_slot_count !== 256 ||
    compatibility.sdk?.package !== 'wukongimjssdk' ||
    compatibility.sdk.version !== '1.3.5' ||
    compatibility.sample?.scenario !==
      'javascript-web-quickstart/alice-bob-reconnect-sync/v1' ||
    compatibility.sample.node_requirement !== '>=20.11' ||
    !/^[a-f0-9]{64}$/.test(compatibility.sample.package_lock_sha256 ?? '') ||
    compatibility.runtime?.node !== '22.12.0' ||
    compatibility.runtime.package_manager !== 'npm' ||
    compatibility.runtime.browser?.engine !== 'chromium' ||
    compatibility.runtime.browser.playwright_package !== '@playwright/test' ||
    compatibility.runtime.browser.playwright_version !== '1.62.1' ||
    compatibility.runtime.browser.revision !== '1234' ||
    compatibility.runtime.browser.browser_version !== '151.0.7922.34' ||
    compatibility.runtime.browser.other_browsers !== 'unverified' ||
    compatibility.contracts?.openapi !==
      '/contracts/javascript-web-quickstart.openapi.json' ||
    compatibility.contracts.compatibility !== '/compatibility.json'
  ) {
    throw new Error('compatibility.json does not identify the reproducible golden-path snapshot');
  }

  const openapi = JSON.parse(
    await text('contracts/javascript-web-quickstart.openapi.json'),
  ) as {
    paths?: Record<string, unknown>;
    'x-wukongim-scope'?: string;
  };
  const openapiPaths = Object.keys(openapi.paths ?? {});
  if (
    openapi['x-wukongim-scope'] !== 'non-exhaustive-v3-beta-snapshot' ||
    openapiPaths.join('\n') !== ['/user/token', '/route', '/channel/messagesync'].join('\n')
  ) {
    throw new Error('golden-path OpenAPI artifact escaped its three-endpoint Beta boundary');
  }

  const managementOpenAPI = JSON.parse(
    await text('contracts/product-http-management.openapi.json'),
  ) as {
    paths?: Record<string, Record<string, { security?: unknown[]; 'x-wukongim-trust'?: string }>>;
    'x-wukongim-scope'?: string;
  };
  const managementOpenAPIPaths = Object.keys(managementOpenAPI.paths ?? {});
  const expectedManagementOpenAPIOperations: Array<{ method: string; path: string }> = [];
  for (const group of productHTTPManagementOpenAPIGroups) {
    expectedManagementOpenAPIOperations.push(...group.operations);
  }
  const expectedManagementOpenAPIPaths = expectedManagementOpenAPIOperations.map(
    (operation) => operation.path,
  );
  if (
    managementOpenAPI['x-wukongim-scope'] !==
      'non-exhaustive-trusted-product-management-beta' ||
    managementOpenAPIPaths.join('\n') !== expectedManagementOpenAPIPaths.join('\n')
  ) {
    throw new Error('management OpenAPI artifact escaped its reviewed operation boundary');
  }
  for (const expected of expectedManagementOpenAPIOperations) {
    const operation = managementOpenAPI.paths?.[expected.path]?.[expected.method];
    if (
      operation?.['x-wukongim-trust'] !== 'trusted-backend-only' ||
      JSON.stringify(operation.security) !== '[]'
    ) {
      throw new Error(
        `management OpenAPI operation lost its trust boundary: ${expected.method.toUpperCase()} ${expected.path}`,
      );
    }
  }

  const messagingOpenAPI = JSON.parse(
    await text('contracts/product-http-messaging.openapi.json'),
  ) as {
    paths?: Record<string, Record<string, { security?: unknown[]; 'x-wukongim-trust'?: string }>>;
    'x-wukongim-scope'?: string;
  };
  const expectedMessagingOperations = productHTTPMessagingOpenAPIGroups.flatMap(
    (group) => group.operations,
  );
  if (
    messagingOpenAPI['x-wukongim-scope'] !==
      'non-exhaustive-trusted-message-sending-beta' ||
    expectedMessagingOperations.length !== 1 ||
    Object.keys(messagingOpenAPI.paths ?? {}).join('\n') !== '/message/send'
  ) {
    throw new Error('message-sending OpenAPI escaped its one-operation boundary');
  }
  for (const expected of expectedMessagingOperations) {
    const operation = messagingOpenAPI.paths?.[expected.path]?.[expected.method];
    if (
      operation?.['x-wukongim-trust'] !== 'trusted-backend-only' ||
      JSON.stringify(operation.security) !== '[]'
    ) {
      throw new Error('message-sending OpenAPI lost its trusted-backend boundary');
    }
  }

  const completeProductOpenAPI = JSON.parse(
    await text('contracts/product-http.openapi.json'),
  ) as {
    paths?: Record<
      string,
      Record<string, { security?: unknown[]; 'x-wukongim-trust'?: string }>
    >;
    'x-wukongim-scope'?: string;
  };
  const actualCompleteOperations = Object.entries(
    completeProductOpenAPI.paths ?? {},
  ).flatMap(([path, item]) => Object.keys(item).map((method) => `${method} ${path}`));
  const expectedCompleteOperations = productHTTPOpenAPIReferenceOperations.map(
    (operation) => `${operation.method} ${operation.path}`,
  );
  if (
    completeProductOpenAPI['x-wukongim-scope'] !==
      'complete-source-aligned-product-http-runtime' ||
    actualCompleteOperations.sort().join('\n') !==
      expectedCompleteOperations.sort().join('\n') ||
    expectedCompleteOperations.length === 0
  ) {
    throw new Error('complete WuKongIM HTTP API OpenAPI does not match the registered operations');
  }
  for (const operation of productHTTPOpenAPIReferenceOperations) {
    const contracted = completeProductOpenAPI.paths?.[operation.path]?.[operation.method];
    if (
      JSON.stringify(contracted?.security) !== '[]' ||
      !['trusted-backend-only', 'operator-only', 'node-local-operator-only'].includes(
        contracted?.['x-wukongim-trust'] ?? '',
      )
    ) {
      throw new Error(
        `complete WuKongIM HTTP API operation lost its trust boundary: ${operation.method.toUpperCase()} ${operation.path}`,
      );
    }
  }

  const operationsOpenAPI = JSON.parse(
    await text('contracts/operations-http.openapi.json'),
  ) as { paths?: Record<string, { get?: unknown }>; 'x-wukongim-scope'?: string };
  if (
    operationsOpenAPI['x-wukongim-scope'] !== 'operations-http-beta' ||
    Object.keys(operationsOpenAPI.paths ?? {}).sort().join('\n') !==
      ['/healthz', '/metrics', '/readyz', '/top/v1/snapshot'].join('\n') ||
    Object.values(operationsOpenAPI.paths ?? {}).some((item) => !item.get)
  ) {
    throw new Error('Operations HTTP OpenAPI lost its exact four-entry boundary');
  }

  const webhooksOpenAPI = JSON.parse(
    await text('contracts/webhooks.openapi.json'),
  ) as {
    paths?: Record<string, unknown>;
    webhooks?: Record<string, { post?: unknown }>;
    'x-wukongim-scope'?: string;
  };
  if (
    webhooksOpenAPI['x-wukongim-scope'] !== 'outbound-webhooks-beta' ||
    Object.keys(webhooksOpenAPI.paths ?? {}).length !== 0 ||
    Object.keys(webhooksOpenAPI.webhooks ?? {}).sort().join('\n') !==
      ['agent.loop_limit', 'msg.before_send', 'msg.notify', 'msg.offline', 'user.onlinestatus', 'user.session.status'].join('\n') ||
    Object.values(webhooksOpenAPI.webhooks ?? {}).some((item) => !item.post)
  ) {
    throw new Error('Webhook OpenAPI must use exactly six top-level webhooks');
  }

  const jsonRPCSchema = JSON.parse(
    await text('contracts/json-rpc.experimental.schema.json'),
  ) as { '$schema'?: string; 'x-wukongim-stability'?: string; anyOf?: unknown[] };
  if (
    jsonRPCSchema.$schema !== 'https://json-schema.org/draft/2020-12/schema' ||
    jsonRPCSchema['x-wukongim-stability'] !== 'experimental-easysdk-core-supported' ||
    jsonRPCSchema.anyOf?.length !== 16
  ) {
    throw new Error('JSON-RPC codec Schema lost its bounded EasySDK support boundary');
  }

  const operationFacts: Record<string, string[]> = {
    setQuickstartUserToken: ['device_flag'],
    getQuickstartGatewayRoute: ['wss_addr'],
    syncQuickstartChannelMessages: ['pull_mode', 'LegacyMessage', 'message_idstr', '10000'],
    addChannelSubscribers: ['subscribers', 'minItems: 1'],
    setTemporaryChannelSubscribers: ['uids'],
    listConversations: [
      'completed_coverage',
      'ConversationListResponse',
      'ConversationLastMessage',
      'message_idstr',
      'payload',
      'tombstones_retained_since',
    ],
    sendChannelMessage: [
      'SendMessageRequest',
      'client_msg_no',
      'payload',
      'reason',
    ],
  };
  function contractFacts(operation: ProductHTTPOpenAPIOperation) {
    return [
      ...(operationFacts[operation.slug] ?? []),
      'MaintenanceError',
      'restore maintenance is active',
    ];
  }
  for (const locale of locales) {
    for (const group of productHTTPOpenAPIReferenceGroups) {
      const indexHtml = visibleHtml(
        await text(`${locale}/api/product-http/${group.slug}/index.html`),
      );
      for (const operation of group.operations) {
        const href = `/${locale}/api/product-http/${group.slug}/${operation.slug}`;
        if (!indexHtml.includes(href)) {
          throw new Error(`${locale} WuKongIM HTTP API ${group.slug} index is missing ${href}`);
        }
      }

      if (indexHtml.includes('Request Body') || indexHtml.includes('请求主体')) {
        throw new Error(`${locale} WuKongIM HTTP API ${group.slug} index is not concise`);
      }
      const indexMarkdown = await text(
        `llms.mdx/${locale}/api/product-http/${group.slug}/content.md`,
      );
      const normalizedIndexMarkdown = indexMarkdown.replaceAll('\\_', '_');
      for (const deferral of group.deferrals?.items ?? []) {
        for (const fact of [...deferral.routes, deferral.reason[locale]]) {
          if (!indexHtml.includes(fact) || !normalizedIndexMarkdown.includes(fact)) {
            throw new Error(
              `${locale} WuKongIM HTTP API ${group.slug} index is missing deferral: ${fact}`,
            );
          }
        }
      }
    }

    for (const operation of productHTTPOpenAPIReferenceOperations) {
      const route = `${locale}/api/product-http/${operation.groupSlug}/${operation.slug}`;
      const html = visibleHtml(await text(`${route}/index.html`));
      for (const fact of [operation.method.toUpperCase(), operation.path]) {
        if (!html.includes(fact)) {
          throw new Error(`${route} page is missing OpenAPI fact: ${fact}`);
        }
      }
      const requestBodyLabel = locale === 'zh' ? '请求主体' : 'Request Body';
      const responseBodyLabel = locale === 'zh' ? '响应主体' : 'Response Body';
      const contractPaths = productHTTPOpenAPIContracts[
        operation.contract
      ].document.paths as Record<
        string,
        Record<string, { requestBody?: unknown }>
      >;
      const contractPathItem = contractPaths[operation.path] as
        | Record<string, { requestBody?: unknown }>
        | undefined;
      const contractOperation = contractPathItem?.[operation.method];
      if (contractOperation?.requestBody && !html.includes(requestBodyLabel)) {
        throw new Error(`${route} is missing its request schema`);
      }
      if (!html.includes(responseBodyLabel)) {
        throw new Error(`${route} is missing its response schema`);
      }
      if (/<form\b/i.test(html) || /<button\b[^>]*\btype=["']submit["']/i.test(html)) {
        throw new Error(`${route} exposes an interactive playground`);
      }

      const markdown = await text(`llms.mdx/${route}/content.md`);
      for (const fact of [
        `\`${operation.method.toUpperCase()}\``,
        `\`${operation.path}\``,
        ...contractFacts(operation),
        '| `503` |',
      ]) {
        if (!markdown.includes(fact)) {
          throw new Error(`${route} Markdown is missing OpenAPI fact: ${fact}`);
        }
      }
    }

    const errorsHtml = visibleHtml(
      await text(`${locale}/api/product-http/errors/index.html`),
    );
    for (const fact of ['400', '503 maintenance', 'restore maintenance is active']) {
      if (!errorsHtml.includes(fact)) {
        throw new Error(`${locale} WuKongIM HTTP API error guide is missing shared fact: ${fact}`);
      }
    }
  }

  for (const locale of locales) {
    for (const entry of getIndexedNavigationEntries(locale)) {
      const published = await text(`${entry.url.slice(1)}/index.html`);
      const noindex = /<meta name="robots" content="[^"]*noindex/.test(published);
      if (preview ? !noindex : noindex) {
        throw new Error(
          preview
            ? `preview page must carry a noindex directive: ${entry.url}`
            : `published page must be indexable: ${entry.url}`,
        );
      }
      if (!published.includes(canonicalUrl(entry.url))) {
        throw new Error(`published page is missing its trailing-slash canonical: ${entry.url}`);
      }
    }
  }

  const sitemap = await text('sitemap.xml');
  const sitemapUrls = [...sitemap.matchAll(/<loc>(.*?)<\/loc>/g)].map((match) => match[1]);
  const expectedSitemapPaths = locales.flatMap((locale) => [
    `/${locale}`,
    ...getIndexedNavigationEntries(locale).map((entry) => entry.url),
  ]);
  const actualSitemapPaths = sitemapUrls.map((url) => normalizedRoute(new URL(url).pathname));
  if (actualSitemapPaths.sort().join('\n') !== expectedSitemapPaths.sort().join('\n')) {
    throw new Error(
      `sitemap routes differ from the publication registry:\n${actualSitemapPaths.join('\n')}`,
    );
  }
  for (const url of sitemapUrls) {
    const parsed = new URL(url);
    if (parsed.origin !== siteUrl || !parsed.pathname.endsWith('/')) {
      throw new Error(`sitemap URL is not a normalized canonical page URL: ${url}`);
    }
  }
  if (sitemap.includes('<lastmod>')) {
    throw new Error('sitemap must not synthesize lastModified from the build time');
  }
  for (const route of plannedRoutes) {
    if (sitemap.includes(route)) {
      throw new Error(`planned page must not appear in sitemap.xml: ${route}`);
    }
  }

  for (const locale of locales) {
    const quickstartMarkdown = await text(
      `llms.mdx/${locale}/sdk/javascript/quickstart/content.md`,
    );
    for (const fact of [
      'wukongimjssdk@1.3.5',
      'ConnectStatus.Connected',
      'sdk.chatManager.send',
      'wss://',
    ]) {
      if (!quickstartMarkdown.includes(fact)) {
        throw new Error(`${locale} quickstart Markdown is missing shared fact: ${fact}`);
      }
    }
    const reasonMarkdown = await text(
      `llms.mdx/${locale}/api/dictionaries/reason-codes/content.md`,
    );
    for (const fact of ['ReasonUnknown', 'ReasonMessageSeqExhausted']) {
      if (!reasonMarkdown.includes(fact)) {
        throw new Error(`${locale} ReasonCode Markdown is missing shared fact: ${fact}`);
      }
    }
    const protocolDictionaryFacts = {
      'channel-types': ['| 1 | `ChannelTypePerson` |', '| 12 | `ChannelTypeAgentGroup` |', '| 13 | `ChannelTypeThread` |'],
      'device-flags': [
        '| 0 | `APP` |',
        '| 99 | `SYSTEM` |',
        '| 0 | `DeviceLevelSlave` |',
        '| 1 | `DeviceLevelMaster` |',
      ],
      'message-flags': [
        '| 0 | `NoPersist` |',
        '| 3 | `DUP` |',
        '| 128 | `SettingReceiptEnabled` |',
        '| 2 | `SettingStream` |',
      ],
    } as const;
    for (const [dictionary, facts] of Object.entries(protocolDictionaryFacts)) {
      const markdown = await text(
        `llms.mdx/${locale}/api/dictionaries/${dictionary}/content.md`,
      );
      for (const fact of facts) {
        if (!markdown.includes(fact)) {
          throw new Error(`${locale} ${dictionary} Markdown is missing shared fact: ${fact}`);
        }
      }
    }

    const clientProtocolFacts = {
      'connection-lifecycle': [
        'CONNECT',
        'CONNACK',
        'PING',
        'SENDACK',
        'RECVACK',
        'ReasonAuthFail',
        'ReasonClientKeyIsEmpty',
        'ReasonProtocolUpgradeRequired',
        'TLS',
      ],
      'packet-types': [
        'UNKNOWN',
        'CONNECT',
        'SENDACK',
        'RECVACK',
        'EVENT',
        'terminal-fence',
        'fail closed',
      ],
      'tcp-binary': [
        'remaining_length',
        'WebSocket v13',
        '1 MiB',
        'PING/PONG',
      ],
      'json-rpc': ['JSON-RPC', 'ping', 'connect', 'subscribe'],
      encryption: ['X25519', 'CBC', 'MD5', 'TLS'],
    } as const;
    for (const [page, facts] of Object.entries(clientProtocolFacts)) {
      const markdown = await text(
        `llms.mdx/${locale}/api/client-protocols/${page}/content.md`,
      );
      const html = visibleHtml(
        await text(`${locale}/api/client-protocols/${page}/index.html`),
      );
      for (const fact of facts) {
        if (!markdown.includes(fact) || !html.includes(fact)) {
          throw new Error(`${locale} ${page} output is missing protocol fact: ${fact}`);
        }
      }
    }
    const protocolIndexMarkdown = await text(
      `llms.mdx/${locale}/api/client-protocols/content.md`,
    );
    const protocolIndexHtml = visibleHtml(
      await text(`${locale}/api/client-protocols/index.html`),
    );
    for (const fact of ['JSON-RPC', 'DISCONNECT', 'EVENT']) {
      if (!protocolIndexMarkdown.includes(fact) || !protocolIndexHtml.includes(fact)) {
        throw new Error(`${locale} client-protocol index is missing boundary: ${fact}`);
      }
    }

    const alignedSurfaceFacts = {
      'operations-http/health-and-readiness': ['/healthz', '/readyz', '503'],
      'operations-http/metrics': ['/metrics', 'Prometheus'],
      'operations-http/read-only': ['/top/v1/snapshot', '/debug/', '/bench/v1/', '/debug/diagnostics/send-attempts/query'],
      'operations-http/stability': ['auth_on=false', 'Manager', 'Node transport'],
      'webhooks/events': ['msg.notify', 'msg.offline', 'user.onlinestatus', 'user.session.status', 'agent.loop_limit'],
      'webhooks/payloads': ['message_idstr', 'compress_to_uids', 'msg.notify', 'user.session.status', 'agent.loop_limit'],
      'webhooks/reliability-and-security': ['HTTP `200`', 'X-WK-Timestamp', 'X-WK-Signature'],
      'specifications/openapi': [
        '/contracts/product-http.openapi.json',
        '/contracts/operations-http.openapi.json',
        '/contracts/webhooks.openapi.json',
      ],
      'specifications/json-rpc-schema': [
        '/contracts/json-rpc.experimental.schema.json',
        'Experimental',
      ],
      'interface-inventory': ['113', '114', '115', '116', '117', String(nodeTransportServices.length), 'slot_agent_group_read', 'delivery_push_batch', 'channel_quorum_exchange_compact', 'node_send_permissions_binary', 'message_event_delivery', 'slot_message_updates', 'node_message_updates', 'node_permission_metadata_batch', 'node_runtime_metadata_batch', 'message_update_hint', 'slot_identity_metadata', 'manager_node_config_document', 'slot_mqtt_metadata', 'mqtt_owner', 'presence_control', '/manager/nodes/:node_id/config/toml', 'cluster_health', '/plugin/start'],
    } as const;
    for (const [page, facts] of Object.entries(alignedSurfaceFacts)) {
      const markdown = await text(`llms.mdx/${locale}/api/${page}/content.md`);
      for (const fact of facts) {
        if (!markdown.includes(fact)) {
          throw new Error(`${locale} ${page} Markdown is missing aligned fact: ${fact}`);
        }
      }
    }

    const migrationMarkdown = await text(
      `llms.mdx/${locale}/sdk/javascript/advanced/offline-and-uniapp/content.md`,
    );
    for (const fact of [
      'syncMessagesCallback',
      'wukongimuniappsdk',
      'wukongimjssdk@1.3.5',
      'config.platform',
    ]) {
      if (!migrationMarkdown.includes(fact)) {
        throw new Error(`${locale} JavaScript migration Markdown is missing fact: ${fact}`);
      }
    }

    const acceptanceMarkdown = await text(
      `llms.mdx/${locale}/guide/integration/acceptance/content.md`,
    );
    for (const fact of ['Alice', 'WuKongIM HTTP API', 'TLS/WSS']) {
      if (!acceptanceMarkdown.includes(fact)) {
        throw new Error(`${locale} release-check Markdown is missing fact: ${fact}`);
      }
    }

    const comparisonMarkdown = await text(
      `llms.mdx/${locale}/guide/product-overview/comparison/content.md`,
    );
    for (const fact of ['SSE', 'Socket.IO', 'Centrifugo', 'Supabase Realtime', 'OpenIM', '256']) {
      if (!comparisonMarkdown.includes(fact)) {
        throw new Error(`${locale} comparison Markdown is missing fact: ${fact}`);
      }
    }

    for (const [selectionSlug, facts] of Object.entries({
      'vs-openim': ['OpenIM', 'MongoDB', 'Pebble', 'Multi-Raft', '35,000'],
      'vs-centrifugo': ['Centrifugo', 'Socket.IO', 'message_seq', 'no_persist=1'],
      'durable-ai-streaming': ['SSE', 'setting=2', 'POST /message/event', 'ChannelTypeAgentGroup'],
    })) {
      const selectionMarkdown = await text(
        `llms.mdx/${locale}/guide/product-overview/${selectionSlug}/content.md`,
      );
      const selectionHtml = await text(
        `${locale}/guide/product-overview/${selectionSlug}/index.html`,
      );
      for (const fact of facts) {
        if (!selectionMarkdown.includes(fact)) {
          throw new Error(`${locale} ${selectionSlug} Markdown is missing fact: ${fact}`);
        }
      }
      if (
        !selectionHtml.includes('"@type":"TechArticle"') ||
        !selectionHtml.includes('"@type":"FAQPage"')
      ) {
        throw new Error(`${locale} ${selectionSlug} HTML is missing TechArticle/FAQPage JSON-LD`);
      }
    }

    const aiAgentsMarkdown = await text(
      `llms.mdx/${locale}/guide/integration/ai-agents/content.md`,
    );
    for (const fact of ['wukongim-dev', 'WK_NODE_ID=1', 'message_idstr', 'POST /message/event']) {
      if (!aiAgentsMarkdown.includes(fact)) {
        throw new Error(`${locale} ai-agents Markdown is missing fact: ${fact}`);
      }
    }
  }

  const llmsIndex = await text('llms.txt');
  const llmsFull = await text('llms-full.txt');
  for (const preambleFact of requiredLLMPreambleFacts) {
    if (!llmsIndex.includes(preambleFact)) {
      throw new Error(`llms.txt is missing orientation preamble fact: ${preambleFact}`);
    }
    if (!llmsFull.includes(preambleFact)) {
      throw new Error(`llms-full.txt is missing orientation preamble fact: ${preambleFact}`);
    }
  }
  for (const fact of [
    'const: `200`',
    'Referenced schema — `LegacyMessage`',
    '`message_idstr`',
    '`/tmpchannel/subscriber_set`',
    '`completed_coverage`',
    'Referenced schema — `ConversationLastMessage`',
    '`payload`',
    '`tombstones_retained_since`',
    '`CompatibilityError`',
    '`MaintenanceError`',
    'restore maintenance is active',
    '`SendMessageRequest`',
    '`client_msg_no`',
    '`RetryRequiredError`',
    '| 0 | `UNKNOWN` |',
    '| 12 | `EVENT` |',
    '`ReasonClientKeyIsEmpty`',
    '`/user/systemuids_add_to_cache`',
    '`/channel/whitelist`',
    '`/conversation/sync`',
    'WebSocket v13',
    'AES-128-CBC',
    'msg.notify',
    '/contracts/operations-http.openapi.json',
    '/contracts/webhooks.openapi.json',
  ]) {
    if (!llmsFull.includes(fact)) {
      throw new Error(`llms-full.txt is missing OpenAPI fact: ${fact}`);
    }
  }
  const llms = `${llmsIndex}\n${llmsFull}`;
  for (const locale of locales) {
    for (const entry of getIndexedNavigationEntries(locale)) {
      if (!llms.includes(entry.url)) {
        throw new Error(`missing published LLM route: ${entry.url}`);
      }
      await text(`llms.mdx${entry.url}/content.md`);
    }
  }
  for (const route of plannedRoutes) {
    if (llmsIndex.includes(route)) {
      throw new Error(`planned page must not appear in llms.txt: ${route}`);
    }
    if (await exists(`llms.mdx${route}/content.md`)) {
      throw new Error(`planned page has per-page Markdown output: ${route}`);
    }
  }

  const searchPayload = await text('api/search');
  for (const [name, output] of [['llms.txt', llmsIndex], ['llms-full.txt', llmsFull], ['api/search', searchPayload]]) {
    if (output.includes('WK_EASYSDK_')) throw new Error(`${name} contains unresolved EasySDK metadata`);
  }
  for (const locale of locales) {
    for (const slug of ['', 'examples', ...easySdkPlatforms.map((platform) => `${platform}/getting-started`)]) {
      const route = `${locale}/sdk/easy${slug ? `/${slug}` : ''}`;
      const markdown = await text(`llms.mdx/${route}/content.md`);
      if (markdown.includes('WK_EASYSDK_')) throw new Error(`${route} Markdown contains unresolved EasySDK metadata`);
      const html = visibleHtml(await text(`${route}/index.html`));
      for (const platform of easySdkPlatforms) {
        if (slug !== '' && slug !== `${platform}/getting-started`) continue;
        const version = easySdkReleases[platform].version;
        if (!html.includes(version) || !markdown.includes(version)) {
          throw new Error(`${route} does not render the selected ${platform} version ${version}`);
        }
      }
    }
  }
  const search = JSON.parse(searchPayload) as {
    type: string;
    data: Record<
      string,
      {
        internalDocumentIDStore: { internalIdToId: string[] };
        docs?: { docs?: Record<string, { page_id?: string; content?: string }> };
      }
    >;
  };
  if (search.type !== 'i18n') throw new Error('search index must be locale-aware');
  if (Object.keys(search.data).sort().join(',') !== 'en,zh') {
    throw new Error('search index must contain exactly the en and zh locales');
  }
  for (const locale of locales) {
    const ids = search.data[locale]?.internalDocumentIDStore.internalIdToId ?? [];
    if (ids.length === 0 || ids.some((id) => !id.startsWith(`/${locale}/`))) {
      throw new Error(`${locale} search index contains cross-language documents`);
    }
    for (const entry of getIndexedNavigationEntries(locale)) {
      if (!ids.includes(entry.url)) {
        throw new Error(`${locale} search index is missing ${entry.url}`);
      }
    }
    const localePlannedRoutes = plannedRoutes.filter((route) => route.startsWith(`/${locale}/`));
    if (ids.some((id) => localePlannedRoutes.includes(id))) {
      throw new Error(`${locale} search index contains a planned page`);
    }
    const indexedDocuments = Object.values(search.data[locale]?.docs?.docs ?? {});
    for (const group of productHTTPOpenAPIReferenceGroups) {
      const pageId = `/${locale}/api/product-http/${group.slug}`;
      for (const deferral of group.deferrals?.items ?? []) {
        for (const fact of [...deferral.routes, deferral.reason[locale]]) {
          if (
            !indexedDocuments.some(
              (document) =>
                document.page_id === pageId &&
                document.content?.replaceAll('\\_', '_').includes(fact),
            )
          ) {
            throw new Error(
              `${locale} search index is missing deferral for ${pageId}: ${fact}`,
            );
          }
        }
      }
    }
    for (const operation of productHTTPOpenAPIReferenceOperations) {
      const pageId = `/${locale}/api/product-http/${operation.groupSlug}/${operation.slug}`;
      for (const fact of [operation.path, ...contractFacts(operation)]) {
        if (
          !indexedDocuments.some(
            (document) => document.page_id === pageId && document.content?.includes(fact),
          )
        ) {
          throw new Error(
            `${locale} search index is missing OpenAPI fact for ${pageId}: ${fact}`,
          );
        }
      }
    }
    for (const [page, facts] of Object.entries({
      'connection-lifecycle': [
        'CONNECT',
        'CONNACK',
        'RECVACK',
        'ReasonAuthFail',
        'ReasonClientKeyIsEmpty',
      ],
      'packet-types': ['UNKNOWN', 'EVENT', 'message_seq', 'terminal-fence', 'fail closed'],
      'tcp-binary': ['remaining_length', 'WebSocket v13', '1 MiB', 'PING/PONG'],
      'json-rpc': ['JSON-RPC', 'ping', 'connect', 'subscribe'],
      encryption: ['X25519', 'CBC', 'MD5', 'TLS'],
    })) {
      const pageId = `/${locale}/api/client-protocols/${page}`;
      for (const fact of facts) {
        if (
          !indexedDocuments.some(
            (document) => document.page_id === pageId && document.content?.includes(fact),
          )
        ) {
          throw new Error(
            `${locale} search index is missing protocol fact for ${pageId}: ${fact}`,
          );
        }
      }
    }
    const clientProtocolIndexId = `/${locale}/api/client-protocols`;
    for (const fact of ['JSON-RPC', 'DISCONNECT', 'EVENT']) {
      if (
        !indexedDocuments.some(
          (document) =>
            document.page_id === clientProtocolIndexId && document.content?.includes(fact),
        )
      ) {
        throw new Error(
          `${locale} search index is missing protocol boundary for ${clientProtocolIndexId}: ${fact}`,
        );
      }
    }
    for (const [page, facts] of Object.entries({
      'operations-http/health-and-readiness': ['/healthz', '/readyz'],
      'operations-http/read-only': ['/top/v1/snapshot', '/bench/v1/', '/debug/diagnostics/send-attempts/query'],
      'webhooks/events': ['msg.notify', 'msg.offline', 'user.onlinestatus', 'user.session.status', 'agent.loop_limit'],
      'webhooks/payloads': ['message_idstr', 'compress_to_uids'],
      'specifications/openapi': ['OpenAPI 3.1', String(productHTTPOpenAPIReferenceOperations.length), 'webhooks'],
      'interface-inventory': ['113', '114', '115', '116', '117', String(nodeTransportServices.length), 'slot_agent_group_read', 'delivery_push_batch', 'channel_quorum_exchange_compact', 'node_send_permissions_binary', 'message_event_delivery', 'slot_message_updates', 'node_message_updates', 'node_permission_metadata_batch', 'node_runtime_metadata_batch', 'message_update_hint', 'slot_identity_metadata', 'manager_node_config_document', 'presence_control', '/plugin/start'],
    })) {
      const pageId = `/${locale}/api/${page}`;
      for (const fact of facts) {
        if (
          !indexedDocuments.some(
            (document) => document.page_id === pageId && document.content?.includes(fact),
          )
        ) {
          throw new Error(
            `${locale} search index is missing aligned fact for ${pageId}: ${fact}`,
          );
        }
      }
    }
  }

  const robots = await text('robots.txt');
  if (preview ? !robots.includes('Disallow: /') : !robots.includes('Allow: /')) {
    throw new Error(`robots.txt does not match the ${preview ? 'preview' : 'production'} policy`);
  }

  const criticalPages = locales.flatMap((locale) => [
    { path: `${locale}/index.html`, locale },
    { path: `${locale}/sdk/index.html`, locale },
    { path: `${locale}/sdk/easy/index.html`, locale },
    { path: `${locale}/sdk/easy/full-capabilities/index.html`, locale },
    { path: `${locale}/sdk/wukongim/concepts/index.html`, locale },
    { path: `${locale}/sdk/javascript/quickstart/index.html`, locale },
    { path: `${locale}/sdk/javascript/advanced/offline-and-uniapp/index.html`, locale },
    { path: `${locale}/guide/integration/acceptance/index.html`, locale },
    { path: `${locale}/api/dictionaries/message-flags/index.html`, locale },
    { path: `${locale}/api/product-http/users/index.html`, locale },
    {
      path: `${locale}/api/product-http/users/setQuickstartUserToken/index.html`,
      locale,
    },
    { path: `${locale}/api/product-http/channels/index.html`, locale },
    { path: `${locale}/api/product-http/channels/upsertChannel/index.html`, locale },
    { path: `${locale}/api/product-http/conversations/index.html`, locale },
    {
      path: `${locale}/api/product-http/conversations/listConversations/index.html`,
      locale,
    },
    { path: `${locale}/api/product-http/message-send/index.html`, locale },
    {
      path: `${locale}/api/product-http/message-send/sendChannelMessage/index.html`,
      locale,
    },
    { path: `${locale}/api/client-protocols/index.html`, locale },
    { path: `${locale}/api/client-protocols/connection-lifecycle/index.html`, locale },
    { path: `${locale}/api/client-protocols/packet-types/index.html`, locale },
  ]);
  for (const critical of criticalPages) {
    const html = await text(critical.path);
    const issues = getBasicAccessibilityIssues(html, critical.locale);
    if (issues.length > 0) {
      throw new Error(`basic accessibility structure failed for ${critical.path}: ${issues.join(', ')}`);
    }
    if (critical.path === `${critical.locale}/index.html`) continue;
    const feedbackLabel = critical.locale === 'zh' ? '报告文档问题' : 'Report a docs issue';
    const editLabel = critical.locale === 'zh' ? '编辑此页' : 'Edit this page';
    const openAPIGroup = productHTTPOpenAPIReferenceGroups.find((group) =>
      critical.path.includes(`/api/product-http/${group.slug}/`),
    );
    const editSource = openAPIGroup
      ? `https://github.com/WuKongIM/WuKongIM/edit/main/${productHTTPOpenAPIContractFiles[openAPIGroup.contract].source}`
      : 'https://github.com/WuKongIM/WuKongIM/edit/main/docs-site/content/docs/';
    if (
      !html.includes(feedbackLabel) ||
      !html.includes('https://github.com/WuKongIM/WuKongIM/issues/new?')
    ) {
      throw new Error(`published page is missing prefilled documentation feedback: ${critical.path}`);
    }
    if (
      !html.includes(editLabel) ||
      !html.includes(editSource)
    ) {
      throw new Error(`published page is missing its edit link: ${critical.path}`);
    }
  }

  const { htmlPages, outputPaths, staticRoutePayloads } = await loadOutputInventory();
  for (const { filePath, html } of htmlPages) {
    if (html.includes('WK_EASYSDK_')) throw new Error(`${filePath} contains unresolved EasySDK metadata`);
  }
  for (const [filePath, payload] of staticRoutePayloads) {
    if (payload.includes('WK_EASYSDK_')) throw new Error(`${filePath} contains unresolved EasySDK metadata`);
  }
  const staticClientRoutes = htmlPages
    .filter(
      (page) =>
        page.filePath !== '404/index.html' &&
        (page.filePath === 'index.html' || page.filePath.endsWith('/index.html')),
    )
    .map((page) => pageRoute(page.filePath));
  const staticRoutePayloadIssues = findStaticRoutePayloadIssues(
    staticClientRoutes,
    staticRoutePayloads,
  );
  if (staticRoutePayloadIssues.length > 0) {
    const summary = staticRoutePayloadIssues
      .slice(0, 20)
      .map((issue) => `${issue.route}: ${issue.outputPath} (${issue.reason})`)
      .join('\n');
    throw new Error(`static client routes are missing distinct RSC payloads:\n${summary}`);
  }

  const expectedRSCRefreshURLs = staticClientRoutes
    .map(
      (route) =>
        `${RSC_REFRESH_ORIGIN}/${staticRoutePayloadPath(route)}`,
    )
    .sort((left, right) => (left < right ? -1 : left > right ? 1 : 0));
  const rscRefreshURLInventoryIssues = findRSCRefreshURLInventoryIssues(
    await text(RSC_REFRESH_URLS_FILE),
    expectedRSCRefreshURLs,
  );
  if (rscRefreshURLInventoryIssues.length > 0) {
    throw new Error(
      `static RSC refresh URL inventory is invalid:\n${rscRefreshURLInventoryIssues.join('\n')}`,
    );
  }

  const brokenLinks = findBrokenInternalLinks(htmlPages, outputPaths);
  if (brokenLinks.length > 0) {
    const summary = brokenLinks
      .slice(0, 20)
      .map((link) => `${link.from}: ${link.href} -> ${link.resolvedPath}`)
      .join('\n');
    throw new Error(`broken internal routes found in static output:\n${summary}`);
  }

  console.log(
    `static output contract passed with ${expectedRSCRefreshURLs.length} bounded RSC refresh URLs`,
  );
}

if (import.meta.main) await checkStaticOutput();
