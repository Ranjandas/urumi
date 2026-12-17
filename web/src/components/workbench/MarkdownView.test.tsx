import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, render, screen } from '@testing-library/react';
import { MarkdownView } from './MarkdownView';

afterEach(() => {
  cleanup();
});

describe('MarkdownView', () => {
  it('renders empty or whitespace-only content as nothing', () => {
    const { container } = render(<MarkdownView content={'   \n  '} />);
    expect(container).toBeEmptyDOMElement();
  });

  it('renders tables, nested lists, and inline code inside bold within ordered lists', () => {
    const md = [
      '1. **Save `outputs`** to these files:',
      '',
      '   | Value | File |',
      '   | --- | --- |',
      '   | Bucket names | `s3.txt` |',
      '',
      '2. Run a plan:',
      '   - it should show no changes',
      '3. Finish.',
    ].join('\n');

    const { container } = render(<MarkdownView content={md} />);

    const topList = container.querySelector(':scope > div > ol');
    expect(topList).not.toBeNull();
    const topItems = Array.from(topList!.children).filter((el) => el.tagName === 'LI');
    expect(topItems).toHaveLength(3);

    // First item has strong with nested inline code AND the table inside the same <li>
    const strong = topItems[0].querySelector('strong');
    expect(strong).not.toBeNull();
    expect(strong!.querySelector('code')?.textContent).toBe('outputs');

    const table = topItems[0].querySelector('table');
    expect(table).not.toBeNull();
    expect(
      Array.from(table!.querySelectorAll('th')).map((el) => el.textContent),
    ).toEqual(['Value', 'File']);
    const cells = Array.from(table!.querySelectorAll('td'));
    expect(cells.map((el) => el.textContent)).toEqual(['Bucket names', 's3.txt']);
    expect(cells[1].querySelector('code')?.textContent).toBe('s3.txt');

    // Second item contains a nested bullet list
    const nestedUl = topItems[1].querySelector('ul');
    expect(nestedUl).not.toBeNull();
    expect(nestedUl!.querySelector('li')?.textContent).toContain('it should show no changes');

    expect(topItems[2].textContent).toContain('Finish.');
  });

  it('keeps indented continuation paragraphs inside the list item', () => {
    const md = [
      '1. First item',
      '',
      '   Indented continuation paragraph.',
      '',
      '2. Second item',
    ].join('\n');

    const { container } = render(<MarkdownView content={md} />);
    const lists = container.querySelectorAll('ol');
    expect(lists).toHaveLength(1);
    const items = Array.from(lists[0].children).filter((el) => el.tagName === 'LI');
    expect(items).toHaveLength(2);
    expect(items[0].textContent).toContain('Indented continuation paragraph.');
  });

  it('preserves ordered list start numbers when interrupted', () => {
    const md = [
      '1. Step one',
      '',
      'Interruption paragraph.',
      '',
      '4. Step four',
    ].join('\n');

    const { container } = render(<MarkdownView content={md} />);
    const lists = container.querySelectorAll('ol');
    expect(lists).toHaveLength(2);
    expect(lists[1]).toHaveAttribute('start', '4');
  });

  it('renders italics and headings h1 through h6', () => {
    const md = [
      '# Heading 1',
      '## Heading 2',
      '### Heading 3',
      '#### Heading 4',
      '##### Heading 5',
      '###### Heading 6',
      '',
      'This has *italicized* text and ~~struck~~ text.',
    ].join('\n');

    const { container } = render(<MarkdownView content={md} />);
    expect(container.querySelector('h1')).toHaveTextContent('Heading 1');
    expect(container.querySelector('h2')).toHaveTextContent('Heading 2');
    expect(container.querySelector('h3')).toHaveTextContent('Heading 3');
    expect(container.querySelector('h4')).toHaveTextContent('Heading 4');
    expect(container.querySelector('h5')).toHaveTextContent('Heading 5');
    expect(container.querySelector('h6')).toHaveTextContent('Heading 6');
    expect(container.querySelector('em')).toHaveTextContent('italicized');
    expect(container.querySelector('del')).toHaveTextContent('struck');
  });

  it('renders fenced code blocks with a copy button', () => {
    const md = ['```bash', 'echo "hello"', 'ls -la', '```'].join('\n');

    const { container } = render(<MarkdownView content={md} />);
    const copyButton = screen.getByRole('button', { name: 'Copy code' });
    expect(copyButton).toBeInTheDocument();
    const pre = container.querySelector('pre');
    expect(pre).not.toBeNull();
    expect(pre!.querySelector('code')?.textContent).toBe('echo "hello"\nls -la');
  });

  it('enforces safe link schemes while keeping https, http, and anchor links', () => {
    const md = [
      '- [HTTPS](https://example.com/docs)',
      '- [HTTP](http://127.0.0.1:8080/health)',
      '- [Anchor](#section-1)',
      '- [JS](javascript:alert(1))',
      '- [Data](data:text/html,<script>alert(1)</script>)',
    ].join('\n');

    render(<MarkdownView content={md} />);

    const httpsLink = screen.getByRole('link', { name: 'HTTPS' });
    expect(httpsLink).toHaveAttribute('href', 'https://example.com/docs');
    expect(httpsLink).toHaveAttribute('target', '_blank');

    const httpLink = screen.getByRole('link', { name: 'HTTP' });
    expect(httpLink).toHaveAttribute('href', 'http://127.0.0.1:8080/health');
    expect(httpLink).toHaveAttribute('target', '_blank');

    const anchorLink = screen.getByRole('link', { name: 'Anchor' });
    expect(anchorLink).toHaveAttribute('href', '#section-1');
    expect(anchorLink).not.toHaveAttribute('target');

    expect(screen.queryByRole('link', { name: 'JS' })).toBeNull();
    expect(screen.getByText('JS')).toBeInTheDocument();

    expect(screen.queryByRole('link', { name: 'Data' })).toBeNull();
    expect(screen.getByText('Data')).toBeInTheDocument();
  });

  it('escapes raw HTML blocks and unrecognized angle-bracket tags as visible text', () => {
    const md = [
      '<script>alert(1)</script>',
      '',
      'Run `kubectl logs` on <pod-name> in <namespace>.',
      '',
      '<div>block html</div>',
    ].join('\n');

    const { container } = render(<MarkdownView content={md} />);
    expect(container.querySelector('script')).toBeNull();
    expect(container.querySelector('pod-name')).toBeNull();
    expect(container.querySelector('namespace')).toBeNull();
    expect(container.querySelectorAll('div')).toHaveLength(1); // only outer MarkdownView wrapper

    expect(container.textContent).toContain('<script>alert(1)</script>');
    expect(container.textContent).toContain('<pod-name>');
    expect(container.textContent).toContain('<namespace>');
    expect(container.textContent).toContain('<div>block html</div>');
  });
});
