const EXT_TO_LANGUAGE: Record<string, string> = {
  tf: 'hcl',
  tfvars: 'hcl',
  hcl: 'hcl',
  yaml: 'yaml',
  yml: 'yaml',
  json: 'json',
  sh: 'shell',
  bash: 'shell',
  zsh: 'shell',
  md: 'markdown',
  markdown: 'markdown',
  ini: 'ini',
  conf: 'ini',
  cfg: 'ini',
  toml: 'ini',
  env: 'ini',
  go: 'go',
  py: 'python',
  ts: 'typescript',
  tsx: 'typescript',
  js: 'javascript',
  jsx: 'javascript',
  css: 'css',
  html: 'html',
  xml: 'xml',
  sql: 'sql',
};

export function detectMonacoLanguage(filePath: string): string {
  const clean = filePath.split('/').pop()?.toLowerCase() ?? '';
  if (clean === 'dockerfile' || clean.startsWith('dockerfile.')) {
    return 'dockerfile';
  }
  const idx = clean.lastIndexOf('.');
  if (idx < 0 || idx === clean.length - 1) {
    return 'plaintext';
  }
  const ext = clean.slice(idx + 1);
  return EXT_TO_LANGUAGE[ext] ?? 'plaintext';
}
