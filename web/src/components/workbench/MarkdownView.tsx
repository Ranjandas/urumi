import { isValidElement, useMemo, type ReactNode } from 'react';
import ReactMarkdown, { type Components } from 'react-markdown';
import remarkGfm from 'remark-gfm';
import { CopyButton } from '../ui/CopyChip';
import { PackPicture } from './PackPicture';

interface MdastNode {
  type: string;
  value?: string;
  children?: MdastNode[];
}

const BLOCK_CONTAINERS = new Set([
  'root',
  'blockquote',
  'listItem',
  'footnoteDefinition',
]);

/**
 * Turns raw HTML nodes into plain text so unescaped angle brackets like
 * `<pod-name>` remain visible to candidates without rendering raw HTML.
 */
export function remarkEscapeRawHtml() {
  return (tree: MdastNode) => {
    const visit = (node: MdastNode) => {
      if (!Array.isArray(node.children)) {
        return;
      }
      const isBlockContainer = BLOCK_CONTAINERS.has(node.type);
      for (let i = 0; i < node.children.length; i++) {
        const child = node.children[i];
        if (child.type === 'html') {
          const raw = child.value ?? '';
          if (isBlockContainer) {
            node.children[i] = {
              type: 'paragraph',
              children: [{ type: 'text', value: raw }],
            };
          } else {
            child.type = 'text';
          }
          continue;
        }
        visit(child);
      }
    };
    visit(tree);
  };
}

export function isSafeHttpHref(href?: string): href is string {
  if (!href) return false;
  const trimmed = href.trim();
  if (!/^https?:\/\//i.test(trimmed)) return false;
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === 'http:' || parsed.protocol === 'https:';
  } catch {
    return false;
  }
}

export function isSafeHref(href?: string): href is string {
  if (!href) return false;
  const trimmed = href.trim();
  return trimmed.startsWith('#') || isSafeHttpHref(trimmed);
}

function extractTextContent(node: ReactNode): string {
  if (typeof node === 'string' || typeof node === 'number') {
    return String(node);
  }
  if (Array.isArray(node)) {
    return node.map(extractTextContent).join('');
  }
  if (isValidElement<{ children?: ReactNode }>(node)) {
    return extractTextContent(node.props.children);
  }
  return '';
}

export const inlineCode: Components['code'] = ({ children }) => (
  <code className="rounded-sm bg-[var(--well)] px-1 py-px font-mono-tabular text-[0.88em] text-[var(--ink)] [overflow-wrap:anywhere] [box-decoration-break:clone]">
    {children}
  </code>
);

const markdownComponents: Components = {
  h1: ({ children }) => (
    <h1 className="font-display text-xl font-semibold mt-7 mb-3 first:mt-0 text-[var(--ink)]">
      {children}
    </h1>
  ),
  h2: ({ children }) => (
    <h2 className="font-display text-lg font-semibold mt-7 mb-2.5 first:mt-0 text-[var(--ink)]">
      {children}
    </h2>
  ),
  h3: ({ children }) => (
    <h3 className="text-[15px] font-semibold mt-6 mb-2 first:mt-0 text-[var(--ink)]">{children}</h3>
  ),
  h4: ({ children }) => (
    <h4 className="text-sm font-semibold mt-2.5 mb-1 text-[var(--ink2)]">{children}</h4>
  ),
  h5: ({ children }) => (
    <h5 className="text-xs font-semibold uppercase tracking-wide mt-2.5 mb-1 text-[var(--ink2)]">
      {children}
    </h5>
  ),
  h6: ({ children }) => (
    <h6 className="text-xs font-semibold uppercase tracking-wide mt-2 mb-1 text-[var(--ink3)]">
      {children}
    </h6>
  ),
  p: ({ children }) => (
    <p className="my-3.5 first:mt-0 last:mb-0 text-[15px] leading-7 text-[var(--ink)]">{children}</p>
  ),
  strong: ({ children }) => (
    <strong className="font-semibold text-[var(--ink)]">{children}</strong>
  ),
  em: ({ children }) => <em className="italic">{children}</em>,
  del: ({ children }) => (
    <del className="line-through text-[var(--ink3)]">{children}</del>
  ),
  hr: () => <hr className="my-3 border-[var(--line)]" />,
  blockquote: ({ children }) => (
    <blockquote className="my-5 border-l-2 border-[var(--accent)] pl-4 text-[var(--ink2)] [&>p]:text-[var(--ink2)]">
      {children}
    </blockquote>
  ),
  ul: ({ children }) => (
    <ul className="my-3.5 space-y-2.5 pl-6 text-[15px] text-[var(--ink)] list-disc marker:text-[var(--ink3)] [&_ul]:my-1 [&_ol]:my-1 [&_ul]:list-[circle]">
      {children}
    </ul>
  ),
  ol: ({ start, children }) => (
    <ol
      start={start}
      className="my-3.5 space-y-2.5 pl-6 text-[15px] text-[var(--ink)] list-decimal marker:text-[var(--ink3)] [&_ul]:my-1 [&_ol]:my-1"
    >
      {children}
    </ol>
  ),
  li: ({ children }) => <li className="pl-1 leading-7 [&>p]:my-1">{children}</li>,
  a: ({ href, children }) => {
    if (!isSafeHref(href)) {
      return <span>{children}</span>;
    }
    const trimmed = href.trim();
    return (
      <a
        href={trimmed}
        target={trimmed.startsWith('#') ? undefined : '_blank'}
        rel="noreferrer"
        className="text-[var(--accent)] underline underline-offset-2 hover:opacity-80"
      >
        {children}
      </a>
    );
  },
  code: inlineCode,
  pre: ({ children }) => {
    let rawCode: string;
    if (isValidElement<{ children?: ReactNode }>(children)) {
      rawCode = extractTextContent(children.props.children);
    } else {
      rawCode = extractTextContent(children);
    }
    const code = rawCode.replace(/\n$/, '');
    return (
      <div className="my-4 flex items-start rounded-md border border-[var(--tline)] bg-[var(--term)] text-[var(--tink)]">
                <pre className="min-w-0 flex-1 py-3 pl-4 pr-2 overflow-x-auto font-mono-tabular text-[13px] leading-6">
          <code>{code}</code>
        </pre>
        <CopyButton value={code} className="m-2 shrink-0" />
      </div>
    );
  },
  table: ({ children }) => (
    <div className="my-5 overflow-x-auto">
      <table className="w-full border-collapse">
        {children}
      </table>
    </div>
  ),
  thead: ({ children }) => <thead>{children}</thead>,
  tr: ({ children }) => <tr className="border-b border-[var(--line)]">{children}</tr>,
  th: ({ children }) => (
    <th className="py-2 pr-4 text-left text-xs font-semibold text-[var(--ink2)]">
      {children}
    </th>
  ),
  td: ({ children }) => (
    <td className="py-2.5 pr-4 text-left text-sm text-[var(--ink)]">
      {children}
    </td>
  ),
};

/**
 * Picture addresses reach the img component as written, so it can resolve them against the pack. Every other
 * address must be a safe link.
 */
function transformUrl(url: string, key: string): string {
  if (key === 'src') return url;
  return isSafeHref(url) ? url : '';
}

export function MarkdownView({
  content,
  className = '',
  pictureDir = '.',
}: {
  content: string;
  className?: string;
  /** The text's folder in the pack. Pictures in the text are relative to it. */
  pictureDir?: string;
}) {
  const components = useMemo<Components>(
    () => ({
      ...markdownComponents,
      img: ({ src, alt }) => (
        <PackPicture src={typeof src === 'string' ? src : undefined} alt={alt} dir={pictureDir} />
      ),
    }),
    [pictureDir],
  );

  if (!content.trim()) {
    return null;
  }

  return (
    <div className={className}>
      <ReactMarkdown
        remarkPlugins={[remarkGfm, remarkEscapeRawHtml]}
        urlTransform={transformUrl}
        components={components}
      >
        {content}
      </ReactMarkdown>
    </div>
  );
}
