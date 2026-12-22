# Tests docs/public/install.ps1 on Windows with the files of a release. To make some without
# publishing:
#
#   goreleaser release --snapshot --clean --skip=publish,sbom
#
# or use published ones:
#
#   gh release download --dir C:\release -p checksums.txt -p 'urumi*_windows_*.zip'
#   pwsh scripts/test-install.ps1 C:\release [powershell|pwsh]
#
# A small server on 127.0.0.1 stands in for GitHub's releases page, so the test needs no network
# access. The install runs in a child process of the shell named, the way a person runs it: piped
# into Invoke-Expression. It needs Python 3 for the server.
param(
  [Parameter(Mandatory = $true)][string]$Release,
  [string]$Shell = 'powershell'
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 2

$Release = (Resolve-Path -LiteralPath $Release).ProviderPath
$Script = Join-Path $PSScriptRoot '..\docs\public\install.ps1'
$Arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$V = Get-ChildItem -LiteralPath $Release -Filter "urumi_*_windows_$Arch.zip" |
  ForEach-Object { if ($_.Name -match "^urumi_(.+)_windows_$Arch\.zip$") { $Matches[1] } } |
  Select-Object -First 1
if (-not $V) { throw "No Windows release files for $Arch in $Release" }

$T = Join-Path ([IO.Path]::GetTempPath()) ('urumi-install-test-' + [IO.Path]::GetRandomFileName())
New-Item -ItemType Directory -Path $T | Out-Null
$Serve = Join-Path $T 'serve'
New-Item -ItemType Directory -Path $Serve | Out-Null
$Latest = Join-Path $T 'latest.txt'
$Feed = Join-Path $T 'releases.atom'

# The server reads these files on every request, so a test changes what it serves by writing them.
@'
import http.server, os, sys
serve, latest, feed, portfile = sys.argv[1:5]
class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def send(self, code, body=b"", headers=()):
        self.send_response(code)
        for k, v in headers: self.send_header(k, v)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if self.command != "HEAD": self.wfile.write(body)
    def do_HEAD(self): self.do_GET()
    def do_GET(self):
        p = self.path
        if p == "/releases/latest":
            return self.send(302, headers=[("Location", open(latest).read().strip())])
        if p == "/releases.atom":
            return self.send(200, open(feed, "rb").read()) if os.path.getsize(feed) else self.send(404)
        if p.startswith("/releases/download/"):
            f = os.path.join(serve, *p[len("/releases/download/"):].split("/"))
            if os.path.isfile(f): return self.send(200, open(f, "rb").read())
        self.send(404)
s = http.server.ThreadingHTTPServer(("127.0.0.1", 0), H)
open(portfile, "w").write(str(s.server_address[1]))
s.serve_forever()
'@ | Set-Content -LiteralPath (Join-Path $T 'server.py') -Encoding ascii

function Set-Served([string]$From, [string]$LatestTag, [string[]]$FeedTags) {
  $dir = Join-Path $Serve "v$V"
  Remove-Item -LiteralPath $dir -Recurse -Force -ErrorAction SilentlyContinue
  New-Item -ItemType Directory -Path $dir | Out-Null
  Copy-Item -Path (Join-Path $From '*') -Destination $dir
  $loc = if ($LatestTag) { "$Base/tag/v$LatestTag" } else { $Base }
  Set-Content -LiteralPath $Latest -Value $loc -Encoding ascii
  $lines = foreach ($tag in $FeedTags) { "<link rel=`"alternate`" type=`"text/html`" href=`"https://github.com/Ranjandas/urumi/releases/tag/v$tag`"/>" }
  Set-Content -LiteralPath $Feed -Value ([string]::Join("`n", @($lines))) -Encoding ascii -NoNewline
}

function Die([string]$Message) {
  Write-Host "FAIL: $Message"
  Get-Content -LiteralPath (Join-Path $T 'out.txt') -ErrorAction SilentlyContinue | Write-Host
  throw $Message
}

# Install ARGS runs the script in a new shell, piped into Invoke-Expression, and returns whether
# it succeeded. With arguments, it uses the scriptblock form the docs show.
function Install([string]$Arguments = '', [hashtable]$Env = @{}) {
  $code = if ($Arguments) {
    "& ([scriptblock]::Create((Get-Content -Raw -LiteralPath '$Script'))) $Arguments"
  } else {
    "Get-Content -Raw -LiteralPath '$Script' | Invoke-Expression"
  }
  $saved = @{}
  $all = @{ URUMI_RELEASES_URL = $Base }
  foreach ($k in $Env.Keys) { $all[$k] = $Env[$k] }
  foreach ($k in $all.Keys) {
    $saved[$k] = [Environment]::GetEnvironmentVariable($k)
    [Environment]::SetEnvironmentVariable($k, $all[$k])
  }
  try {
    & $Shell -NoProfile -NonInteractive -ExecutionPolicy Bypass -Command $code *> (Join-Path $T 'out.txt')
    return ($LASTEXITCODE -eq 0)
  } finally {
    foreach ($k in $saved.Keys) { [Environment]::SetEnvironmentVariable($k, $saved[$k]) }
  }
}

function Output { Get-Content -Raw -LiteralPath (Join-Path $T 'out.txt') }

function Refused([string]$Want, [string]$Arguments) {
  $none = Join-Path $T 'none'
  if (Install "-Prefix '$none' -NoModifyPath $Arguments") { Die "expected a failure: $Want" }
  if ((Output) -notlike "*$Want*") { Die "expected message: $Want" }
  if (Test-Path -LiteralPath (Join-Path $none 'urumi.exe')) { Die "installed despite: $Want" }
  Write-Host "ok: refuses with '$Want'"
}

$envKey = 'HKCU:\Environment'
$savedPath = (Get-Item $envKey).GetValue('Path', $null, 'DoNotExpandEnvironmentNames')
$python = if (Get-Command python3 -ErrorAction SilentlyContinue) { 'python3' } else { 'python' }
$portFile = Join-Path $T 'port.txt'
Set-Content -LiteralPath $Latest -Value '' -Encoding ascii
Set-Content -LiteralPath $Feed -Value '' -Encoding ascii -NoNewline
$server = Start-Process -FilePath $python -ArgumentList @("`"$(Join-Path $T 'server.py')`"", "`"$Serve`"", "`"$Latest`"", "`"$Feed`"", "`"$portFile`"") -PassThru -WindowStyle Hidden
try {
  for ($i = 0; $i -lt 100 -and -not (Test-Path -LiteralPath $portFile); $i++) { Start-Sleep -Milliseconds 100 }
  Start-Sleep -Milliseconds 200
  $Base = "http://127.0.0.1:$(Get-Content -Raw -LiteralPath $portFile)/releases"
  Write-Host "Testing install.ps1 $V ($Arch) with $Shell"

  # The default: the latest release, into %LOCALAPPDATA%\Programs\Urumi, added to the user's PATH.
  # LOCALAPPDATA points into the test folder, and the user's PATH is put back at the end.
  $local = Join-Path $T 'localappdata'
  Set-Served $Release $V @($V)
  if (-not (Install '' @{ LOCALAPPDATA = $local })) { Die 'default install' }
  $dir = Join-Path $local 'Programs\Urumi'
  if ((& (Join-Path $dir 'urumi.exe') version | Out-String) -notlike "*$V*") { Die 'wrong version installed' }
  if (-not (Test-Path -LiteralPath (Join-Path $dir 'wxc-exec.exe'))) { Die 'wxc-exec.exe was not installed next to urumi.exe' }
  if (Test-Path -LiteralPath (Join-Path $dir 'urumi-driver-kind.exe')) { Die 'installed the kind plugin unasked' }
  $userPath = (Get-Item $envKey).GetValue('Path', '', 'DoNotExpandEnvironmentNames')
  if (@($userPath -split ';') -notcontains $dir) { Die 'did not add the folder to the user PATH' }
  if ((Get-Item $envKey).GetValueKind('Path') -ne 'ExpandString') { Die 'the user PATH is no longer an expandable string' }
  Write-Host 'ok: default install'

  # Run again while urumi.exe is running: it is renamed out of the way.
  $running = Start-Process -FilePath (Join-Path $dir 'urumi.exe') -ArgumentList 'ui', '--no-open', '--port', '0' -PassThru -WindowStyle Hidden
  Start-Sleep -Seconds 2
  try {
    $kind = if ($Arch -eq 'amd64') { '-WithKind' } else { '' }
    if (-not (Install "-Version v$V $kind" @{ LOCALAPPDATA = $local })) { Die 'run again while urumi is running' }
  } finally {
    Stop-Process -Id $running.Id -Force -ErrorAction SilentlyContinue
  }
  if ((Output) -notlike "*Urumi $V -> $V*") { Die 'expected old -> new versions' }
  if ((Output) -like '*added*PATH*') { Die 'added the folder to PATH twice' }
  if ($Arch -eq 'amd64' -and -not (Test-Path -LiteralPath (Join-Path $dir 'urumi-driver-kind.exe'))) { Die 'did not install the kind plugin' }
  if (@(Get-ChildItem -LiteralPath $dir -Force -Filter '.*.new').Count -ne 0) { Die 'left staged files' }
  Write-Host 'ok: run again while urumi is running'

  if (-not (Install '' @{ URUMI_INSTALL_DIR = (Join-Path $T 'a dir') })) { Die 'folder with a space' }
  if (-not (Test-Path -LiteralPath (Join-Path $T 'a dir\urumi.exe'))) { Die 'ignored URUMI_INSTALL_DIR' }
  Write-Host 'ok: URUMI_INSTALL_DIR'

  # Before 1.0 there is no latest release, so the script installs the newest preview. The other
  # versions are older than any real one, even the 0.0.0-SNAPSHOT-<commit> of a trial release.
  Set-Served $Release '' @('0.0.0-0', $V, '0.0.0-0.1')
  if (-not (Install "-Prefix '$T\preview' -NoModifyPath")) { Die 'install the newest preview' }
  if ((& "$T\preview\urumi.exe" version | Out-String) -notlike "*$V*") { Die 'did not install the newest preview' }
  Write-Host 'ok: no stable release installs the newest preview'
  # A tag is in the feed before its files are up, and stays there if the release is withdrawn.
  Set-Served $Release '' @('999.0.0', $V, '998.0.0')
  if (-not (Install "-Prefix '$T\unpublished' -NoModifyPath")) { Die 'skip a version without files' }
  if ((& "$T\unpublished\urumi.exe" version | Out-String) -notlike "*$V*") { Die 'did not skip the versions without files' }
  Write-Host 'ok: skips versions without files'
  Set-Served $Release '' @()
  Refused 'Could not find the newest version' ''

  # -Preview skips the latest stable release when a preview is newer.
  Set-Served $Release '0.0.0-0' @($V, '0.0.0-0')
  if (-not (Install "-Prefix '$T\preview2' -NoModifyPath -Preview")) { Die 'install with -Preview' }
  if ((& "$T\preview2\urumi.exe" version | Out-String) -notlike "*$V*") { Die '-Preview did not install the newest release' }
  Write-Host 'ok: -Preview'

  Set-Served $Release $V @($V)
  Refused 'Check that it exists' '-Version 0.0.0'
  Refused 'Not a version' "-Version '../x'"

  $tampered = Join-Path $T 'tampered'
  New-Item -ItemType Directory -Path $tampered | Out-Null
  Copy-Item -Path (Join-Path $Release 'urumi_*_windows_*.zip') -Destination $tampered
  Get-Content -LiteralPath (Join-Path $Release 'checksums.txt') |
    ForEach-Object { '00000000' + $_.Substring(8) } |
    Set-Content -LiteralPath (Join-Path $tampered 'checksums.txt') -Encoding ascii
  Set-Served $tampered $V @($V)
  Refused 'does not match' ''

  Write-Host 'All install script tests passed.'
  # The last install was meant to fail. Don't let its exit code become this script's.
  $global:LASTEXITCODE = 0
} finally {
  Stop-Process -Id $server.Id -Force -ErrorAction SilentlyContinue
  if ($null -eq $savedPath) {
    Remove-ItemProperty -Path $envKey -Name 'Path' -ErrorAction SilentlyContinue
  } else {
    Set-ItemProperty -Path $envKey -Name 'Path' -Value $savedPath -Type ExpandString
  }
  Remove-Item -LiteralPath $T -Recurse -Force -ErrorAction SilentlyContinue
}
