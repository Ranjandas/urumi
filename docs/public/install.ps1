# Install or upgrade Urumi on Windows, in PowerShell 5.1 or later.
#
#   irm https://urumi.dev/install.ps1 | iex
#
# With options:
#
#   & ([scriptblock]::Create((irm https://urumi.dev/install.ps1))) -Version 0.4.0 -WithKind
#
# Options can also be set as environment variables before `irm ... | iex`: URUMI_VERSION,
# URUMI_INSTALL_DIR, URUMI_PREVIEW=1 and URUMI_WITH_KIND=1.
#
# Everything is in functions, and Install-Urumi runs on the last line, so a download that is cut
# off does nothing. Errors are thrown, never `exit`, which would close the window of `irm | iex`.
param(
  [string]$Version = $env:URUMI_VERSION,
  [string]$Prefix = $env:URUMI_INSTALL_DIR,
  [switch]$Preview,
  [switch]$WithKind,
  [switch]$NoModifyPath,
  [switch]$Help
)

function Install-Urumi {
  param(
    [string]$Version,
    [string]$Prefix,
    [switch]$Preview,
    [switch]$WithKind,
    [switch]$NoModifyPath,
    [switch]$Help
  )
  $ErrorActionPreference = 'Stop'
  # The progress bar makes Invoke-WebRequest many times slower in Windows PowerShell.
  $ProgressPreference = 'SilentlyContinue'
  Set-StrictMode -Version 2

  $Repo = 'https://github.com/Ranjandas/urumi'
  $Api = 'https://api.github.com/repos/Ranjandas/urumi/releases'
  # Only for tests and mirrors: where the releases page is. The API is not used then.
  $Releases = if ($env:URUMI_RELEASES_URL) { $env:URUMI_RELEASES_URL.TrimEnd('/') } else { "$Repo/releases" }

  if ($Help) {
    Write-Host @'
Install or upgrade Urumi.

Options:
  -Version <version>  Install this version instead of the latest, such as 1.0.0
  -Preview            Install the newest release, even if it is a preview.
                      Until there is a stable release, the script does this anyway.
  -Prefix <folder>    Put the program in this folder
                      (default: %LOCALAPPDATA%\Programs\Urumi)
  -WithKind           Also install the driver plugin for kind (Kubernetes) labs
  -NoModifyPath       Don't add the folder to your PATH
  -Help               Show this help
'@
    return
  }
  if ($env:URUMI_PREVIEW -eq '1') { $Preview = [switch]$true }
  if ($env:URUMI_WITH_KIND -eq '1') { $WithKind = [switch]$true }

  # $IsWindows only exists in PowerShell 6 and later; Windows PowerShell 5.1 runs only on Windows.
  if ((Test-Path variable:IsWindows) -and -not $IsWindows) {
    throw 'This script is for Windows. On Linux or macOS, run: curl -fsSL https://urumi.dev/install.sh | sh'
  }

  # Windows PowerShell 5.1 may not offer TLS 1.2 unless asked.
  try {
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
  } catch { }

  $arch = Get-UrumiArch
  if ($WithKind -and $arch -ne 'amd64') {
    throw "There is no kind plugin for Windows on $arch yet. Run the script without -WithKind."
  }

  if (-not $Prefix) {
    if (-not $env:LOCALAPPDATA) { throw 'LOCALAPPDATA is not set. Choose a folder with -Prefix.' }
    $Prefix = Join-Path $env:LOCALAPPDATA 'Programs\Urumi'
  }

  $tmp = Join-Path ([IO.Path]::GetTempPath()) ("urumi-install-" + [IO.Path]::GetRandomFileName())
  New-Item -ItemType Directory -Path $tmp | Out-Null
  try {
    if (-not $Version -and -not $Preview) {
      $Version = Get-UrumiLatestVersion -Releases $Releases -Api $Api -Tmp $tmp
      # Until 1.0 every release is a preview, so there is no latest release to find.
      if (-not $Version) { $Preview = [switch]$true }
    }
    if (-not $Version) {
      $Version = Get-UrumiNewestVersion -Releases $Releases -Api $Api -Tmp $tmp
      if (-not $Version) { throw "Could not find the newest version. Choose one with -Version, from $Repo/releases" }
    }
    $Version = $Version -replace '^v', ''
    if ($Version -notmatch '^[0-9A-Za-z.+-]+$') { throw "Not a version: $Version" }

    try {
      New-Item -ItemType Directory -Force -Path $Prefix | Out-Null
    } catch {
      throw "Cannot write to $Prefix. Choose another folder with -Prefix."
    }
    $Prefix = (Resolve-Path -LiteralPath $Prefix).ProviderPath

    $exe = Join-Path $Prefix 'urumi.exe'
    $old = Get-UrumiVersionOf $exe
    if ($old) {
      Write-Host "Urumi $old -> $Version (windows/$arch) in $Prefix"
    } else {
      Write-Host "Installing Urumi $Version (windows/$arch) in $Prefix"
    }
    if ($Version -match '^0\.|-') {
      Write-Host "This is a preview: the scenario format may still change. Release notes: $Repo/releases/tag/v$Version"
    }

    $base = "$Releases/download/v$Version"
    $sums = Join-Path $tmp 'checksums.txt'
    try {
      Save-UrumiFile "$base/checksums.txt" $sums
    } catch {
      throw "Could not download the checksums for version $Version. Check that it exists: $Repo/releases"
    }

    # Verify and unpack everything before changing anything.
    $files = @(Get-UrumiArchive -Name 'urumi' -Version $Version -Arch $arch -Base $base -Sums $sums -Tmp $tmp -Want @('urumi.exe', 'wxc-exec.exe'))
    if ($WithKind) {
      $files += Get-UrumiArchive -Name 'urumi-driver-kind' -Version $Version -Arch $arch -Base $base -Sums $sums -Tmp $tmp -Want @('urumi-driver-kind.exe')
    }
    foreach ($file in $files) { Set-UrumiFile -Source $file -Dir $Prefix }

    Write-Host ''
    & $exe version
    if ($LASTEXITCODE -ne 0) { throw "Installed $exe, but it does not run on this computer." }
    Write-Host ''

    if (-not $WithKind -and (Test-Path -LiteralPath (Join-Path $Prefix 'urumi-driver-kind.exe'))) {
      Write-Warning "The kind plugin in $Prefix was not changed. Add -WithKind to upgrade it too."
    }
    Update-UrumiPath -Dir $Prefix -NoModifyPath:$NoModifyPath
    Show-UrumiSandboxNotes
    Write-Host 'Done. Start Urumi with: urumi ui'
  } finally {
    Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
  }
}

function Get-UrumiArch {
  $name = $null
  try {
    $name = [Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
  } catch { }
  if (-not $name) {
    # An x64 PowerShell on ARM64 Windows sees AMD64 here, and ARM64 in PROCESSOR_ARCHITEW6432.
    $name = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
  }
  switch -Regex ($name) {
    '^(X64|AMD64)$' { return 'amd64' }
    '^ARM64$' { return 'arm64' }
    default { throw "There is no build for $name. Urumi supports x86-64 and ARM64." }
  }
}

function Save-UrumiFile([string]$Url, [string]$Path) {
  Invoke-WebRequest -Uri $Url -OutFile $Path -UseBasicParsing
}

# Prints the latest stable version, or nothing. The redirect is not rate limited, so the API is
# only a fallback.
function Get-UrumiLatestVersion([string]$Releases, [string]$Api, [string]$Tmp) {
  try {
    $request = [Net.HttpWebRequest]::Create("$Releases/latest")
    $request.Method = 'HEAD'
    $request.AllowAutoRedirect = $false
    $response = $request.GetResponse()
    try {
      $location = $response.Headers['Location']
    } finally {
      $response.Close()
    }
    if ($location -match '/releases/tag/v([^/?#]+)$') { return $Matches[1] }
  } catch { }
  if ($env:URUMI_RELEASES_URL) { return $null }
  try {
    $latest = Invoke-RestMethod -Uri "$Api/latest" -UseBasicParsing
    return ($latest.tag_name -replace '^v', '')
  } catch {
    return $null
  }
}

# Prints the highest version that has files, previews included. GitHub's latest release skips
# previews, so this reads the releases feed, which is not rate limited, and then the API. The feed
# also lists tags without a release: one that is still being tested, or that was withdrawn.
function Get-UrumiNewestVersion([string]$Releases, [string]$Api, [string]$Tmp) {
  $tags = @()
  try {
    $feed = Join-Path $Tmp 'releases.atom'
    Save-UrumiFile "$Releases.atom" $feed
    $tags = @([regex]::Matches((Get-Content -LiteralPath $feed -Raw), '/releases/tag/v([^"<]+)') | ForEach-Object { $_.Groups[1].Value })
  } catch { }
  if ($tags.Count -eq 0 -and -not $env:URUMI_RELEASES_URL) {
    try {
      $tags = @(Invoke-RestMethod -Uri "$Api`?per_page=50" -UseBasicParsing | ForEach-Object { $_.tag_name -replace '^v', '' })
    } catch { }
  }
  foreach ($version in @(Get-UrumiSorted $tags | Select-Object -First 10)) {
    try {
      Save-UrumiFile "$Releases/download/v$version/checksums.txt" (Join-Path $Tmp 'found.txt')
      return $version
    } catch { }
  }
  return $null
}

# Sorts by major, minor and patch, the highest first, and puts 1.0.0-rc.1 after 1.0.0.
function Get-UrumiSorted([string[]]$Tags) {
  $parsed = foreach ($tag in $Tags) {
    if ($tag -match '^(\d+)\.(\d+)\.(\d+)(-[^+]*)?(\+.*)?$') {
      $pre = if ($Matches[4]) { $Matches[4] } else { '' }
      [pscustomobject]@{
        Tag = $tag
        Core = [version]::new([int]$Matches[1], [int]$Matches[2], [int]$Matches[3])
        Stable = ($pre -eq '')
        Pre = $pre
      }
    }
  }
  $parsed | Sort-Object -Property Core, Stable, Pre -Descending | ForEach-Object { $_.Tag }
}

# Prints the version of the urumi.exe at $Path, or nothing.
function Get-UrumiVersionOf([string]$Path) {
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return $null }
  try {
    foreach ($line in @(& $Path version 2>$null)) {
      if ("$line" -match '^Urumi:\s*v?(\S+)') { return $Matches[1] }
    }
  } catch { }
  return $null
}

# Downloads, verifies and unpacks one archive, and returns the paths of the files in $Want.
function Get-UrumiArchive([string]$Name, [string]$Version, [string]$Arch, [string]$Base, [string]$Sums, [string]$Tmp, [string[]]$Want) {
  $archive = "${Name}_${Version}_windows_${Arch}.zip"
  $path = Join-Path $Tmp $archive
  Write-Host "Downloading $archive"
  try {
    Save-UrumiFile "$Base/$archive" $path
  } catch {
    throw "Could not download $archive. Check that version $Version has a Windows build: https://github.com/Ranjandas/urumi/releases"
  }
  $expected = $null
  foreach ($line in Get-Content -LiteralPath $Sums) {
    $parts = $line -split '\s+', 2
    if ($parts.Count -eq 2 -and ($parts[1] -eq $archive -or $parts[1] -eq "*$archive")) {
      $expected = $parts[0].ToLowerInvariant()
      break
    }
  }
  if (-not $expected) { throw "checksums.txt has no entry for $archive. Nothing was installed." }
  $got = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant()
  if ($got -ne $expected) {
    throw "The checksum of $archive does not match. Nothing was installed.`n  expected $expected`n  got      $got"
  }
  $dir = Join-Path $Tmp $Name
  Expand-Archive -LiteralPath $path -DestinationPath $dir -Force
  foreach ($file in $Want) {
    $unpacked = Join-Path $dir $file
    if (-not (Test-Path -LiteralPath $unpacked -PathType Leaf)) { throw "$archive has no $file. Nothing was installed." }
    $unpacked
  }
}

# Puts one file in $Dir. Windows can't overwrite a program that is running, but it can rename
# it, so the old copy is moved aside first and deleted when it is no longer running.
function Set-UrumiFile([string]$Source, [string]$Dir) {
  $name = Split-Path -Leaf $Source
  $target = Join-Path $Dir $name
  $staged = Join-Path $Dir ".$name.new"
  $aside = Join-Path $Dir ".$name.old"
  Remove-Item -LiteralPath $aside -Force -ErrorAction SilentlyContinue
  Copy-Item -LiteralPath $Source -Destination $staged -Force
  try {
    if (Test-Path -LiteralPath $target) {
      if (Test-Path -LiteralPath $aside) {
        throw "$aside is still in use. Close Urumi and run the script again."
      }
      Move-Item -LiteralPath $target -Destination $aside
    }
    Move-Item -LiteralPath $staged -Destination $target
  } catch {
    Remove-Item -LiteralPath $staged -Force -ErrorAction SilentlyContinue
    throw "Could not write $target`: $($_.Exception.Message)"
  }
  Remove-Item -LiteralPath $aside -Force -ErrorAction SilentlyContinue
}

function Update-UrumiPath([string]$Dir, [switch]$NoModifyPath) {
  # Read and write the registry, not [Environment]::SetEnvironmentVariable, which expands entries
  # such as %USERPROFILE%\bin and stores the value as a plain string.
  $key = Get-Item -Path 'HKCU:\Environment'
  $userPath = $key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
  $entries = @()
  if ($userPath) { $entries = @($userPath -split ';' | Where-Object { $_ }) }
  $onUserPath = @($entries | Where-Object { $_.TrimEnd('\') -ieq $Dir.TrimEnd('\') }).Count -gt 0
  if (-not $onUserPath) {
    if ($NoModifyPath) {
      Write-Warning "$Dir is not on your PATH. Add it in Settings > System > About > Advanced system settings > Environment Variables."
      return
    }
    Set-ItemProperty -Path 'HKCU:\Environment' -Name 'Path' -Value ((@($entries) + $Dir) -join ';') -Type ExpandString
    # Removing a variable that isn't there tells open programs, such as Explorer, that the
    # environment changed, so windows opened from now on see the new PATH.
    [Environment]::SetEnvironmentVariable('URUMI_INSTALL_REFRESH', $null, 'User')
    Write-Host "Added $Dir to your PATH. Windows you open from now on find urumi."
  }
  if (@($env:Path -split ';' | Where-Object { $_.TrimEnd('\') -ieq $Dir.TrimEnd('\') }).Count -eq 0) {
    $env:Path = "$env:Path;$Dir"
  }
  $found = Get-Command urumi -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
  if ($found -and $found.Source -ne (Join-Path $Dir 'urumi.exe')) {
    Write-Warning "Typing urumi runs $($found.Source), not the copy in $Dir."
  }
}

# Labs run in Microsoft's MXC sandbox, which needs a recent Windows 11 and Git for Windows' sh.
function Show-UrumiSandboxNotes {
  try {
    $key = Get-ItemProperty -Path 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion'
    $build = [int]$key.CurrentBuildNumber
    $ubr = [int]$key.UBR
    if ($build -lt 26100 -or (($build -eq 26100 -or $build -eq 26200) -and $ubr -lt 9550)) {
      Write-Warning "Urumi's sandbox needs Windows 11 24H2 or later with the September 2026 update (build 26100.9550). This is build $build.$ubr, so labs that run commands on this computer won't start. Labs that only use Docker still work."
    }
  } catch { }
  if (-not (Get-Command sh -ErrorAction SilentlyContinue)) {
    Write-Warning 'Scenario scripts need sh, which comes with Git for Windows 2.98 or later: https://gitforwindows.org'
  }
}

Install-Urumi -Version $Version -Prefix $Prefix -Preview:$Preview -WithKind:$WithKind -NoModifyPath:$NoModifyPath -Help:$Help
