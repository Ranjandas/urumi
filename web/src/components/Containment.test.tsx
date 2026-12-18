import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, render, screen } from '@testing-library/react';
import { SANDBOX_NEEDS_URL, SandboxStatusBanner, SandboxUnavailableNotice } from './Containment';

afterEach(cleanup);

describe('SandboxStatusBanner', () => {
  it('shows nothing while the sandbox is on', () => {
    const { container } = render(<SandboxStatusBanner status={{ state: 'on' }} />);
    expect(container).toBeEmptyDOMElement();
  });

  it('says loudly when the sandbox is off', () => {
    render(<SandboxStatusBanner status={{ state: 'off' }} />);
    expect(screen.getByRole('alert')).toHaveTextContent('Urumi’s sandbox is off');
    expect(screen.getByRole('alert')).toHaveTextContent('any of your files');
    expect(screen.getByRole('link', { name: /What the sandbox needs/ })).toHaveAttribute('href', SANDBOX_NEEDS_URL);
  });

  it('says why the sandbox can’t run, and what still works', () => {
    render(<SandboxStatusBanner status={{ state: 'unavailable', reason: 'This kernel is too old.' }} />);
    const alert = screen.getByRole('alert');
    expect(alert).toHaveTextContent('can’t run on this computer');
    expect(alert).toHaveTextContent('This kernel is too old. Scenarios that run commands on your computer won’t start.');
    expect(alert).toHaveTextContent('only in containers or machines still work');
  });
});

describe('SandboxUnavailableNotice', () => {
  it('says how to run the scenario without the sandbox', () => {
    render(<SandboxUnavailableNotice reason="This kernel is too old." />);
    const alert = screen.getByRole('alert');
    expect(alert).toHaveTextContent('can’t run here: This kernel is too old. To run it');
    expect(alert).toHaveTextContent('URUMI_SANDBOX=off');
  });
});
