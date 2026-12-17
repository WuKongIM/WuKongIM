import { getDocuments, t } from './i18n.mjs';

export class ToolError extends Error {
  constructor(message) {
    super(message);
    this.name = 'ToolError';
  }
}

const schema = (name, description, properties, required) => ({
  type: 'function',
  function: {
    name,
    description,
    parameters: { type: 'object', properties, required, additionalProperties: false },
  },
});

export function getToolSchemas(locale = 'en') {
  return [
    schema(
      'search_knowledge',
      t(locale, 'toolSearchDesc'),
      { query: { type: 'string', description: t(locale, 'toolSearchQueryDesc') } },
      ['query'],
    ),
    schema('list_todos', t(locale, 'toolListDesc'), {}, []),
    schema(
      'create_todo',
      t(locale, 'toolCreateDesc'),
      { title: { type: 'string', description: t(locale, 'toolCreateTitleDesc') } },
      ['title'],
    ),
  ];
}

export const toolSchemas = getToolSchemas('en');
export const documents = getDocuments('en');

// Validate the complete model-proposed argument object against the allowlist.
export function validateTool(name, args, locale = 'en') {
  if (!args || Array.isArray(args) || typeof args !== 'object') {
    throw new ToolError(t(locale, 'errToolArgsObject'));
  }
  const field = name === 'search_knowledge'
    ? 'query'
    : name === 'create_todo'
      ? 'title'
      : name === 'list_todos'
        ? null
        : undefined;
  if (field === undefined) throw new ToolError(t(locale, 'errToolNotAllowed'));
  if (Object.keys(args).some((k) => k !== field)) throw new ToolError(t(locale, 'errToolUnsupportedArg'));
  if (field && (typeof args[field] !== 'string' || !args[field].trim() || args[field].length > (field === 'query' ? 600 : 160))) {
    throw new ToolError(t(locale, 'errToolArgInvalid'));
  }
  return field ? { [field]: args[field].trim() } : {};
}

export function searchKnowledge(query, locale = 'en') {
  const normalized = String(query || '').toLowerCase();
  return getDocuments(locale)
    .filter((d) => d.keywords.some((k) => normalized.includes(k)))
    .slice(0, 3)
    .map(({ id, title, content }) => ({ id, title, content }));
}
