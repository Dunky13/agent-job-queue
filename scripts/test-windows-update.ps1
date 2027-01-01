<#
.SYNOPSIS
  Acceptance for the Windows updater (WP13, ADR 0015): the real app updates itself from build N to build N+1 while a queue job runs.
.DESCRIPTION
  Everything is local and made here: a throwaway Ed25519 key and a throwaway TLS certificate for localhost (made by `queue-pages windows-acceptance`, which listens on the loopback
  only), two builds of the real app that trust that key and read that feed, and a feed signed the way a delivery signs it. The certificate is trusted for the length of the run
  and taken out again. Nothing is published and no real key or secret is read.
    1  build N is installed, its app is started, and a queue job (`agent-heavy run -- ping`) is started through its helpers
    2  the app's About and updates page is driven through UI Automation: Check for Updates…, then Install Update
    3  the app downloads, checks both signatures, asks Go's gate, starts the installer with /WaitForPid and quits
    4  the new build is installed, runs, and released the gate's drain; the job, its `agent-heavy run` caller and the daemon's job survived
  Every wait is on a condition with a deadline; nothing sleeps for a guessed time.
#>
param(
  [Parameter(Mandatory)][string]$Output
)
$ErrorActionPreference = 'Stop'
$here = $PSScriptRoot
$root = (Resolve-Path (Join-Path $here '..')).Path
New-Item -ItemType Directory -Force -Path $Output | Out-Null
$Output = (Resolve-Path $Output).Path
$state = Join-Path $Output 'state'
$logs = Join-Path $Output 'logs'
New-Item -ItemType Directory -Force -Path $state, $logs | Out-Null
$installDir = Join-Path $env:LOCALAPPDATA 'Programs\Agent Queue'
$heavy = Join-Path $installDir 'agent-heavy.exe'
$updatesFile = Join-Path $env:LOCALAPPDATA 'AgentQueue\app\updates.json'

# The queue the run starts is private to it, and so is whatever the app and the installer start from here.
$env:AGENT_HEAVY_STATE = Join-Path $state 'queue'
$env:AGENT_HEAVY_CONFIG = Join-Path $state 'config.yml'
$env:AGENT_HEAVY_LEGACY_SLOT = Join-Path $state 'slot'

function Assert-That($Condition, [string]$Message) { if (-not $Condition) { throw $Message } }

function Wait-Until([scriptblock]$Condition, [int]$Seconds, [string]$What) {
  $deadline = [DateTime]::UtcNow.AddSeconds($Seconds)
  while (-not (& $Condition)) {
    if ([DateTime]::UtcNow -gt $deadline) { throw "Timed out after $Seconds s waiting for $What." }
    Start-Sleep -Milliseconds 200 # polling a condition with a deadline, not waiting for a guessed time
  }
}

# The installer is renaming and copying the helpers while this is asked: a helper that is not there yet has no build, and is asked again.
function Build-Of([string]$Directory) { try { (& (Join-Path $Directory 'agent-heavy.exe') version --build 2>$null).Trim() } catch { '' } }

function Invoke-Setup([string]$Path, [string[]]$Arguments, [string]$Log, [int]$Seconds = 240) {
  $all = @('/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART', '/NoLaunch', "/LOG=$Log") + $Arguments
  $process = Start-Process -FilePath $Path -ArgumentList $all -PassThru -WindowStyle Hidden -WorkingDirectory $Output
  if (-not $process.WaitForExit($Seconds * 1000)) { Stop-Process -Id $process.Id -Force; throw "$Path did not finish in $Seconds s." }
  return $process.ExitCode
}

# The files of the queue's closed intake, which an update's gate writes and only its release removes.
function Drain-Files { @(Get-ChildItem -Path $state -Recurse -File -ErrorAction SilentlyContinue | Where-Object { $_.Name -in 'drain.json', 'update-drain.json' }) }

# A new job is accepted: while the queue is closed to new work `agent-heavy run` waits, so one that finishes proves the drain is really lifted, not only that its file is gone.
function Assert-Accepts([string]$What) {
  $probe = Start-Process -FilePath $heavy -ArgumentList @('run', '--on-drain', 'fail', '--', 'cmd.exe', '/c', 'exit', '0') -PassThru -WindowStyle Hidden
  if (-not $probe.WaitForExit(120 * 1000)) { Stop-Process -Id $probe.Id -Force; throw "A new job was not accepted $What." }
  Assert-That ($probe.ExitCode -eq 0) "A new job was refused $What (exit $($probe.ExitCode))."
}

function Installed-Processes { @(Get-CimInstance Win32_Process | Where-Object { $_.ExecutablePath -and $_.ExecutablePath -like "$installDir*" }) }

# --- The tools, the keys and the two builds. -----------------------------------------------------------------------------
$queuePages = Join-Path $Output 'queue-pages.exe'
Push-Location $root
try { & go build -p 2 -trimpath -o $queuePages ./cmd/queue-pages; if ($LASTEXITCODE -ne 0) { throw "go build exited with $LASTEXITCODE." } } finally { Pop-Location }
$keys = Join-Path $Output 'keys'
$public = (& $queuePages windows-acceptance keys --dir $keys | Select-Object -Last 1).Trim()
Assert-That ($public -match '^[A-Za-z0-9+/]{43}=$') "The helper printed '$public' for the public key."
$listener = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, 0)
$listener.Start(); $port = $listener.LocalEndpoint.Port; $listener.Stop()
$feed = "https://localhost:$port/appcast-windows.xml"
$version = '7.0.0'
$installers = @{}
foreach ($build in 11, 12) {
  $payload = Join-Path $Output "payload-$build"
  & (Join-Path $here 'build-windows-payload.ps1') -Output $payload -Build $build -Version $version -Published -UpdatePublicKey $public -UpdateFeedUrl $feed
  $dist = Join-Path $Output "dist-$build"
  $installers[$build] = (& (Join-Path $here 'build-windows-installer.ps1') -Payload $payload -Version $version -Output $dist | Select-Object -Last 1)
  Assert-That (Test-Path $installers[$build]) "No installer for build $build."
  Remove-Item -Recurse -Force $payload
}

# --- The local feed, over HTTPS with a certificate this run trusts. --------------------------------------------------------
$certificate = Join-Path $keys 'tls.crt'
& certutil.exe -addstore -f Root $certificate | Out-Host
Assert-That ($LASTEXITCODE -eq 0) 'The throwaway certificate could not be trusted.'
$thumbprint = ([System.Security.Cryptography.X509Certificates.X509Certificate2]::new($certificate)).Thumbprint
$server = $null
$app = $null
$client = $null
try {
  $server = Start-Process -FilePath $queuePages -ArgumentList @('windows-acceptance', 'serve', '--dir', $keys, '--installer', $installers[12], '--version', $version, '--build', '12', '--listen', "127.0.0.1:$port") -PassThru -WindowStyle Hidden `
    -RedirectStandardOutput (Join-Path $logs 'feed-server.log') -RedirectStandardError (Join-Path $logs 'feed-server.err')
  Wait-Until { try { (Invoke-WebRequest -UseBasicParsing -Uri $feed -TimeoutSec 5).StatusCode -eq 200 } catch { $false } } 60 'the local feed to answer over HTTPS'
  Write-Host "Serving build 12 at $feed"

  # --- 1. Build 11 is installed and running, with a queue job. ---------------------------------------------------------------
  Assert-That ((Invoke-Setup $installers[11] @() (Join-Path $logs 'install-11.log')) -eq 0) 'The install of build 11 failed.'
  Assert-That ((Build-Of $installDir) -eq '11') 'The installed build is not 11.'
  Remove-Item -ErrorAction SilentlyContinue $updatesFile
  Assert-That ((Drain-Files).Count -eq 0) 'The queue is closed to new jobs before the update starts.'
  $app = Start-Process -FilePath (Join-Path $installDir 'AgentQueue.exe') -ArgumentList @('--open-window', '--page', '"About and updates"') -PassThru
  Wait-Until { & $heavy status --json 2>$null | Out-Null; $LASTEXITCODE -eq 0 } 120 'the app to start the queue'
  $client = Start-Process -FilePath $heavy -ArgumentList @('run', '--', 'ping', '-n', '900', '127.0.0.1') -PassThru -WindowStyle Hidden
  Wait-Until { $status = & $heavy status --json 2>$null | ConvertFrom-Json -ErrorAction SilentlyContinue; $status -and @($status.jobs | Where-Object { $_.list -eq 'running' -and $_.kind -eq 'command' }).Count -ge 1 } 90 'the queue job to start'
  Wait-Until { Get-Process ping -ErrorAction SilentlyContinue } 60 'the queue job command'
  $ping = @(Get-Process ping)
  $oldApp = $app.Id

  # --- 2. The person's path: Check for Updates…, then Install Update. ----------------------------------------------------------
  $uia = Join-Path $here 'test-windows-update-uia.ps1'
  & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $uia -ProcessId $app.Id -Name 'Check for Updates*' -Invoke | Out-Host
  Assert-That ($LASTEXITCODE -eq 0) 'Check for Updates could not be pressed.'
  & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $uia -ProcessId $app.Id -Name 'Install Update * build 12*' -Invoke | Out-Host
  Assert-That ($LASTEXITCODE -eq 0) 'Install Update for build 12 was not offered, or could not be pressed.'
  Write-Host 'Install Update was pressed.'

  # --- 3 and 4. The app quits, the installer replaces the files, the new build runs and releases the drain. ---------------------
  try {
    Wait-Until { $app.HasExited } 240 'the old app to quit for the update'
  } catch {
    # What the page says, and what the helpers and the feed server saw, so the failure names its step.
    Write-Host '--- the About and updates page:'
    & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $uia -ProcessId $app.Id -Name '__nothing__' -Seconds 1 2>&1 | Out-Host
    Write-Host '--- gate and queue:'
    & $heavy status --json 2>&1 | Out-Host
    Get-Content -ErrorAction SilentlyContinue (Join-Path $logs 'feed-server.log'), (Join-Path $logs 'feed-server.err') | Out-Host
    if (Test-Path $updatesFile) { Get-Content $updatesFile | Out-Host }
    throw
  }
  Wait-Until { (Build-Of $installDir) -eq '12' } 240 'the installer to put build 12 in place'
  Wait-Until { @(Installed-Processes | Where-Object { $_.Name -eq 'AgentQueue.exe' -and $_.ProcessId -ne $oldApp }).Count -ge 1 } 240 'the new app to run'
  Wait-Until { (Test-Path $updatesFile) -and ((Get-Content -Raw $updatesFile | ConvertFrom-Json).pendingBuild -eq 0) } 240 'the new app to finish the update (it reads the marker once its helpers are up)'
  # The drain the gate began is given back by the new build's start, and the queue takes new jobs again: the marker above is written before that, so it proves nothing about it.
  Wait-Until { (Drain-Files).Count -eq 0 } 120 'the new build to release the drain the update began'
  Assert-Accepts 'after the update released its drain'
  Write-Host 'The new build runs, finished the update and released the drain.'
  Assert-That (-not $client.HasExited) 'The agent-heavy run of the job died with the update.'
  Assert-That (@($ping | Where-Object { -not $_.HasExited }).Count -ge 1) 'The queue job command died with the update.'
  $status = & $heavy status --json | ConvertFrom-Json
  Assert-That (@($status.jobs | Where-Object { $_.list -eq 'running' -and $_.kind -eq 'command' }).Count -ge 1) 'The new build does not see the running job.'
  # --- 5. An update whose app was quit, killed or crashed while it waited leaves a drain; the next start gives it back. ----------------------------------------
  # A gate with nobody behind it: it runs (as an update's does), reaches ready and is killed, as the app's end would kill it. Its drain is still there.
  $orphanOut = Join-Path $logs 'orphan-gate.out'
  $orphan = Start-Process -FilePath $heavy -ArgumentList @('update-gate', 'run', '--json', '--session', 'aaaabbbbccccdddd') -PassThru -WindowStyle Hidden -RedirectStandardOutput $orphanOut
  Wait-Until { (Test-Path $orphanOut) -and ((Get-Content -Raw $orphanOut) -match '"phase":"ready"') } 120 'an orphan gate to report ready'
  Stop-Process -Id $orphan.Id -Force
  Assert-That ((Drain-Files).Count -ge 1) 'A gate that was killed after ready left no drain, so the next start has nothing to release.'
  # The app ends and starts again (as the person would): the start alone must give the drain back, whatever the update marker says.
  $appAgain = @(Installed-Processes | Where-Object { $_.Name -eq 'AgentQueue.exe' })
  Assert-That ($appAgain.Count -ge 1) 'The new build is not running.'
  & (Join-Path $installDir 'AgentQueue.exe') --quit --wait-seconds 60 | Out-Host
  Wait-Until { @(Installed-Processes | Where-Object { $_.Name -eq 'AgentQueue.exe' }).Count -eq 0 } 120 'the new app to quit'
  Assert-That ((Drain-Files).Count -ge 1) 'Quitting the app released a drain that was not its own.'
  $app = Start-Process -FilePath (Join-Path $installDir 'AgentQueue.exe') -ArgumentList @('--background') -PassThru
  Wait-Until { (Drain-Files).Count -eq 0 } 180 'the start to release the drain an earlier update left'
  Assert-Accepts 'after a start released the drain of a killed gate'
  Write-Host 'A start released the drain of a gate that had been killed.'
  Write-Host "Job survived: $(@($ping | Where-Object { -not $_.HasExited }).Count) ping process(es) alive, build $(Build-Of $installDir) installed."
} finally {
  foreach ($process in @($app, $client)) { if ($process -and -not $process.HasExited) { Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue } }
  foreach ($p in @(Get-Process ping -ErrorAction SilentlyContinue)) { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue }
  foreach ($installed in Installed-Processes) { Stop-Process -Id $installed.ProcessId -Force -ErrorAction SilentlyContinue }
  if ($server -and -not $server.HasExited) { Stop-Process -Id $server.Id -Force }
  & certutil.exe -delstore Root $thumbprint | Out-Null
  if (Test-Path $logs) { Get-ChildItem -Path $env:TEMP -Filter 'Setup Log*' -ErrorAction SilentlyContinue | Copy-Item -Destination $logs -ErrorAction SilentlyContinue }
}
Write-Host 'The Windows update acceptance passed: build 11 updated itself to build 12 while a job ran.'
