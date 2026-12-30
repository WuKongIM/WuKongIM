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
      projectTitle?: string;
      description?: string;
      folders?: string[];
      excludeFolders?: string[];
      excludeFiles?: string[];
      rules?: string[];
    };

    expect(cfg.$schema).toBe('https://context7.com/schema/context7.json');
    expect(cfg.projectTitle).toBe('WuKongIM');
    expect(cfg.description && cfg.description.length > 20).toBe(true);
    expect(cfg.description?.toLowerCase()).not.toContain('standalone');

    expect(Array.isArray(cfg.folders) && cfg.folders.length >= 4).toBe(true);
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
      const fullPath = repoPath(folder);
      expect(existsSync(fullPath), `context7.json folder does not exist: ${folder}`).toBe(true);
      expect(
        statSync(fullPath).isDirectory(),
        `context7.json folder is not a directory: ${folder}`,
      ).toBe(true);
    }

    expect(Array.isArray(cfg.excludeFolders)).toBe(true);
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
    expect(cfg.excludeFiles).toContain('CHANGELOG.md');

    expect(Array.isArray(cfg.rules) && cfg.rules.length >= 6).toBe(true);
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
  });
});
