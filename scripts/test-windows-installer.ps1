<#
.SYNOPSIS
  Acceptance for the per-user installer (WP12, ADR 0015) on a Windows runner.
.DESCRIPTION
  Builds an older installer (1.0.0, build 1), a newer one (2.0.0, build 2) and one with the real app (3.0.0, build 3),
  then runs the cases the spec lists, each against the installed files:
    standard user    install, update and uninstall as a local account that is not an administrator
    running job      an update over a running `agent-heavy run` leaves it running and the new file at the same path;
                     the real app removes the renamed images at its next launch; uninstall leaves none
    scanner          a program holding an executable without FILE_SHARE_DELETE aborts the install, names restored
    aborted update   a failure after the renames leaves a working agent-heavy.exe
    waits            an update waits for the app's process id, and gives up without changes when it does not exit
  Every wait is on a condition with a deadline; nothing sleeps for a guessed time.
#>
param(
  [Parameter(Mandatory)][string]$Output
)
$ErrorActionPreference = 'Stop'
$here = $PSScriptRoot
New-Item -ItemType Directory -Force -Path $Output | Out-Null
$Output = (Resolve-Path $Output).Path
$state = Join-Path $Output 'state'
$logs = Join-Path $Output 'logs'
New-Item -ItemType Directory -Force -Path $state, $logs | Out-Null
$installDir = Join-Path $env:LOCALAPPDATA 'Programs\Agent Queue'
$heavy = Join-Path $installDir 'agent-heavy.exe'

# The queue the cases start is private to this run.
$env:AGENT_HEAVY_STATE = Join-Path $state 'queue'
$env:AGENT_HEAVY_CONFIG = Join-Path $state 'config.yml'
$env:AGENT_HEAVY_LEGACY_SLOT = Join-Path $state 'slot'

function Assert-That($Condition, [string]$Message) { if (-not $Condition) { throw $Message } }

function Wait-Until([scriptblock]$Condition, [int]$Seconds, [string]$What) {
  $deadline = [DateTime]::UtcNow.AddSeconds($Seconds)
  while (-not (& $Condition)) {
    if ([DateTime]::UtcNow -gt $deadline) { throw "Timed out after $Seconds s waiting for $What." }
    Start-Sleep -Milliseconds 100 # polling a condition with a deadline, not waiting for a guessed time
  }
}

function Build-Of([string]$Directory) { (& (Join-Path $Directory 'agent-heavy.exe') version --build).Trim() }
function Old-Images([string]$Directory) { @(Get-ChildItem -Path $Directory -Filter '*.old-*.exe' -ErrorAction SilentlyContinue) }

# Runs an installer or uninstaller to its end and returns its exit code. A run that does not end is killed and fails the case.
# $Account runs it as that local user through a scheduled task, the way a service would: Start-Process -Credential gives a
# program no usable window station, and the installer exits before it logs anything.
function Invoke-Setup([string]$Path, [string[]]$Arguments, [string]$Log, [hashtable]$Account, [int]$Seconds = 120) {
  $all = @('/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART', '/NoLaunch', "/LOG=$Log") + $Arguments
  if ($Account) {
    $task = 'aq-' + [guid]::NewGuid().ToString('N')
    $action = New-ScheduledTaskAction -Execute $Path -Argument ($all -join ' ') -WorkingDirectory (Split-Path -Parent $Path)
    Register-ScheduledTask -TaskName $task -Action $action -User "$env:COMPUTERNAME\$($Account.Name)" -Password $Account.Password -RunLevel Limited | Out-Null
    try {
      $before = (Get-ScheduledTaskInfo -TaskName $task).LastRunTime
      Start-ScheduledTask -TaskName $task
      try {
        Wait-Until { $info = Get-ScheduledTaskInfo -TaskName $task; (Get-ScheduledTask -TaskName $task).State -eq 'Ready' -and $info.LastRunTime -ne $before -and $info.LastRunTime -gt [DateTime]'2000-01-01' } $Seconds "$Path to finish as $($Account.Name)"
      } catch {
        $info = Get-ScheduledTaskInfo -TaskName $task
        Write-Host "task state $((Get-ScheduledTask -TaskName $task).State), last run $($info.LastRunTime) (before: $before), result $($info.LastTaskResult)"
        Write-Host "setup processes: $((Get-Process -ErrorAction SilentlyContinue | Where-Object { $_.Path -like 'C:\aq-install-test*' } | ForEach-Object { "$($_.Id) $($_.Path)" }) -join '; ')"
        Show-Log $Log
        throw
      }
      return (Get-ScheduledTaskInfo -TaskName $task).LastTaskResult
    } finally {
      Unregister-ScheduledTask -TaskName $task -Confirm:$false -ErrorAction SilentlyContinue
    }
  }
  $process = Start-Process -FilePath $Path -ArgumentList $all -PassThru -WindowStyle Hidden -WorkingDirectory $Output
  if (-not $process.WaitForExit($Seconds * 1000)) {
    Stop-Process -Id $process.Id -Force
    throw "$Path did not finish in $Seconds s. Log: $(Get-Content -Raw $Log -ErrorAction SilentlyContinue)"
  }
  return $process.ExitCode
}

function Show-Log([string]$Log) { if (Test-Path $Log) { Write-Host "--- $Log"; Get-Content $Log | Select-Object -Last 40 | ForEach-Object { Write-Host $_ } } }

function Uninstall([string]$Directory, [string]$Log, [hashtable]$Credential) {
  $remover = Join-Path $Directory 'unins000.exe'
  Assert-That (Test-Path $remover) "There is no uninstaller in $Directory."
  $code = Invoke-Setup $remover @() $Log $Credential
  Assert-That ($code -eq 0) "The uninstaller exited with $code."
  Wait-Until { -not (Test-Path (Join-Path $Directory 'unins000.exe')) } 60 'the uninstaller to remove itself'
  Assert-That ((Old-Images $Directory).Count -eq 0) "Uninstall left renamed images: $((Old-Images $Directory).Name -join ', ')"
}

# --- Build the three installers. -------------------------------------------------------------------------------------
$installers = @{}
foreach ($case in @(@{ Version = '1.0.0'; Build = 1; Stub = $true }, @{ Version = '2.0.0'; Build = 2; Stub = $true }, @{ Version = '3.0.0'; Build = 3; Stub = $false })) {
  $payload = Join-Path $Output "payload-$($case.Build)"
  & (Join-Path $here 'build-windows-payload.ps1') -Output $payload -Build $case.Build -StubApp:$case.Stub
  $lines = & (Join-Path $here 'build-windows-installer.ps1') -Payload $payload -Version $case.Version -Output $Output
  $installers[$case.Build] = ($lines | Select-Object -Last 1)
  Assert-That (Test-Path $installers[$case.Build]) "No installer for build $($case.Build)."
  Remove-Item -Recurse -Force $payload
}
Write-Host "Installers: $($installers.Values -join ', ')"

# --- 1. A standard user installs, updates and uninstalls. -------------------------------------------------------------
Write-Host '=== standard user'
$accountName = 'aqinstall'
$password = [guid]::NewGuid().ToString('N') + 'aA1!'
$secret = ConvertTo-SecureString $password -AsPlainText -Force
if (Get-LocalUser -Name $accountName -ErrorAction SilentlyContinue) { Remove-LocalUser -Name $accountName }
New-LocalUser -Name $accountName -Password $secret -AccountNeverExpires -PasswordNeverExpires | Out-Null
Add-LocalGroupMember -Group 'Users' -Member $accountName -ErrorAction SilentlyContinue
Assert-That (-not (Get-LocalGroupMember -Group 'Administrators' | Where-Object { $_.Name -like "*\$accountName" })) 'The test account is an administrator.'
$credential = @{ Name = $accountName; Password = $password }
# The account must be able to reach the installers and write its logs, and the runner's work directory may not allow that.
$shared = 'C:\aq-install-test'
New-Item -ItemType Directory -Force -Path $shared | Out-Null
& icacls $shared /grant "${accountName}:(OI)(CI)M" /Q | Out-Null
$standardSetups = @{}
foreach ($build in 1, 2) {
  $standardSetups[$build] = Join-Path $shared (Split-Path -Leaf $installers[$build])
  Copy-Item $installers[$build] $standardSetups[$build]
}
$standardLogs = $shared
$userDir = $null
try {
  $code = Invoke-Setup $standardSetups[1] @() (Join-Path $standardLogs 'standard-1.log') $credential
  Show-Log (Join-Path $standardLogs 'standard-1.log')
  if ($code -ne 0) {
    Write-Host "Files beside the installer: $((Get-ChildItem $shared | ForEach-Object Name) -join ', ')"
    Get-WinEvent -FilterHashtable @{ LogName = 'Application'; Level = 1, 2, 3 } -MaxEvents 8 -ErrorAction SilentlyContinue | ForEach-Object { Write-Host "event: $($_.ProviderName): $($_.Message)" }
  }
  Assert-That ($code -eq 0) "The install as a standard user exited with $code."
  $userDir = "C:\Users\$accountName\AppData\Local\Programs\Agent Queue"
  Assert-That (Test-Path (Join-Path $userDir 'agent-heavy.exe')) "Nothing was installed under $userDir."
  Assert-That ((Build-Of $userDir) -eq '1') 'The installed build is not 1.'
  $code = Invoke-Setup $standardSetups[2] @() (Join-Path $standardLogs 'standard-2.log') $credential
  Assert-That ($code -eq 0) "The update as a standard user exited with $code."
  Assert-That ((Build-Of $userDir) -eq '2') 'The updated build is not 2.'
  Assert-That ((Old-Images $userDir).Count -eq 2) "The update left $((Old-Images $userDir).Count) renamed images, expected 2."
  Uninstall $userDir (Join-Path $standardLogs 'standard-uninstall.log') $credential
  Assert-That (-not (Test-Path (Join-Path $userDir 'agent-heavy.exe'))) 'Uninstall left agent-heavy.exe.'
  Write-Host 'A standard user installed, updated and uninstalled without administrator rights.'
} finally {
  Copy-Item (Join-Path $standardLogs '*.log') $logs -ErrorAction SilentlyContinue
  Remove-LocalUser -Name $accountName -ErrorAction SilentlyContinue
}

# --- 2. An update over a running `agent-heavy run`. ------------------------------------------------------------------
Write-Host '=== running job'
Assert-That ((Invoke-Setup $installers[1] @() (Join-Path $logs 'job-1.log')) -eq 0) 'The first install failed.'
Assert-That ((Build-Of $installDir) -eq '1') 'The installed build is not 1.'
$daemon = Start-Process -FilePath $heavy -ArgumentList 'daemon' -PassThru -WindowStyle Hidden
Wait-Until { & $heavy status --json 2>$null | Out-Null; $LASTEXITCODE -eq 0 } 60 'the daemon to answer'
$client = Start-Process -FilePath $heavy -ArgumentList @('run', '--', 'ping', '-n', '600', '127.0.0.1') -PassThru -WindowStyle Hidden
Wait-Until { $status = & $heavy status --json 2>$null | ConvertFrom-Json -ErrorAction SilentlyContinue; $status -and @($status.jobs | Where-Object { $_.list -eq 'running' -and $_.kind -eq 'command' }).Count -ge 1 } 90 'the queue job to start'
Wait-Until { Get-Process ping -ErrorAction SilentlyContinue } 60 'the queue job command'
$ping = @(Get-Process ping)

$code = Invoke-Setup $installers[3] @() (Join-Path $logs 'job-3.log')
Show-Log (Join-Path $logs 'job-3.log')
Assert-That ($code -eq 0) "The update over a running job exited with $code."
Assert-That ((Build-Of $installDir) -eq '3') 'The new agent-heavy.exe is not at the same path.'
Assert-That ((Old-Images $installDir | Where-Object { $_.Name -like 'agent-heavy.old-*' }).Count -eq 1) 'The running agent-heavy.exe was not renamed.'
Assert-That (-not $client.HasExited) 'The agent-heavy run died with the update.'
Assert-That (-not $daemon.HasExited) 'The daemon died with the update.'
Assert-That (@($ping | Where-Object { -not $_.HasExited }).Count -ge 1) 'The queue job command died with the update.'
$status = & $heavy status --json | ConvertFrom-Json
Assert-That (@($status.jobs | Where-Object { $_.list -eq 'running' }).Count -ge 1) 'The new agent-heavy.exe does not see the running job.'
Write-Host 'The job kept running and the new file sits at the same path.'

# Nothing deletes a running image; once the processes end, the real app removes the renamed images at its next launch.
$old = Old-Images $installDir
foreach ($process in $ping + @($client, $daemon)) { Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue }
Wait-Until { -not (Get-Process -Id $daemon.Id -ErrorAction SilentlyContinue) -and -not (Get-Process -Id $client.Id -ErrorAction SilentlyContinue) } 60 'the old processes to end'
$app = Start-Process -FilePath (Join-Path $installDir 'AgentQueue.exe') -PassThru
try {
  Wait-Until { (Old-Images $installDir).Count -eq 0 } 120 "the app to remove $($old.Name -join ', ') at launch"
  Write-Host 'The app removed the renamed images at launch.'
} finally {
  if (-not $app.HasExited) { Stop-Process -Id $app.Id -Force }
  Get-Process -Name 'agent-heavy', 'agent-remote' -ErrorAction SilentlyContinue | Where-Object { $_.Path -like "$installDir*" } | Stop-Process -Force -ErrorAction SilentlyContinue
}
Wait-Until { -not (Get-Process -Name 'agent-heavy', 'agent-remote', 'AgentQueue' -ErrorAction SilentlyContinue | Where-Object { $_.Path -like "$installDir*" }) } 60 'the installed programs to end'
Uninstall $installDir (Join-Path $logs 'job-uninstall.log') $null
Assert-That (([Environment]::GetEnvironmentVariable('Path', 'User') -split ';') -notcontains $installDir) 'Uninstall left the install directory on PATH.'

# --- 3. A scanner holds an executable without FILE_SHARE_DELETE. ------------------------------------------------------
Write-Host '=== scanner'
Assert-That ((Invoke-Setup $installers[1] @() (Join-Path $logs 'scan-1.log')) -eq 0) 'The first install failed.'
$scanner = [System.IO.File]::Open((Join-Path $installDir 'agent-remote.exe'), 'Open', 'Read', 'Read') # no FILE_SHARE_DELETE
try {
  $code = Invoke-Setup $installers[2] @() (Join-Path $logs 'scan-2.log')
  Show-Log (Join-Path $logs 'scan-2.log')
  Assert-That ($code -ne 0) 'The install succeeded although a scanner held agent-remote.exe.'
  foreach ($name in 'agent-heavy.exe', 'agent-remote.exe') { Assert-That (Test-Path (Join-Path $installDir $name)) "$name is missing after the aborted install." }
  Assert-That ((Old-Images $installDir).Count -eq 0) "The aborted install left renamed images: $((Old-Images $installDir).Name -join ', ')"
  Assert-That ((Build-Of $installDir) -eq '1') 'The aborted install changed agent-heavy.exe.'
} finally {
  $scanner.Dispose()
}
Assert-That ((Invoke-Setup $installers[2] @() (Join-Path $logs 'scan-3.log')) -eq 0) 'The install after the scanner let go failed.'
Assert-That ((Build-Of $installDir) -eq '2') 'The retried install did not update.'
Uninstall $installDir (Join-Path $logs 'scan-uninstall.log') $null
Write-Host 'A scanner aborted the install and every original name was restored.'

# --- 4. An update that fails after the renames leaves a working agent-heavy.exe. ----------------------------------------
Write-Host '=== aborted update'
Assert-That ((Invoke-Setup $installers[1] @() (Join-Path $logs 'abort-1.log')) -eq 0) 'The first install failed.'
# The app's own file is not renamed, so a hold on it makes the copy fail after both helpers were renamed.
$holder = [System.IO.File]::Open((Join-Path $installDir 'AgentQueue.exe'), 'Open', 'Read', 'None')
try {
  $code = Invoke-Setup $installers[2] @() (Join-Path $logs 'abort-2.log')
  Show-Log (Join-Path $logs 'abort-2.log')
  Assert-That ($code -ne 0) 'The update succeeded although it could not replace AgentQueue.exe.'
  Assert-That (Select-String -Path (Join-Path $logs 'abort-2.log') -Pattern 'Renamed .*agent-heavy' -Quiet) 'The failure came before the helpers were renamed, so the rollback was not exercised.'
  foreach ($name in 'agent-heavy.exe', 'agent-remote.exe') { Assert-That (Test-Path (Join-Path $installDir $name)) "$name is missing after the aborted update." }
  Assert-That ((Old-Images $installDir).Count -eq 0) "The aborted update left renamed images: $((Old-Images $installDir).Name -join ', ')"
  Assert-That ((Build-Of $installDir) -eq '1') 'agent-heavy.exe does not work, or is not the original, after the aborted update.'
} finally {
  $holder.Dispose()
}
Uninstall $installDir (Join-Path $logs 'abort-uninstall.log') $null
Write-Host 'The aborted update left a working agent-heavy.exe.'

# --- 5. An update waits for the app to exit, and gives up without changes when it does not. ----------------------------
Write-Host '=== waits'
Assert-That ((Invoke-Setup $installers[1] @() (Join-Path $logs 'wait-1.log')) -eq 0) 'The first install failed.'
$signal = Join-Path $Output 'app-exited'
$stand = Start-Process -FilePath 'pwsh' -ArgumentList @('-NoProfile', '-Command', "while (-not (Test-Path '$signal')) { Start-Sleep -Milliseconds 50 }") -PassThru -WindowStyle Hidden
$log = Join-Path $logs 'wait-2.log'
$setup = Start-Process -FilePath $installers[2] -ArgumentList @('/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART', '/NoLaunch', "/LOG=$log", "/WaitForPid=$($stand.Id)") -PassThru -WindowStyle Hidden
Wait-Until { (Test-Path $log) -and (Select-String -Path $log -Pattern 'Waiting up to' -Quiet -ErrorAction SilentlyContinue) } 60 'the installer to say it waits'
Assert-That (-not $setup.HasExited) 'The installer did not wait for the app.'
Assert-That ((Build-Of $installDir) -eq '1' -and (Old-Images $installDir).Count -eq 0) 'The installer changed files while the app was still running.'
New-Item -ItemType File -Path $signal | Out-Null
Assert-That ($setup.WaitForExit(240000)) 'The installer did not continue once the app exited.'
Assert-That ($setup.ExitCode -eq 0) "The update after the wait exited with $($setup.ExitCode)."
Assert-That ((Build-Of $installDir) -eq '2') 'The update after the wait did not install.'
Uninstall $installDir (Join-Path $logs 'wait-uninstall.log') $null

Assert-That ((Invoke-Setup $installers[1] @() (Join-Path $logs 'wait-3.log')) -eq 0) 'The reinstall failed.'
$stubborn = Start-Process -FilePath 'pwsh' -ArgumentList @('-NoProfile', '-Command', 'while ($true) { Start-Sleep -Milliseconds 200 }') -PassThru -WindowStyle Hidden
try {
  $code = Invoke-Setup $installers[2] @("/WaitForPid=$($stubborn.Id)", '/WaitSeconds=2') (Join-Path $logs 'wait-4.log')
  Show-Log (Join-Path $logs 'wait-4.log')
  Assert-That ($code -ne 0) 'The installer went on although the app did not exit.'
  Assert-That ((Build-Of $installDir) -eq '1' -and (Old-Images $installDir).Count -eq 0) 'A timed out wait changed files.'
} finally {
  Stop-Process -Id $stubborn.Id -Force -ErrorAction SilentlyContinue
}
Uninstall $installDir (Join-Path $logs 'wait-uninstall-2.log') $null
Write-Host 'The update waited for the app, and left everything alone when it did not exit.'
Write-Host 'Installer acceptance passed.'
exit 0
