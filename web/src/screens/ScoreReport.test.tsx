import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/react';
import { ThemeProvider } from '../theme/ThemeProvider';
import { apiClient } from '../api/client';
import type { Report } from '../api/types';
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
});
