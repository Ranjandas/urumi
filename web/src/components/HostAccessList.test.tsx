import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, render, screen, within } from '@testing-library/react';
import { HostAccessList } from './HostAccessList';

afterEach(cleanup);

describe('HostAccessList', () => {
  it('says so when the exam names nothing on the computer', () => {
    render(<HostAccessList items={[]} />);
    expect(screen.getByText(/names nothing that it runs or reads/)).toBeInTheDocument();
  });

  it('lists each item with its details and marks warnings for screen readers', () => {
    render(
      <HostAccessList
        items={[
          { kind: 'files', text: 'Reads these files on your computer:', details: ['~/.kube/config'], warning: true },
          { kind: 'terminal', text: 'Opens a terminal on your computer as you (Shell).' },
        ]}
      />,
    );
    const list = screen.getByRole('list', { name: 'What this exam does on your computer' });
    const items = within(list).getAllByRole('listitem').filter((li) => li.parentElement === list);
    expect(items).toHaveLength(2);
    expect(items[0]).toHaveTextContent('Warning: Reads these files on your computer:');
    expect(items[0]).toHaveTextContent('~/.kube/config');
    expect(items[1]).not.toHaveTextContent('Warning');
  });
});
