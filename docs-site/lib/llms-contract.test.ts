import { describe, expect, test } from 'bun:test';
import { easySdkReleases } from './easy-sdk-version';
import { renderLLMFullDocument, renderLLMIndexDocument, renderLLMPreamble } from './llms-txt';
import {
  fullSdkPlatforms,
  getAllNavigationEntries,
  getIndexedNavigationEntries,
  locales,
} from './navigation';
import { loadCurrentReleaseVersion } from './release-version';

describe('LLM machine-readable orientation contracts', () => {
  test('renders a v3 preamble with architecture invariants, contracts, and resolved versions', () => {
    const release = loadCurrentReleaseVersion();
    const preamble = renderLLMPreamble(release);

    expect(preamble).toContain('# WuKongIM v3');
    expect(preamble).toContain('single-node cluster');
    expect(preamble).toContain('256 hash slots');
    expect(preamble).toContain('no MySQL, Redis, Kafka, or Etcd');
    expect(preamble).toContain(release.tag);
    expect(preamble).toContain('--entrypoint /usr/local/bin/wukongim');
    expect(preamble).toContain('WK_LOG_DIR=/var/lib/wukongim/logs');
    expect(preamble).toContain(`easyjssdk@${easySdkReleases.javascript.version}`);
    for (const platform of fullSdkPlatforms) {
      expect(preamble).toContain(`${platform.packageName}@${platform.version}`);
    }
    expect(preamble).not.toContain('WK_CURRENT_RELEASE_TAG');
    expect(preamble).not.toContain('WK_EASYSDK_');
    expect(preamble).not.toContain('/message/event/sync');
    expect(preamble).not.toContain('Product HTTP');
    expect(preamble).not.toContain(':latest');

    for (const contractPath of [
      'https://docs.githubim.com/llms.txt',
      'https://docs.githubim.com/llms-full.txt',
      'https://docs.githubim.com/contracts/product-http.openapi.json',
      'https://docs.githubim.com/contracts/operations-http.openapi.json',
      'https://docs.githubim.com/contracts/webhooks.openapi.json',
      'https://docs.githubim.com/contracts/json-rpc.experimental.schema.json',
      'https://docs.githubim.com/compatibility.json',
      '.agents/skills/wukongim-dev',
    ]) {
      expect(preamble).toContain(contractPath);
    }

    for (const guardrail of [
      'trusted backend',
      'WuKongIM HTTP API',
      'Base64',
      'message_idstr',
      'setting=2',
      'POST /message/event',
      'POST /channel/messagesync',
      'ChannelTypeAgentGroup',
      'Chain Guard',
      'wkagentmcp',
      'wukongimuniappsdk',
      '/en/guide/product-overview/comparison',
      '/en/guide/integration/ai-agents',
    ]) {
      expect(preamble).toContain(guardrail);
    }
  });

  test('combines the orientation preamble with all indexed bilingual routes and excludes planned pages', async () => {
    const indexOutput = await renderLLMIndexDocument();
    const plannedRoutes = locales.flatMap((locale) =>
      getAllNavigationEntries(locale)
        .filter((entry) => entry.status === 'planned')
        .map((entry) => entry.url),
    );

    expect(indexOutput.startsWith('# WuKongIM v3')).toBe(true);
    for (const locale of locales) {
      for (const entry of getIndexedNavigationEntries(locale)) {
        expect(indexOutput).toContain(`(${entry.url})`);
      }
    }
    for (const planned of plannedRoutes) {
      expect(indexOutput).not.toContain(`(${planned})`);
    }

    const fullSample = await renderLLMFullDocument(['# Sample Page (/en/guide)\n\nBody']);
    expect(fullSample.startsWith('# WuKongIM v3')).toBe(true);
    expect(fullSample).toContain('# Sample Page (/en/guide)');
  });
});
