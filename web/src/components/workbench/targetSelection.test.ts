import { describe, expect, it } from 'vitest';
import type { TargetEndpoint } from '../../api/types';
import {
  getEditorTargets,
  getTerminalTargets,
  hasEditorCapability,
  hasTerminalCapability,
  hasWebTabCapability,
  normalizeTargets,
  selectDefaultEditorTarget,
  selectDefaultTerminalTarget,
} from './targetSelection';

const gopherstackTarget: TargetEndpoint = {
  id: 'gopherstack',
  label: 'Gopherstack AWS Dashboard',
  host: 'gopherstack',
  urls: { web: 'http://127.0.0.1:8000/dashboard' },
  transport: { type: 'http-proxy', service: 'gopherstack', port: 8000, path: '/dashboard' },
  capabilities: { terminal: false, webTab: true },
};

const vaultTarget: TargetEndpoint = {
  id: 'vault-1',
  label: 'Vault Web UI (Leader)',
  host: 'vault-1',
  urls: { web: 'http://127.0.0.1:8200/ui' },
  transport: { type: 'http-proxy', service: 'vault-1', port: 8200, path: '/ui' },
  capabilities: { terminal: false, webTab: true },
};

const workstationTarget: TargetEndpoint = {
  id: 'workstation',
  label: 'Terraform Workstation',
  default: true,
  host: 'workstation',
  transport: { type: 'docker-exec', service: 'workstation', shell: ['/bin/sh'], workdir: '/workspace' },
  capabilities: {
    terminal: true,
    editor: { enabled: true, rootPath: '/workspace' },
  },
};

describe('targetSelection', () => {
  it('selects default:true target even when it sorts alphabetically after proxy targets', () => {
    const targets = [gopherstackTarget, workstationTarget];

    expect(getTerminalTargets(targets).map((t) => t.id)).toEqual(['workstation']);
    expect(getEditorTargets(targets).map((t) => t.id)).toEqual(['workstation']);
    expect(selectDefaultTerminalTarget(targets)?.id).toBe('workstation');
    expect(selectDefaultEditorTarget(targets)?.id).toBe('workstation');
    expect(hasTerminalCapability(gopherstackTarget)).toBe(false);
    expect(hasEditorCapability(gopherstackTarget)).toBe(false);
    expect(hasWebTabCapability(gopherstackTarget)).toBe(true);
  });

  it('selects workstation over a web tab target', () => {
    const targets = [vaultTarget, workstationTarget];

    expect(selectDefaultTerminalTarget(targets)?.id).toBe('workstation');
    expect(selectDefaultEditorTarget(targets)?.id).toBe('workstation');
    expect(getTerminalTargets(targets).map((t) => t.id)).toEqual(['workstation']);
  });

  it('falls back to the first declared capable target when none is marked default', () => {
    const zFirst: TargetEndpoint = {
      id: 'z-node',
      label: 'Z Node',
      host: 'z-node',
      transport: { type: 'local-pty' },
      capabilities: { terminal: true, editor: { enabled: true, rootPath: '/z' } },
    };
    const aSecond: TargetEndpoint = {
      id: 'a-node',
      label: 'A Node',
      host: 'a-node',
      transport: { type: 'local-pty' },
      capabilities: { terminal: true, editor: { enabled: true, rootPath: '/a' } },
    };
    const targets = [gopherstackTarget, zFirst, aSecond];

    expect(selectDefaultTerminalTarget(targets)?.id).toBe('z-node');
    expect(selectDefaultEditorTarget(targets)?.id).toBe('z-node');
  });

  it('returns undefined and empty lists when no target supports terminal or editor', () => {
    const targets = [gopherstackTarget, vaultTarget];

    expect(getTerminalTargets(targets)).toEqual([]);
    expect(getEditorTargets(targets)).toEqual([]);
    expect(selectDefaultTerminalTarget(targets)).toBeUndefined();
    expect(selectDefaultEditorTarget(targets)).toBeUndefined();
  });

  it('requires explicit terminal:true and editor.enabled:true', () => {
    const omitted: TargetEndpoint = {
      id: 'omitted',
      label: 'Omitted',
      host: '127.0.0.1',
      transport: { type: 'local-pty' },
      capabilities: {},
    };
    expect(hasTerminalCapability(omitted)).toBe(false);
    expect(hasEditorCapability(omitted)).toBe(false);
    expect(hasWebTabCapability(omitted)).toBe(false);
  });

  it('normalizes both array and legacy map payloads', () => {
    expect(normalizeTargets([gopherstackTarget, workstationTarget]).map((t) => t.id)).toEqual([
      'gopherstack',
      'workstation',
    ]);
    expect(normalizeTargets({ a: gopherstackTarget, b: workstationTarget }).map((t) => t.id)).toEqual([
      'a',
      'b',
    ].map((k) => (k === 'a' ? 'gopherstack' : 'workstation')));
    expect(normalizeTargets(null)).toEqual([]);
  });
});
