import { defineConfig, defineDocs } from 'fumadocs-mdx/config';
import { metaSchema, pageSchema } from 'fumadocs-core/source/schema';
import { remarkMdxMermaid } from 'fumadocs-core/mdx-plugins';
import { z } from 'zod';
import { loadCurrentReleaseVersion, remarkReleaseVersion } from './lib/release-version';
import { remarkEasySdkVersions } from './lib/easy-sdk-version';

const releaseVersion = loadCurrentReleaseVersion();

const extendedPageSchema = pageSchema.extend({
  seoTitle: z.string().min(1).optional(),
  seoDescription: z.string().min(1).optional(),
  keywords: z.array(z.string().min(1)).optional(),
  faq: z
    .array(
      z.object({
        question: z.string().min(1),
        answer: z.string().min(1),
      }),
    )
    .optional(),
});

export const docs = defineDocs({
  dir: 'content/docs',
  docs: {
    schema: extendedPageSchema,
    postprocess: {
      includeProcessedMarkdown: true,
    },
  },
  meta: {
    schema: metaSchema,
  },
});

export default defineConfig({
  mdxOptions: {
    remarkPlugins: [[remarkReleaseVersion, releaseVersion], remarkEasySdkVersions, remarkMdxMermaid],
  },
});
