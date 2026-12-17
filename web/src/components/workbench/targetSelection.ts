import type { TargetEndpoint } from '../../api/types';

export function normalizeTargets(
  raw?: TargetEndpoint[] | Record<string, TargetEndpoint> | null,
): TargetEndpoint[] {
  if (!raw) return [];
  if (Array.isArray(raw)) return raw;
  return Object.values(raw);
}

export function hasTerminalCapability(target: TargetEndpoint): boolean {
  return target.capabilities?.terminal === true;
}

export function hasEditorCapability(target: TargetEndpoint): boolean {
  return target.capabilities?.editor?.enabled === true;
}

export function hasWebTabCapability(target: TargetEndpoint): boolean {
  return (
    target.capabilities?.webTab === true ||
    Object.keys(target.urls ?? {}).length > 0
  );
}

export function getTerminalTargets(targets: TargetEndpoint[]): TargetEndpoint[] {
  return targets.filter(hasTerminalCapability);
}

export function getEditorTargets(targets: TargetEndpoint[]): TargetEndpoint[] {
  return targets.filter(hasEditorCapability);
}

export function selectDefaultTerminalTarget(
  targets: TargetEndpoint[],
): TargetEndpoint | undefined {
  const terminalTargets = getTerminalTargets(targets);
  return terminalTargets.find((t) => t.default) ?? terminalTargets[0];
}

export function selectDefaultEditorTarget(
  targets: TargetEndpoint[],
): TargetEndpoint | undefined {
  const editorTargets = getEditorTargets(targets);
  return editorTargets.find((t) => t.default) ?? editorTargets[0];
}
