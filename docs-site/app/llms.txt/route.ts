import { renderLLMIndexDocument } from '@/lib/llms-txt';

export const revalidate = false;

export async function GET() {
  return new Response(await renderLLMIndexDocument());
}
