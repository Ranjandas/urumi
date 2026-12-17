import ReactMarkdown, { type Components } from 'react-markdown';
import { inlineCode, remarkEscapeRawHtml } from './MarkdownView';

// One-line fields are never documents: "1. First" or "# comment" must stay as typed.
const BLOCK_SYNTAX = [
  'blockQuote',
  'codeFenced',
  'codeIndented',
  'definition',
  'headingAtx',
  'htmlFlow',
  'list',
  'setextUnderline',
  'thematicBreak',
];

function remarkInlineOnly(this: { data: () => object }) {
  const data = this.data() as { micromarkExtensions?: unknown[] };
  (data.micromarkExtensions ??= []).push({ disable: { null: BLOCK_SYNTAX } });
}

const components: Components = { code: inlineCode };

/**
 * Renders inline code, bold and italics for one-line fields such as steps and options.
 * Links become plain text, because these fields sit inside buttons and checkbox labels.
 */
export function InlineMarkdown({ content }: { content: string }) {
  return (
    <ReactMarkdown
      remarkPlugins={[remarkInlineOnly, remarkEscapeRawHtml]}
      allowedElements={['code', 'strong', 'em']}
      unwrapDisallowed
      components={components}
    >
      {content}
    </ReactMarkdown>
  );
}
