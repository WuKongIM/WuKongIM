import { describe, expect, test } from 'bun:test';
import { existsSync, statSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { easySdkReleases } from './easy-sdk-version';

function repoPath(relativePath: string) {
  return fileURLToPath(new URL(`../../${relativePath}`, import.meta.url));
}

async function repoText(relativePath: string) {
  return Bun.file(new URL(`../../${relativePath}`, import.meta.url)).text();
}

describe('AI adoption, comparison guides, and starter AGENTS.md contracts', () => {
  test('keeps bilingual comparison pages objective and anchored to v3 runtime semantics', async () => {
    const [zh, en] = await Promise.all([
      repoText('docs-site/content/docs/guide/product-overview/comparison.mdx'),
      repoText('docs-site/content/docs/guide/product-overview/comparison.en.mdx'),
    ]);

    for (const [locale, doc] of [
      ['zh', zh],
      ['en', en],
    ] as const) {
      expect(doc.startsWith('---\n')).toBe(true);
      for (const required of [
        'seoTitle:',
        'seoDescription:',
        'faq:',
        'SSE',
        'WebSocket',
        'Socket.IO',
        'Centrifugo',
        'Supabase Realtime',
        'OpenIM',
        '256',
        'POST /message/event',
        '/channel/messagesync',
        'ChannelTypeAgentGroup',
        `/${locale}/guide/product-overview/vs-openim`,
        `/${locale}/guide/product-overview/vs-centrifugo`,
        `/${locale}/guide/product-overview/durable-ai-streaming`,
      ]) {
        expect(doc, `${locale} comparison missing ${required}`).toContain(required);
      }
      expect(doc).not.toContain('/message/event/sync');
    }
    expect(zh).toContain('单节点集群');
    expect(en).toContain('single-node cluster');
    expect(en.toLowerCase()).not.toContain('standalone');
  });

  test('ships dedicated high-intent bilingual selection guides (vs-openim, vs-centrifugo, durable-ai-streaming) with SEO metadata and FAQ', async () => {
    const [
      openimZh,
      openimEn,
      centrifugoZh,
      centrifugoEn,
      streamingZh,
      streamingEn,
      overviewZh,
      overviewEn,
      aiAgentsZh,
      aiAgentsEn,
      benchmarksZh,
      benchmarksEn,
      playbook,
    ] = await Promise.all([
      repoText('docs-site/content/docs/guide/product-overview/vs-openim.mdx'),
      repoText('docs-site/content/docs/guide/product-overview/vs-openim.en.mdx'),
      repoText('docs-site/content/docs/guide/product-overview/vs-centrifugo.mdx'),
      repoText('docs-site/content/docs/guide/product-overview/vs-centrifugo.en.mdx'),
      repoText('docs-site/content/docs/guide/product-overview/durable-ai-streaming.mdx'),
      repoText('docs-site/content/docs/guide/product-overview/durable-ai-streaming.en.mdx'),
      repoText('docs-site/content/docs/guide/product-overview/index.mdx'),
      repoText('docs-site/content/docs/guide/product-overview/index.en.mdx'),
      repoText('docs-site/content/docs/guide/integration/ai-agents.mdx'),
      repoText('docs-site/content/docs/guide/integration/ai-agents.en.mdx'),
      repoText('docs-site/content/docs/server/benchmarks/index.mdx'),
      repoText('docs-site/content/docs/server/benchmarks/index.en.mdx'),
      repoText('docs/development/GEO_AI_DISCOVERY_PLAYBOOK.md'),
    ]);

    const assertSelectionGuide = (
      slug: string,
      zhDoc: string,
      enDoc: string,
      requiredTokens: readonly string[],
    ) => {
      for (const [locale, doc] of [
        ['zh', zhDoc],
        ['en', enDoc],
      ] as const) {
        expect(doc.startsWith('---\n')).toBe(true);
        for (const token of [
          'seoTitle:',
          'seoDescription:',
          'keywords:',
          'faq:',
          '256',
          'Pebble',
          'Multi-Raft',
          ...requiredTokens,
        ]) {
          expect(doc, `${locale} ${slug} missing ${token}`).toContain(token);
        }
        for (const forbidden of [
          'Product HTTP',
          '/message/event/sync',
          ':latest',
          'wukongimuniappsdk',
        ]) {
          expect(doc, `${locale} ${slug} must not contain ${forbidden}`).not.toContain(forbidden);
        }
      }
      expect(zhDoc).toContain('单节点集群');
      expect(enDoc).toContain('single-node cluster');
      expect(enDoc.toLowerCase()).not.toContain('standalone');
      expect(enDoc.toLowerCase()).not.toContain('local cluster');
    };

    assertSelectionGuide('vs-openim', openimZh, openimEn, [
      'OpenIM',
      'MongoDB',
      'Redis',
      'Kafka',
      '35,000',
      '1,000,000',
      'WuKongEasySDK',
      'POST /message/event',
      'ChannelTypeAgentGroup',
      'TangSengDaoDao',
    ]);

    assertSelectionGuide('vs-centrifugo', centrifugoZh, centrifugoEn, [
      'Centrifugo',
      'Socket.IO',
      'Supabase Realtime',
      'message_seq',
      'no_persist=1',
      '94,55',
      '/conversation/list',
      'POST /message/event',
      'WuKongEasySDK',
    ]);

    assertSelectionGuide('durable-ai-streaming', streamingZh, streamingEn, [
      'SSE',
      'setting=2',
      'POST /message/event',
      'POST /channel/messagesync',
      'event_summary_mode',
      'stream.cancel',
      'stream.finish',
      'ChannelTypeAgentGroup',
      'wake_uids',
      'Chain Guard',
      '31',
      'WuKongBackendClient',
      'wkagentmcp',
    ]);

    for (const highIntentDoc of [
      overviewZh,
      overviewEn,
      aiAgentsZh,
      aiAgentsEn,
      benchmarksZh,
      benchmarksEn,
    ]) {
      expect(highIntentDoc).toContain('seoTitle:');
      expect(highIntentDoc).toContain('seoDescription:');
    }

    for (const playbookFact of [
      'GEO',
      'Query Fan-out',
      'Cross-Domain Consensus',
      'single-node cluster',
      'https://docs.githubim.com/llms.txt',
      'awesome-go',
      'awesome-selfhosted',
      'wkagentmcp',
    ]) {
      expect(playbook).toContain(playbookFact);
    }
    expect(playbook.toLowerCase()).not.toContain('standalone mode that is recommended');
  });

  test('equips AI coding agents with zero-config sandbox, v3 guardrails, and copyable AGENTS.md rules', async () => {
    const [zh, en] = await Promise.all([
      repoText('docs-site/content/docs/guide/integration/ai-agents.mdx'),
      repoText('docs-site/content/docs/guide/integration/ai-agents.en.mdx'),
    ]);

    for (const [locale, doc] of [
      ['zh', zh],
      ['en', en],
    ] as const) {
      expect(doc.startsWith('---\n')).toBe(true);
      for (const required of [
        'wukongim-dev',
        'context7.json',
        'wukongim dev',
        '--output json',
        'X-WK-Error-Hint',
        'ai-stream-backend-ts',
        'ai-stream-backend-python',
        'ai-streaming-web-quickstart',
        'pipeTextStream',
        '/llms.txt',
        '/contracts/product-http.openapi.json',
        'WK_NODE_ID=1',
        '--entrypoint /usr/local/bin/wukongim',
        'WK_LOG_DIR=/var/lib/wukongim/logs',
        '--admin-password-stdin',
        '/readyz',
        '/user/token',
        '/route',
        'Base64',
        'message_idstr',
        'POST /message/event',
        'ChannelTypeAgentGroup',
        'wkagentmcp',
        'wukongimuniappsdk',
        'config.platform',
        'AGENTS.md',
      ]) {
        expect(doc, `${locale} ai-agents guide missing ${required}`).toContain(required);
      }
      expect(doc).not.toContain('/message/event/sync');
      expect(doc).not.toContain('Product HTTP');
      expect(doc).not.toContain(':latest');
      expect(doc).not.toContain('with `config.platform`');
      expect(doc).not.toContain('通过 `config.platform`');
    }
    expect(zh).toContain('完整 WuKongIM HTTP API OpenAPI 3.1');
    expect(zh).toContain('不要手动设置 `config.platform`');
    expect(en).toContain('never manually set `config.platform`');
    expect(en.toLowerCase()).not.toContain('local cluster');
    expect(en.toLowerCase()).not.toContain('standalone');
  });

  test('ships bilingual Vercel AI SDK and FastAPI/LangGraph durable AI streaming framework guides', async () => {
    const [
      vercelZh,
      vercelEn,
      fastapiZh,
      fastapiEn,
      tutorialsZh,
      tutorialsEn,
      aiAgentsZh,
      aiAgentsEn,
      visualsSource,
      mdxSource,
    ] = await Promise.all([
      repoText('docs-site/content/docs/guide/tutorials/vercel-ai-sdk.mdx'),
      repoText('docs-site/content/docs/guide/tutorials/vercel-ai-sdk.en.mdx'),
      repoText('docs-site/content/docs/guide/tutorials/fastapi-langgraph.mdx'),
      repoText('docs-site/content/docs/guide/tutorials/fastapi-langgraph.en.mdx'),
      repoText('docs-site/content/docs/guide/tutorials/index.mdx'),
      repoText('docs-site/content/docs/guide/tutorials/index.en.mdx'),
      repoText('docs-site/content/docs/guide/integration/ai-agents.mdx'),
      repoText('docs-site/content/docs/guide/integration/ai-agents.en.mdx'),
      repoText('docs-site/components/ai-streaming-visuals.tsx'),
      repoText('docs-site/components/mdx.tsx'),
    ]);

    const sharedVisualAndProtocolTokens = [
      '<SseVsWuKongComparison',
      '<AiStreamingStepStrip',
      '<StreamRecoveryVisual',
      '```mermaid',
      'sequenceDiagram',
      'wukongim dev',
      'WuKongBackendClient',
      '/channel/messagesync',
      'event_summary_mode',
      'POST /message/event',
      'SettingStream',
      'stream.cancel',
      'stream.finish',
      'X-WK-Error-Hint',
      'ChannelTypeAgentGroup',
    ] as const;

    const assertGuideContract = (
      name: string,
      zhDoc: string,
      enDoc: string,
      extraRequired: readonly string[],
    ) => {
      for (const [locale, doc] of [
        ['zh', zhDoc],
        ['en', enDoc],
      ] as const) {
        expect(doc.startsWith('---\n')).toBe(true);
        for (const required of [...sharedVisualAndProtocolTokens, ...extraRequired]) {
          expect(doc, `${locale} ${name} guide missing ${required}`).toContain(required);
        }
        expect(
          doc.split('\n').length,
          `${locale} ${name} guide should remain concise and visual-first`,
        ).toBeLessThanOrEqual(240);
        for (const forbidden of ['Product HTTP', '/message/event/sync', ':latest', 'wukongimuniappsdk']) {
          expect(doc, `${locale} ${name} guide must not contain ${forbidden}`).not.toContain(forbidden);
        }
      }
      expect(zhDoc).toContain('单节点集群');
      expect(zhDoc).toContain('受信后端');
      expect(enDoc).toContain('single-node cluster');
      expect(enDoc).toContain('trusted backend');
      expect(enDoc.toLowerCase()).not.toContain('standalone');
      expect(enDoc.toLowerCase()).not.toContain('local cluster');
    };

    assertGuideContract('vercel-ai-sdk', vercelZh, vercelEn, [
      'streamText',
      'result.textStream',
      'pipeTextStream',
      'AbortController',
      'easyjssdk@WK_EASYSDK_JAVASCRIPT_VERSION',
      'WKIMEvent.CustomEvent',
      'msg.fromUid',
      'syncChannelMessages',
      'vercel_ai_adapter.ts',
      'ai-stream-backend-ts',
      'ai-streaming-web-quickstart',
    ]);

    assertGuideContract('fastapi-langgraph', fastapiZh, fastapiEn, [
      'FastAPI',
      'LangGraph',
      'graph.astream',
      'stream_mode="messages"',
      'Runner.run_streamed',
      'pipe_text_stream_async',
      'asyncio.Event',
      'sync_channel_messages',
      'langgraph_adapter.py',
      'ai-stream-backend-python',
      'reason_code',
    ]);

    for (const componentName of [
      'SseVsWuKongComparison',
      'AiStreamingStepStrip',
      'StreamRecoveryVisual',
    ]) {
      expect(visualsSource).toContain(`export function ${componentName}`);
      expect(mdxSource).toContain(componentName);
    }
    expect(visualsSource).toContain('POST /channel/messagesync');
    expect(visualsSource).not.toMatch(/· \/messagesync\b/);
    expect(visualsSource).toContain('single-node cluster');
    for (const forbidden of ['Product HTTP', '/message/event/sync', ':latest']) {
      expect(visualsSource).not.toContain(forbidden);
    }
    expect(visualsSource.toLowerCase()).not.toContain('standalone');
    expect(visualsSource.toLowerCase()).not.toContain('local cluster');

    expect(tutorialsZh).toContain('/zh/guide/tutorials/vercel-ai-sdk');
    expect(tutorialsZh).toContain('/zh/guide/tutorials/fastapi-langgraph');
    expect(tutorialsEn).toContain('/en/guide/tutorials/vercel-ai-sdk');
    expect(tutorialsEn).toContain('/en/guide/tutorials/fastapi-langgraph');

    expect(aiAgentsZh).toContain('/zh/guide/tutorials/vercel-ai-sdk');
    expect(aiAgentsZh).toContain('/zh/guide/tutorials/fastapi-langgraph');
    expect(aiAgentsEn).toContain('/en/guide/tutorials/vercel-ai-sdk');
    expect(aiAgentsEn).toContain('/en/guide/tutorials/fastapi-langgraph');
  });

  test('ships embedded AGENTS.md files inside runnable example starter packages and package manifests', async () => {
    const starterAgentsFiles = [
      'docs-site/examples/javascript-web-quickstart/AGENTS.md',
      'docs-site/examples/agent-worker-ts/AGENTS.md',
      'docs-site/examples/agent-worker-python/AGENTS.md',
      'docs-site/examples/agent-worker-python/wukongim_agent_worker/AGENTS.md',
      'docs-site/examples/ai-stream-backend-ts/AGENTS.md',
      'docs-site/examples/ai-stream-backend-python/AGENTS.md',
      'docs-site/examples/ai-stream-backend-python/wukongim_ai_backend/AGENTS.md',
      'docs-site/examples/ai-streaming-web-quickstart/AGENTS.md',
    ];

    for (const file of starterAgentsFiles) {
      const content = await repoText(file);
      for (const required of [
        'single-node cluster',
        'trusted backend',
        'WuKongIM HTTP API',
        'message_idstr',
        'https://docs.githubim.com/llms.txt',
      ]) {
        expect(content, `${file} missing ${required}`).toContain(required);
      }
      expect(content).not.toContain('Product HTTP');
      expect(content).not.toContain('/message/event/sync');
    }

    const [pyRootAgents, pyPackageAgents] = await Promise.all([
      repoText('docs-site/examples/agent-worker-python/AGENTS.md'),
      repoText('docs-site/examples/agent-worker-python/wukongim_agent_worker/AGENTS.md'),
    ]);
    expect(pyPackageAgents).toBe(pyRootAgents);

    const tsManifest = JSON.parse(
      await repoText('docs-site/examples/agent-worker-ts/package.json'),
    ) as { files?: string[] };
    expect(tsManifest.files).toContain('AGENTS.md');

    const pyManifest = await repoText('docs-site/examples/agent-worker-python/pyproject.toml');
    expect(pyManifest).toContain('AGENTS.md');

    const [aiPyRootAgents, aiPyPackageAgents] = await Promise.all([
      repoText('docs-site/examples/ai-stream-backend-python/AGENTS.md'),
      repoText('docs-site/examples/ai-stream-backend-python/wukongim_ai_backend/AGENTS.md'),
    ]);
    expect(aiPyPackageAgents).toBe(aiPyRootAgents);

    const aiTsManifest = JSON.parse(
      await repoText('docs-site/examples/ai-stream-backend-ts/package.json'),
    ) as { files?: string[] };
    expect(aiTsManifest.files).toContain('AGENTS.md');

    const aiPyManifest = await repoText('docs-site/examples/ai-stream-backend-python/pyproject.toml');
    expect(aiPyManifest).toContain('AGENTS.md');

    const webAiManifest = JSON.parse(
      await repoText('docs-site/examples/ai-streaming-web-quickstart/package.json'),
    ) as { files?: string[]; dependencies?: Record<string, string> };
    expect(webAiManifest.files).toContain('AGENTS.md');
    expect(webAiManifest.dependencies?.easyjssdk).toBe(easySdkReleases.javascript.version);
  });

  test('ships repository-root context7.json indexing authoritative v3 docs and wired into CI docs area', async () => {
    const raw = await repoText('context7.json');
    const cfg = JSON.parse(raw) as {
      $schema?: string;
      url?: string;
      public_key?: string;
      projectTitle?: string;
      description?: string;
      folders?: string[];
      excludeFolders?: string[];
      excludeFiles?: string[];
      rules?: string[];
    };

    expect(cfg.$schema).toBe('https://context7.com/schema/context7.json');
    const allowedKeys = new Set([
      '$schema',
      'projectTitle',
      'description',
      'branch',
      'folders',
      'excludeFolders',
      'excludeFiles',
      'includeExtensions',
      'rules',
      'disallow',
      'redirect',
      'previousVersions',
      'url',
      'public_key',
    ]);
    for (const key of Object.keys(cfg)) {
      expect(allowedKeys.has(key), `unexpected context7.json property: ${key}`).toBe(true);
    }

    expect(cfg.projectTitle).toBe('WuKongIM');
    expect(cfg.url).toBe('https://context7.com/wukongim/wukongim');
    expect(cfg.public_key).toMatch(/^pk_[A-Za-z0-9_-]{8,100}$/);
    expect((cfg.projectTitle ?? '').length).toBeGreaterThanOrEqual(1);
    expect((cfg.projectTitle ?? '').length).toBeLessThanOrEqual(100);
    expect((cfg.description ?? '').length).toBeGreaterThanOrEqual(10);
    expect((cfg.description ?? '').length).toBeLessThanOrEqual(500);
    expect(cfg.description?.toLowerCase()).not.toContain('standalone');

    expect(Array.isArray(cfg.folders) && cfg.folders.length >= 4).toBe(true);
    expect((cfg.folders ?? []).length).toBeLessThanOrEqual(50);
    expect(new Set(cfg.folders ?? []).size).toBe((cfg.folders ?? []).length);
    for (const requiredFolder of [
      'docs-site/content/docs',
      'docs-site/examples',
      '.agents/skills/wukongim-dev',
      'cmd/wkagentmcp',
    ]) {
      expect(cfg.folders, `context7.json folders missing ${requiredFolder}`).toContain(
        requiredFolder,
      );
    }
    for (const folder of cfg.folders ?? []) {
      expect(folder.length, `context7.json folder length out of bounds: ${folder}`).toBeGreaterThanOrEqual(1);
      expect(folder.length, `context7.json folder exceeds 255 chars: ${folder}`).toBeLessThanOrEqual(255);
      const fullPath = repoPath(folder);
      expect(existsSync(fullPath), `context7.json folder does not exist: ${folder}`).toBe(true);
      expect(
        statSync(fullPath).isDirectory(),
        `context7.json folder is not a directory: ${folder}`,
      ).toBe(true);
    }

    expect(Array.isArray(cfg.excludeFolders)).toBe(true);
    expect((cfg.excludeFolders ?? []).length).toBeLessThanOrEqual(50);
    expect(new Set(cfg.excludeFolders ?? []).size).toBe((cfg.excludeFolders ?? []).length);
    for (const excluded of cfg.excludeFolders ?? []) {
      expect(excluded.length).toBeGreaterThanOrEqual(1);
      expect(excluded.length).toBeLessThanOrEqual(255);
    }
    for (const excluded of [
      'docs',
      'internal',
      'pkg',
      'test',
      'scripts',
      'web',
      'demo',
      'docs-site/out',
      'docs-site/node_modules',
      'docs-site/.next',
    ]) {
      expect(cfg.excludeFolders, `context7.json excludeFolders missing ${excluded}`).toContain(
        excluded,
      );
    }
    expect(Array.isArray(cfg.excludeFiles)).toBe(true);
    expect((cfg.excludeFiles ?? []).length).toBeLessThanOrEqual(100);
    expect(new Set(cfg.excludeFiles ?? []).size).toBe((cfg.excludeFiles ?? []).length);
    for (const file of cfg.excludeFiles ?? []) {
      expect(file.length).toBeGreaterThanOrEqual(1);
      expect(file.length).toBeLessThanOrEqual(255);
      expect(file, `context7.json excludeFiles entry must be basename only: ${file}`).toMatch(
        /^[^/\\]+$/,
      );
    }
    expect(cfg.excludeFiles).toContain('CHANGELOG.md');

    expect(Array.isArray(cfg.rules) && cfg.rules.length >= 6).toBe(true);
    expect((cfg.rules ?? []).length).toBeLessThanOrEqual(50);
    for (const [idx, rule] of (cfg.rules ?? []).entries()) {
      expect(rule.length, `context7.json rules[${idx}] must not be empty`).toBeGreaterThanOrEqual(1);
      expect(
        rule.length,
        `context7.json rules[${idx}] exceeds Context7 255-char maxLength (${rule.length} chars)`,
      ).toBeLessThanOrEqual(255);
    }
    const rulesText = (cfg.rules ?? []).join('\n');
    for (const required of [
      'single-node cluster',
      '256',
      'wukongim dev',
      'trusted backend',
      ':5001',
      'Base64',
      'POST /message/send',
      'message_idstr',
      'setting=2',
      'POST /message/event',
      '/channel/messagesync',
      'event_summary_mode',
      'ChannelTypeAgentGroup',
      'wake_uids',
      'actor_kind',
      'wukongimuniappsdk',
      'config.platform',
      'wukongimjssdk@1.3.5',
      'X-WK-Error-Hint',
      'https://docs.githubim.com/llms.txt',
      'https://docs.githubim.com/contracts/product-http.openapi.json',
    ]) {
      expect(rulesText, `context7.json rules missing ${required}`).toContain(required);
    }
    for (const forbidden of ['Product HTTP', '/message/event/sync', ':latest']) {
      expect(rulesText, `context7.json rules must not contain ${forbidden}`).not.toContain(
        forbidden,
      );
    }
    expect(rulesText.toLowerCase()).not.toContain('standalone');
    expect(rulesText.toLowerCase()).not.toContain('local cluster');

    const changesScript = await repoText('scripts/ci/changes.sh');
    expect(changesScript).toMatch(/context7\.json[^\n]*sel_docs=true/);
    expect(changesScript).toMatch(/glama\.json[^\n]*sel_docs=true/);

    const glama = JSON.parse(await repoText('glama.json')) as {
      $schema?: string;
      maintainers?: string[];
    };
    expect(glama.$schema).toBe('https://glama.ai/mcp/schemas/server.json');
    expect(glama.maintainers).toEqual(['tangtaoit']);
  });
});
