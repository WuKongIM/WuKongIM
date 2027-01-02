import { describe, expect, test } from 'bun:test';
import { easySdkReleases } from './easy-sdk-version';
import {
  renderLLMIndexDocument,
  renderLLMPreamble,
  requiredLLMPreambleFacts,
} from './llms-txt';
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

    for (const fact of requiredLLMPreambleFacts) {
      expect(preamble).toContain(fact);
    }
    expect(preamble).toContain(release.tag);
    expect(preamble).toContain(`easyjssdk@${easySdkReleases.javascript.version}`);
    for (const platform of fullSdkPlatforms) {
      expect(preamble).toContain(`${platform.packageName}@${platform.version}`);
    }
    expect(preamble).toContain('wukongim dev');
    expect(preamble).toContain('X-WK-Error-Hint');
    expect(preamble).toContain('ai-stream-backend-ts');
    expect(preamble).toContain('ai-stream-backend-python');
    expect(preamble).toContain('ai-streaming-web-quickstart');
    expect(preamble).toContain('/en/guide/product-overview/comparison');
    expect(preamble).toContain('/en/guide/product-overview/vs-openim');
    expect(preamble).toContain('/en/guide/product-overview/vs-centrifugo');
    expect(preamble).toContain('/en/guide/product-overview/durable-ai-streaming');
    expect(preamble).toContain('/en/guide/tutorials/vercel-ai-sdk');
    expect(preamble).toContain('/en/guide/tutorials/fastapi-langgraph');
    expect(preamble).toContain('never manually set `config.platform`');
    expect(preamble).not.toContain('with `config.platform`');
    expect(preamble).not.toContain('WK_CURRENT_RELEASE_TAG');
    expect(preamble).not.toContain('WK_EASYSDK_');
    expect(preamble).not.toContain('/message/event/sync');
    expect(preamble).not.toContain('Product HTTP');
    expect(preamble).not.toContain(':latest');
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
  });
});
