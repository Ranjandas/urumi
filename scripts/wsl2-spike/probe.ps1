# Spike for #89: can Urumi run labs in its own WSL2 distro on Windows?
# Prints "RESULT <key>: <value>" lines. Each section carries on when an earlier one fails.
$ErrorActionPreference = 'Continue'
$env:WSL_UTF8 = '1'
$Distro = 'urumi-spike'
$Root = 'C:\urumi-spike'
function Result($k, $v) { Write-Host "RESULT ${k}: $v" }
function In([string]$cmd, [string]$user = 'root') { wsl.exe -d $Distro -u $user -- sh -c $cmd 2>&1 }
function Section($t) { Write-Host "`n===== $t =====" }

Section 'Host'
Result 'os' ((Get-CimInstance Win32_OperatingSystem).Caption + ' ' + [Environment]::OSVersion.Version)
Result 'arch' $env:PROCESSOR_ARCHITECTURE
$cs = Get-CimInstance Win32_ComputerSystem
Result 'hypervisorPresent' $cs.HypervisorPresent
$feat = Get-WindowsOptionalFeature -Online -FeatureName Microsoft-Windows-Subsystem-Linux, VirtualMachinePlatform -ErrorAction SilentlyContinue
foreach ($f in $feat) { Result "feature.$($f.FeatureName)" $f.State }
wsl.exe --version 2>&1 | ForEach-Object { Write-Host "  $_" }
wsl.exe --status 2>&1 | ForEach-Object { Write-Host "  $_" }

Section 'Install WSL if missing'
$v = wsl.exe --version 2>&1 | Out-String
if ($LASTEXITCODE -ne 0) {
  # The inbox wsl.exe is only a stub. Try the WSL package from GitHub, and turn on the
  # Virtual Machine Platform without restarting, to see whether a hosted runner can use it.
  $t = Measure-Command {
    dism.exe /online /enable-feature /featurename:VirtualMachinePlatform /all /norestart 2>&1 | Select-Object -Last 3 | ForEach-Object { Write-Host "  $_" }
    Result 'vmpExit' $LASTEXITCODE
    $arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'x64' }
    $rel = Invoke-RestMethod 'https://api.github.com/repos/microsoft/WSL/releases/latest'
    $msi = $rel.assets | Where-Object { $_.name -like "*.$arch.msi" } | Select-Object -First 1
    Result 'wslMsi' $msi.name
    Invoke-WebRequest $msi.browser_download_url -OutFile "$env:RUNNER_TEMP\wsl.msi" -UseBasicParsing
    $p = Start-Process msiexec.exe -ArgumentList '/i', "$env:RUNNER_TEMP\wsl.msi", '/qn', '/norestart' -Wait -PassThru
    Result 'msiExit' $p.ExitCode
  }
  Result 'installSeconds' ([int]$t.TotalSeconds)
  wsl.exe --version 2>&1 | ForEach-Object { Write-Host "  $_" }
}
wsl.exe --update 2>&1 | ForEach-Object { Write-Host "  $_" }
wsl.exe --set-default-version 2 2>&1 | ForEach-Object { Write-Host "  $_" }

Section 'Import an Alpine root file system'
$a = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'aarch64' } else { 'x86_64' }
$base = "https://dl-cdn.alpinelinux.org/alpine/latest-stable/releases/$a"
function Get-Text($u) { $c = (Invoke-WebRequest $u -UseBasicParsing).Content; if ($c -is [byte[]]) { [Text.Encoding]::UTF8.GetString($c) } else { $c } }
$yaml = Get-Text "$base/latest-releases.yaml"
$file = ([regex]::Matches($yaml, 'alpine-minirootfs-[0-9.]+-' + $a + '\.tar\.gz') | Select-Object -First 1).Value
Result 'rootfs' $file
New-Item -ItemType Directory -Force $Root | Out-Null
Invoke-WebRequest "$base/$file" -OutFile "$Root\rootfs.tar.gz" -UseBasicParsing
$want = ((Get-Text "$base/$file.sha256") -split '\s+')[0]
$got = (Get-FileHash "$Root\rootfs.tar.gz" -Algorithm SHA256).Hash.ToLower()
Result 'rootfsSha256Ok' ($want -eq $got)
$t = Measure-Command { wsl.exe --import $Distro "$Root\disk" "$Root\rootfs.tar.gz" --version 2 2>&1 | ForEach-Object { Write-Host "  $_" } }
Result 'importExit' $LASTEXITCODE
Result 'importSeconds' ([math]::Round($t.TotalSeconds, 1))
wsl.exe -l -v 2>&1 | ForEach-Object { Write-Host "  $_" }

Section 'Kernel'
Result 'uname' (In 'uname -r')
Result 'lsm' (In 'cat /sys/kernel/security/lsm 2>/dev/null || echo none')
Result 'seccomp' (In 'grep Seccomp: /proc/self/status | tr -s "\t " " "')
Result 'landlockConfig' (In 'zcat /proc/config.gz 2>/dev/null | grep -E "CONFIG_SECURITY_LANDLOCK|CONFIG_LSM=" | tr "\n" " " || echo no-config')

Section 'Default distro: what it can reach'
Result 'default.mntC' (In 'ls /mnt/c 2>&1 | head -3 | tr "\n" " "')
Result 'default.mounts' (In 'mount | grep -E "9p|drvfs|virtiofs" | cut -d" " -f1-5 | tr "\n" ";"')
Result 'default.binfmt' (In 'ls /proc/sys/fs/binfmt_misc/ 2>&1 | tr "\n" " "')
Result 'default.runCmd' (In '/mnt/c/Windows/System32/cmd.exe /c echo reached-windows 2>&1 | tr -d "\r"')

Section 'Locked-down distro'
In 'adduser -D -u 1000 lab' | Out-Null
In 'apk add --no-cache busybox-extras util-linux >/dev/null 2>&1; echo apk=$?'
In @'
cat > /etc/wsl.conf <<'EOF'
[automount]
enabled = false
mountFsTab = false
[interop]
enabled = false
appendWindowsPath = false
[user]
default = lab
EOF
'@ | Out-Null
wsl.exe --terminate $Distro | Out-Null
Start-Sleep 2
Result 'locked.mntC' (In 'ls /mnt/c 2>&1 | head -3 | tr "\n" " "')
Result 'locked.mounts' (In 'mount | grep -E "9p|drvfs|virtiofs" | cut -d" " -f1-5 | tr "\n" ";"')
Result 'locked.mntWsl' (In 'ls -la /mnt/wsl 2>&1 | tr "\n" ";"')
Result 'locked.binfmt' (In 'ls /proc/sys/fs/binfmt_misc/ 2>&1 | tr "\n" " "')
Result 'locked.interopSockets' (In 'ls /run/WSL 2>&1 | tr "\n" " "; echo WSL_INTEROP=$WSL_INTEROP')
Result 'locked.path' (In 'echo $PATH')
foreach ($u in 'root', 'lab') {
  Result "locked.$u.mountDrvfs" (In 'mkdir -p /tmp/x && mount -t drvfs C: /tmp/x 2>&1 && ls /tmp/x | head -3 | tr "\n" " "; echo exit=$?' $u)
  Result "locked.$u.mount9p" (In 'mkdir -p /tmp/y && mount -t 9p -o trans=virtio drvfs /tmp/y 2>&1; echo exit=$?' $u)
  Result "locked.$u.reRegisterInterop" (In 'echo ":WSLInterop:M::MZ::/init:PF" > /proc/sys/fs/binfmt_misc/register 2>&1; echo exit=$?' $u)
  Result "locked.$u.wslinfoOrInit" (In 'ls -la /init /usr/bin/wslinfo 2>&1 | tr "\n" ";"' $u)
}
$gw = (In "ip route | awk '/default/ {print \$3}'").Trim()
Result 'locked.hostGateway' $gw
foreach ($p in 445, 135, 3389, 5985) {
  Result "locked.lab.reachHost$p" (In "nc -z -w 2 $gw $p && echo open || echo closed" 'lab')
}
Write-Host 'Windows side: \\wsl$ shows the distro to the person, which is expected.'
Result 'windows.seesDistro' (Test-Path "\\wsl$\$Distro\etc\wsl.conf")

Section 'Networking (NAT)'
function Test-Net($mode) {
  $keep = Start-Process wsl.exe -ArgumentList '-d', $Distro, '-u', 'root', '--', 'sleep', '300' -PassThru -WindowStyle Hidden
  Start-Sleep 3
  In 'mkdir -p /srv && echo hello-from-wsl > /srv/index.html' | Out-Null
  wsl.exe -d $Distro -u lab -- sh -c 'nohup busybox httpd -f -p 127.0.0.1:18080 -h /srv >/dev/null 2>&1 &' | Out-Null
  wsl.exe -d $Distro -u lab -- sh -c 'nohup busybox httpd -f -p 0.0.0.0:18081 -h /srv >/dev/null 2>&1 &' | Out-Null
  Start-Sleep 3
  Result "$mode.insideLoopback" (In 'wget -qO- http://127.0.0.1:18080/ 2>&1')
  foreach ($port in 18080, 18081) {
    try { $r = (Invoke-WebRequest "http://127.0.0.1:$port/" -UseBasicParsing -TimeoutSec 5).Content.Trim() } catch { $r = "error: $($_.Exception.Message)" }
    Result "$mode.windowsReaches$port" $r
  }
  $winPort = 18090
  $listener = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, $winPort)
  $listener.Start()
  Result "$mode.distroReachesWindowsLoopback" (In "nc -z -w 2 127.0.0.1 $winPort && echo open || echo closed" 'lab')
  $listener.Stop()
  Stop-Process $keep -ErrorAction SilentlyContinue
  wsl.exe --terminate $Distro | Out-Null
}
Test-Net 'nat'

Section 'Networking (mirrored)'
"[wsl2]`nnetworkingMode=mirrored`n" | Set-Content "$env:USERPROFILE\.wslconfig" -Encoding ascii
wsl.exe --shutdown | Out-Null
Start-Sleep 3
Result 'mirrored.mode' (wsl.exe -d $Distro -u root -- sh -c 'ip -o addr | grep -v " lo " | head -2' 2>&1 | Out-String).Trim()
Test-Net 'mirrored'
Remove-Item "$env:USERPROFILE\.wslconfig"
wsl.exe --shutdown | Out-Null

Section 'Start times'
$t = Measure-Command { wsl.exe -d $Distro -u lab -- true }
Result 'coldVmStartMs' ([int]$t.TotalMilliseconds)
wsl.exe --terminate $Distro | Out-Null
$t = Measure-Command { wsl.exe -d $Distro -u lab -- true }
Result 'coldDistroStartMs' ([int]$t.TotalMilliseconds)
$t = Measure-Command { wsl.exe -d $Distro -u lab -- true }
Result 'warmStartMs' ([int]$t.TotalMilliseconds)

Section 'Reliability: sh starts'
$keep = Start-Process wsl.exe -ArgumentList '-d', $Distro, '-u', 'root', '--', 'sleep', '900' -PassThru -WindowStyle Hidden
Start-Sleep 2
Result 'inside.sh5000' (In 'start=$(date +%s); f=0; i=0; while [ $i -lt 5000 ]; do sh -c true || f=$((f+1)); i=$((i+1)); done; echo "failures=$f seconds=$(( $(date +%s) - start ))"' 'lab')
$fail = 0
$t = Measure-Command { for ($i = 0; $i -lt 300; $i++) { wsl.exe -d $Distro -u lab -- true; if ($LASTEXITCODE -ne 0) { $fail++ } } }
Result 'fromWindows.wsl300' "failures=$fail avgMs=$([int]($t.TotalMilliseconds / 300))"
Stop-Process $keep -ErrorAction SilentlyContinue

Section 'Clean up'
wsl.exe --unregister $Distro 2>&1 | ForEach-Object { Write-Host "  $_" }
Result 'unregisterExit' $LASTEXITCODE
