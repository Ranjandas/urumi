import { BookOpen, ExternalLink, X } from 'lucide-react';
import { RawDialog } from './ui/Dialog';
import { UrumiMark } from './brand/UrumiMark';
import { Badge } from './ui/Badge';
import type { VersionInfo } from '../api/types';

export interface AboutDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  versionInfo: VersionInfo | null;
  onOpenStory: () => void;
}

export function AboutDialog({ open, onOpenChange, versionInfo, onOpenStory }: AboutDialogProps) {
  return (
    <RawDialog.Root open={open} onOpenChange={onOpenChange}>
      <RawDialog.Portal>
        <RawDialog.Backdrop className="fixed inset-0 z-50 bg-[var(--shade)]/60 backdrop-blur-[1px]" />
        <RawDialog.Popup className="fixed left-1/2 top-1/2 z-50 w-[calc(100vw-2rem)] max-w-lg -translate-x-1/2 -translate-y-1/2 rounded-lg border border-[var(--line)] bg-[var(--surface)] text-[var(--ink)] shadow-2xl overflow-hidden focus:outline-none">
          {/* Brand header */}
          <div
            data-surface="hero"
            className="bg-[var(--hero)] text-on-hero px-6 py-5 flex items-start justify-between gap-4"
          >
            <div className="flex items-center gap-4">
              <UrumiMark size={52} className="text-on-hero shrink-0" />
              <div>
                <RawDialog.Title className="font-display text-2xl font-semibold leading-tight">
                  Urumi{' '}
                  <span lang="ml" className="ml-1 text-lg font-normal text-on-hero/80">
                    ഉറുമി
                  </span>
                </RawDialog.Title>
                <p className="text-sm text-on-hero/90">
                  Practice is your edge.{' '}
                  <button
                    type="button"
                    onClick={onOpenStory}
                    className="underline underline-offset-2 hover:text-on-hero cursor-pointer"
                  >
                    Read the story
                  </button>
                </p>
                <RawDialog.Description className="text-xs font-mono-tabular text-on-hero/80 mt-0.5">
                  {versionInfo ? `v${versionInfo.version.replace(/^v/, '')}` : 'dev'}
                </RawDialog.Description>
              </div>
            </div>
            <RawDialog.Close
              aria-label="Close About dialog"
              className="rounded p-1 text-on-hero/80 hover:bg-on-hero/15 hover:text-on-hero cursor-pointer"
            >
              <X className="w-4 h-4" />
            </RawDialog.Close>
          </div>

          <div className="p-6 space-y-5 text-sm">
            {!versionInfo ? (
              <p className="text-[var(--ink2)]">Loading build metadata...</p>
            ) : (
              <>
                <dl className="grid grid-cols-2 gap-x-4 gap-y-2.5 text-xs">
                  <div>
                    <dt className="text-[var(--ink3)] uppercase tracking-wider">Commit SHA</dt>
                    <dd className="font-mono-tabular font-medium mt-0.5">{versionInfo.commit}</dd>
                  </div>
                  <div>
                    <dt className="text-[var(--ink3)] uppercase tracking-wider">Build Date</dt>
                    <dd className="font-mono-tabular font-medium mt-0.5">
                      {versionInfo.buildDate}
                    </dd>
                  </div>
                  <div>
                    <dt className="text-[var(--ink3)] uppercase tracking-wider">Go Runtime</dt>
                    <dd className="font-mono-tabular font-medium mt-0.5">
                      {versionInfo.goVersion}
                    </dd>
                  </div>
                  <div>
                    <dt className="text-[var(--ink3)] uppercase tracking-wider">Platform</dt>
                    <dd className="font-mono-tabular font-medium mt-0.5">
                      {versionInfo.platform}
                    </dd>
                  </div>
                </dl>

                <div className="border-t border-[var(--line)] pt-4 space-y-2">
                  <div className="text-xs font-semibold uppercase tracking-wider text-[var(--ink3)]">
                    Supported Schemas & Contracts
                  </div>
                  <div className="flex flex-wrap gap-1.5 font-mono-tabular">
                    <Badge tone="accent">scenario: {versionInfo.schemas.scenario}</Badge>
                    <Badge tone="neutral">plugin: {versionInfo.pluginProtocol}</Badge>
                    <Badge tone="neutral">catalog: {versionInfo.schemas.catalog}</Badge>
                    <Badge tone="neutral">report: {versionInfo.schemas.report}</Badge>
                  </div>
                </div>

                <div className="border-t border-[var(--line)] pt-4 space-y-2">
                  <div className="text-xs font-semibold uppercase tracking-wider text-[var(--ink3)]">
                    Drivers ({versionInfo.drivers.length})
                  </div>
                  <ul className="space-y-1.5">
                    {versionInfo.drivers.map((d) => (
                      <li
                        key={d.name}
                        className="flex items-center justify-between text-xs rounded border border-[var(--line)] bg-[var(--ground)] px-3 py-1.5"
                      >
                        <span className="font-mono-tabular font-semibold">{d.name}</span>
                        <span className="font-mono-tabular text-[var(--ink2)]">
                          {d.version ? `v${d.version}` : 'not started'} {d.builtin ? '• built-in' : '• plugin'}
                        </span>
                      </li>
                    ))}
                  </ul>
                </div>
              </>
            )}

            <p className="text-xs text-[var(--ink2)]">
              Urumi is not affiliated with any certification vendor. Scenarios come from their authors,
              who follow the{' '}
              <a
                href="https://urumi.dev/write-packs/content-rules/"
                target="_blank"
                rel="noreferrer"
                className="font-medium text-[var(--accent)] hover:underline"
              >
                content rules
              </a>
              .{' '}
              <a
                href="https://urumi.dev/write-packs/content-rules/#report-a-scenario"
                target="_blank"
                rel="noreferrer"
                className="font-medium text-[var(--accent)] hover:underline"
              >
                Report a scenario
              </a>
            </p>

            <p className="text-xs text-[var(--ink2)]">
              Open source under the{' '}
              <a
                href="https://github.com/Ranjandas/urumi/blob/main/LICENSE"
                target="_blank"
                rel="noreferrer"
                className="font-medium text-[var(--accent)] hover:underline"
              >
                Apache License 2.0
              </a>
              .
            </p>

            <div className="border-t border-[var(--line)] pt-4 flex items-center justify-between text-xs">
              <a
                href="https://urumi.dev/docs/"
                target="_blank"
                rel="noreferrer"
                className="inline-flex items-center gap-1.5 font-medium text-[var(--accent)] hover:underline"
              >
                <BookOpen className="w-3.5 h-3.5" />
                Documentation
              </a>
              <a
                href="https://github.com/Ranjandas/urumi/releases"
                target="_blank"
                rel="noreferrer"
                className="inline-flex items-center gap-1.5 font-medium text-[var(--accent)] hover:underline"
              >
                Release notes
                <ExternalLink className="w-3.5 h-3.5" />
              </a>
              <a
                href="/third-party-notices.txt"
                target="_blank"
                rel="noreferrer"
                className="inline-flex items-center gap-1.5 font-medium text-[var(--accent)] hover:underline"
              >
                Third-party notices
                <ExternalLink className="w-3.5 h-3.5" />
              </a>
            </div>
          </div>
        </RawDialog.Popup>
      </RawDialog.Portal>
    </RawDialog.Root>
  );
}
