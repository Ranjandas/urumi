import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { ThemeProvider } from '../theme/ThemeProvider';
import { apiClient } from '../api/client';
import type { Report, SessionRecord } from '../api/types';
import { ScoreReport } from './ScoreReport';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('ScoreReport', () => {
  it('marks reports with errored checks as incomplete and distinguishes error vs fail checks', async () => {
    const report: Report = {
      schemaVersion: 'report.v1',
      sessionId: 'sess-inc',
      packId: 'demo',
      packTitle: 'Demo Pack',
      scenarioId: 'demo',
      scenarioTitle: 'Demo Scenario',
      mode: 'strict',
      passingScore: 70,
      passed: false,
      incomplete: true,
      errorCount: 1,
      score: 75,
      maxScore: 100,
      percentage: 75,
      domains: [{ domainId: 'core', title: 'Core', score: 75, maxScore: 100, percentage: 75 }],
      questions: [
        {
          questionId: 'q1',
          title: 'Mixed checks task',
          type: 'lab',
          domain: 'core',
          status: 'error',
          passed: false,
          incomplete: true,
          errorCount: 1,
          score: 50,
          maxScore: 100,
          checks: [
            {
              checkId: 'c-pass',
              description: 'Service is reachable',
              status: 'passed',
              passed: true,
              score: 50,
              maxScore: 50,
              durationMs: 12,
            },
            {
              checkId: 'c-fail',
              description: 'Config matches',
              status: 'failed',
              passed: false,
              score: 0,
              maxScore: 25,
              expected: 'true',
              got: 'false',
              durationMs: 9,
            },
            {
              checkId: 'c-err',
              description: 'Remote target check',
              status: 'error',
              passed: false,
              score: 0,
              maxScore: 25,
              error: 'context deadline exceeded',
              durationMs: 5000,
            },
          ],
        },
      ],
      generatedAt: '2026-12-16T12:00:00Z',
    };

    vi.spyOn(apiClient, 'getSessionReport').mockResolvedValue(report);

    render(
      <ThemeProvider>
        <ScoreReport
          sessionId="sess-inc"
          versionInfo={null}
          onBackToLibrary={() => {}}
          onPracticeQuestion={async () => {}}
          labKept={false}
          onStopLab={async () => {}}
        />
      </ThemeProvider>,
    );

    expect(await screen.findByText('INCOMPLETE')).toBeInTheDocument();
    expect(screen.getByText('Grading incomplete (75%)')).toBeInTheDocument();
    expect(screen.getByRole('alert')).toHaveTextContent(
      '1 check could not run because of an error, so this result is marked incomplete.',
    );
    expect(screen.getByText('Incomplete')).toBeInTheDocument();
    expect(screen.getByText('Error')).toBeInTheDocument();
    expect(screen.getByText('context deadline exceeded')).toBeInTheDocument();
  });

  it('says that the lab could not be removed, and removes it', async () => {
    vi.spyOn(apiClient, 'getSessionReport').mockResolvedValue({
      schemaVersion: 'report.v1',
      sessionId: 's1',
      packId: 'demo',
      packTitle: 'Demo Pack',
      scenarioId: 'demo',
      scenarioTitle: 'Demo Scenario',
      mode: 'strict',
      passingScore: 70,
      passed: true,
      score: 100,
      maxScore: 100,
      percentage: 100,
      domains: [],
      questions: [],
      generatedAt: '2026-12-16T12:00:00Z',
    });
    const onStopLab = vi.fn(async () => {});
    render(
      <ThemeProvider>
        <ScoreReport
          sessionId="s1"
          versionInfo={null}
          onBackToLibrary={() => {}}
          onPracticeQuestion={async () => {}}
          labKept={false}
          leftoverLab={{ id: 's1', state: 'orphaned', errorMessage: 'Docker is not running' } as SessionRecord}
          onStopLab={onStopLab}
        />
      </ThemeProvider>,
    );
    expect(await screen.findByRole('alert')).toHaveTextContent('The lab could not be removed.');
    expect(screen.getByRole('alert')).toHaveTextContent('Docker is not running');
    fireEvent.click(screen.getByText('Remove lab'));
    await waitFor(() => expect(onStopLab).toHaveBeenCalledWith('s1'));
  });

  it('warns before PDF export when the report contains non-Latin scripts', async () => {
    vi.spyOn(apiClient, 'getSessionReport').mockResolvedValue({
      schemaVersion: 'report.v1',
      sessionId: 's-i18n',
      packId: 'demo',
      packTitle: 'Demo Pack',
      scenarioId: 'demo',
      scenarioTitle: '日本語のシナリオ',
      mode: 'practice',
      passingScore: 70,
      passed: true,
      score: 100,
      maxScore: 100,
      percentage: 100,
      domains: [],
      questions: [],
      generatedAt: '2026-12-16T12:00:00Z',
    });

    render(
      <ThemeProvider>
        <ScoreReport
          sessionId="s-i18n"
          versionInfo={null}
          onBackToLibrary={() => {}}
          onPracticeQuestion={async () => {}}
          labKept={false}
          onStopLab={async () => {}}
        />
      </ThemeProvider>,
    );

    expect(
      await screen.findByText(/outside the PDF's Western European font/i),
    ).toBeInTheDocument();
  });

  it('does not show the PDF font notice for Western European text', async () => {
    vi.spyOn(apiClient, 'getSessionReport').mockResolvedValue({
      schemaVersion: 'report.v1',
      sessionId: 's-latin',
      packId: 'demo',
      packTitle: 'Demo Pack',
      scenarioId: 'demo',
      scenarioTitle: 'Café & Prüfung — résumé…',
      mode: 'practice',
      passingScore: 70,
      passed: true,
      score: 100,
      maxScore: 100,
      percentage: 100,
      domains: [],
      questions: [],
      generatedAt: '2026-12-16T12:00:00Z',
    });

    render(
      <ThemeProvider>
        <ScoreReport
          sessionId="s-latin"
          versionInfo={null}
          onBackToLibrary={() => {}}
          onPracticeQuestion={async () => {}}
          labKept={false}
          onStopLab={async () => {}}
        />
      </ThemeProvider>,
    );

    expect(await screen.findByText('Passed with 100%')).toBeInTheDocument();
    expect(screen.queryByText(/outside the PDF's Western European font/i)).not.toBeInTheDocument();
  });
});
