import { describe, expect, test } from 'bun:test';
import { easySdkReleases } from './easy-sdk-version';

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
        'SSE',
        'WebSocket',
        'Socket.IO',
        'Centrifugo',
        'Supabase Realtime',
        '256',
        'POST /message/event',
        '/channel/messagesync',
        'ChannelTypeAgentGroup',
      ]) {
        expect(doc, `${locale} comparison missing ${required}`).toContain(required);
      }
      expect(doc).not.toContain('/message/event/sync');
    }
    expect(zh).toContain('单节点集群');
    expect(en).toContain('single-node cluster');
    expect(en.toLowerCase()).not.toContain('standalone');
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
});
