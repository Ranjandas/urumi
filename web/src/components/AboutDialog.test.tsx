import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { AboutDialog } from './AboutDialog';

describe('AboutDialog', () => {
  it('says Urumi is not affiliated with any vendor, and links to the content rules and reports', () => {
    render(<AboutDialog open onOpenChange={() => {}} versionInfo={null} onOpenStory={() => {}} />);
    expect(screen.getByText(/not affiliated with any certification vendor/)).toBeTruthy();
    expect(screen.getByRole('link', { name: 'content rules' }).getAttribute('href')).toBe(
      'https://urumi.dev/write-packs/content-rules/',
    );
    expect(screen.getByRole('link', { name: 'Report a scenario' }).getAttribute('href')).toBe(
      'https://urumi.dev/write-packs/content-rules/#report-a-scenario',
    );
  });
});
