import { describe, expect, test } from 'bun:test';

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
        'ChannelTypeAgentGroup',
      ]) {
        expect(doc, `${locale} comparison missing ${required}`).toContain(required);
      }
    }
    expect(zh).toContain('单节点集群');
    expect(en).toContain('single-node cluster');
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
        '/llms.txt',
        '/contracts/product-http.openapi.json',
        'WK_NODE_ID=1',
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
        'AGENTS.md',
      ]) {
        expect(doc, `${locale} ai-agents guide missing ${required}`).toContain(required);
      }
    }
  });

  test('ships embedded AGENTS.md files inside runnable example starter packages', async () => {
    const starterAgentsFiles = [
      'docs-site/examples/javascript-web-quickstart/AGENTS.md',
      'docs-site/examples/agent-worker-ts/AGENTS.md',
      'docs-site/examples/agent-worker-python/AGENTS.md',
    ];

    for (const file of starterAgentsFiles) {
      const content = await repoText(file);
      for (const required of [
        'single-node cluster',
        'trusted backend',
        'message_idstr',
        'https://docs.githubim.com/llms.txt',
      ]) {
        expect(content, `${file} missing ${required}`).toContain(required);
      }
    }
  });
});
