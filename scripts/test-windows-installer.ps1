<#
.SYNOPSIS
  Acceptance for the per-user installer (WP12, ADR 0015) on a Windows runner.
.DESCRIPTION
  Builds an older installer (1.0.0, build 1), a newer one (2.0.0, build 2) and one with the real app (3.0.0, build 3),
  then runs the cases the spec lists, each against the installed files:
    standard user    install, update and uninstall in a process without administrator rights (internal/wintest)
    running job      an update over a running `agent-heavy run` leaves it running and the new file at the same path;
                     the real app removes the renamed images at its next launch; uninstall leaves none
    scanner          a program holding an executable without FILE_SHARE_DELETE for good aborts the install, names restored;
                     one that lets go after the installer met it is waited out and the update succeeds
    aborted update   a failure after the renames leaves a working agent-heavy.exe
    waits            an update waits for the app's process id, and gives up without changes when it does not exit
    killed installer an install after one that died between its renames and its copy restores the helpers first
    launch switch    /NoLaunch (bare, or =1) starts no app after a silent install; without it the app is launched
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
# The app is not launched afterwards unless -Launch leaves /NoLaunch out. -Silent runs /SILENT alone, as the real-PC report did: no
# wizard, but message boxes are not suppressed, so a dialog from the script would stop the run (and fail it at its time limit).
function Invoke-Setup([string]$Path, [string[]]$Arguments, [string]$Log, [int]$Seconds = 240, [switch]$Launch, [switch]$Silent) {
  $mode = if ($Silent) { @('/SILENT') } else { @('/VERYSILENT', '/SUPPRESSMSGBOXES') }
  $all = @($mode) + @('/NORESTART') + @($(if ($Launch) { @() } else { @('/NoLaunch') })) + @("/LOG=$Log") + $Arguments
  $process = Start-Process -FilePath $Path -ArgumentList $all -PassThru -WindowStyle Hidden -WorkingDirectory $Output
  if (-not $process.WaitForExit($Seconds * 1000)) {
    Stop-Process -Id $process.Id -Force
    throw "$Path did not finish in $Seconds s. Log: $(Get-Content -Raw $Log -ErrorAction SilentlyContinue)"
  }
  return $process.ExitCode
}

# The installation check Go makes (`agent-heavy install --preflight`) on the real installed files must find nothing wrong, and `setup next`, which the app asks before
# it starts anything, must say there is nothing to do: a first launch after the installer has no setup step to show.
function Assert-PreflightClean([string]$Directory) {
  $raw = & (Join-Path $Directory 'agent-heavy.exe') install --app-dir $Directory --preflight --json
  Assert-That ($LASTEXITCODE -eq 0) "The installation check exited with $LASTEXITCODE."
  $report = $raw | ConvertFrom-Json
  if (-not ($report.schemaVersion -eq 1 -and @($report.issues).Count -eq 0)) {
    Write-Host "--- whoami /user"; whoami /user
    foreach ($path in @((Split-Path $Directory), $Directory, (Join-Path $Directory 'agent-heavy.exe'))) { Write-Host "--- $path owner: $((Get-Acl $path).Owner)"; icacls $path }
    throw "The installation check reported: $raw"
  }
  $next = (& (Join-Path $Directory 'agent-heavy.exe') setup next --json | Out-String).Trim()
  Assert-That ($LASTEXITCODE -eq 0 -and $next -eq '{"schemaVersion":1,"action":"none"}') "setup next answered '$next' (exit $LASTEXITCODE) for the installed files."
}

function Show-Log([string]$Log) { if (Test-Path $Log) { Write-Host "--- $Log"; Get-Content $Log | Select-Object -Last 40 | ForEach-Object { Write-Host $_ } } }

# A successful uninstall hands over to a copy of itself (`_unins.tmp`, started with this folder's unins000.exe as its /SECONDPHASE): the first
# process ends when the copy has deleted its data, and the copy goes on (the Start menu, the uninstaller's own file, the folder, the log).
# The work is done when the copy has exited, and nothing may be read before.
function Wait-UninstallDone([string]$Directory) {
  Wait-Until { -not (Test-Path (Join-Path $Directory 'unins000.exe')) } 60 'the uninstaller to remove itself'
  Wait-Until { -not (Get-CimInstance Win32_Process -Filter "Name = '_unins.tmp'" | Where-Object { $_.CommandLine -like "*$Directory*" }) } 60 'the uninstaller copy to exit'
}

# -FolderStays: the folder holds files that are not the product's and is kept, the rest is gone.
function Uninstall([string]$Directory, [string]$Log, [switch]$Silent, [switch]$FolderStays) {
  $remover = Join-Path $Directory 'unins000.exe'
  Assert-That (Test-Path $remover) "There is no uninstaller in $Directory."
  $code = Invoke-Setup $remover @() $Log -Silent:$Silent
  Assert-That ($code -eq 0) "The uninstaller exited with $code."
  Wait-UninstallDone $Directory
  if (-not $FolderStays) { Wait-Until { -not (Test-Path $Directory) } 60 "the uninstaller to remove $Directory" }
  Assert-That ((Old-Images $Directory).Count -eq 0) "Uninstall left renamed images: $((Old-Images $Directory).Name -join ', ')"
}

# --- Build the three installers. -------------------------------------------------------------------------------------
$installers = @{}
foreach ($case in @(@{ Version = '1.0.0'; Build = 1; Stub = $true }, @{ Version = '2.0.0'; Build = 2; Stub = $true }, @{ Version = '3.0.0'; Build = 3; Stub = $false })) {
  $payload = Join-Path $Output "payload-$($case.Build)"
  & (Join-Path $here 'build-windows-payload.ps1') -Output $payload -Build $case.Build -StubApp:$case.Stub
  $lines = & (Join-Path $here 'build-windows-installer.ps1') -Payload $payload -Version $case.Version -Output $Output -Sign
  $installers[$case.Build] = ($lines | Select-Object -Last 1)
  Assert-That (Test-Path $installers[$case.Build]) "No installer for build $($case.Build)."
  Remove-Item -Recurse -Force $payload
}
# An older version that ships a file the newer ones do not (old-only.txt): the installer's list of installed files has to remember it.
$oldPayload = Join-Path $Output 'payload-old'
& (Join-Path $here 'build-windows-payload.ps1') -Output $oldPayload -Build 1 -StubApp
Set-Content -LiteralPath (Join-Path $oldPayload 'old-only.txt') -Value 'a file only this version ships'
$installers['old'] = (& (Join-Path $here 'build-windows-installer.ps1') -Payload $oldPayload -Version '0.9.0' -Output $Output -Sign | Select-Object -Last 1)
Assert-That (Test-Path $installers['old']) 'No installer for the older version.'
Remove-Item -Recurse -Force $oldPayload
Write-Host "Installers: $($installers.Values -join ', ')"

# --- 0. The signing path, with a throwaway certificate. -------------------------------------------------------------------
# No real certificate exists, so the path that signs would otherwise never run before the first release. This signs for
# real with a self-signed code-signing certificate that chains to no trusted root: sign-windows.ps1, signtool and ISCC's
# SignTool hook all run, and the signer of every file is checked (not "Valid", which such a certificate cannot be).
Write-Host '=== signing path'
$certificate = New-SelfSignedCertificate -Type CodeSigningCert -Subject 'CN=Agent Queue Test' -CertStoreLocation Cert:\CurrentUser\My
$env:WINDOWS_SIGNING_THUMBPRINT = $certificate.Thumbprint
$env:WINDOWS_SIGNING_TEST_UNTRUSTED = 'true'
function Assert-SignedByTest([string]$File) {
  $signature = Get-AuthenticodeSignature $File
  Assert-That ($signature.SignerCertificate -and $signature.SignerCertificate.Thumbprint -eq $certificate.Thumbprint) "$File is not signed with the test certificate (status $($signature.Status))."
}
try {
  $signPayload = Join-Path $Output 'payload-sign'
  & (Join-Path $here 'build-windows-payload.ps1') -Output $signPayload -Build 1 -StubApp
  # A program of ours and a runtime file Microsoft already signed: only the first is signed.
  Copy-Item (Join-Path $signPayload 'agent-heavy.exe') (Join-Path $signPayload 'AgentQueue.dll')
  Copy-Item (Join-Path $env:SystemRoot 'System32\kernel32.dll') (Join-Path $signPayload 'kernel32.dll')
  & (Join-Path $here 'sign-windows.ps1') -Directory $signPayload
  foreach ($name in 'AgentQueue.exe', 'AgentQueue.dll', 'agent-heavy.exe', 'agent-remote.exe') { Assert-SignedByTest (Join-Path $signPayload $name) }
  $microsoft = Get-AuthenticodeSignature (Join-Path $signPayload 'kernel32.dll')
  Assert-That ($microsoft.Status -eq 'Valid' -and $microsoft.SignerCertificate.Thumbprint -ne $certificate.Thumbprint) 'A runtime file Microsoft signed was signed again.'

  $signedSetup = (& (Join-Path $here 'build-windows-installer.ps1') -Payload $signPayload -Version '9.0.0' -Output $Output -Suffix '-hooked' -Sign | Select-Object -Last 1)
  Assert-That ($signedSetup -like '*Agent-Queue-Setup-9.0.0-x64-hooked.exe') "The signed build is named $signedSetup."
  Assert-SignedByTest $signedSetup
  # The uninstaller the installer embeds is signed too: install it, look, uninstall it.
  Assert-That ((Invoke-Setup $signedSetup @() (Join-Path $logs 'signed-install.log')) -eq 0) 'The signed installer failed.'
  foreach ($name in 'unins000.exe', 'AgentQueue.exe', 'AgentQueue.dll', 'agent-heavy.exe', 'agent-remote.exe') { Assert-SignedByTest (Join-Path $installDir $name) }
  Uninstall $installDir (Join-Path $logs 'signed-uninstall.log')
  Write-Host 'The installer, its uninstaller, the helpers, AgentQueue.dll and the app carry the signer; a Microsoft-signed file was left alone.'
} finally {
  Remove-Item Env:WINDOWS_SIGNING_THUMBPRINT, Env:WINDOWS_SIGNING_TEST_UNTRUSTED -ErrorAction SilentlyContinue
  Remove-Item (Join-Path 'Cert:\CurrentUser\My' $certificate.Thumbprint) -DeleteKey -ErrorAction SilentlyContinue
}
# Without a certificate the same build is unsigned and wires nothing in.
$plain = (& (Join-Path $here 'build-windows-installer.ps1') -Payload $signPayload -Version '9.0.1' -Output $Output -Suffix '-unsigned' -Sign | Select-Object -Last 1)
Assert-That ($plain -like '*Agent-Queue-Setup-9.0.1-x64-unsigned.exe') "The unsigned build is named $plain."
Assert-That ((Get-AuthenticodeSignature $plain).Status -eq 'NotSigned') 'The build made without a certificate carries a signature.'
Remove-Item -Recurse -Force $signPayload

# --- 1. A standard user installs, updates and uninstalls. -------------------------------------------------------------
# The Go test starts the installers in a process whose token is the runner's own with the Administrators group deny-only
# and every privilege removed (internal/wintest), which is what a standard user's process holds.
Write-Host '=== standard user'
$env:AGENT_QUEUE_INSTALLER_1 = $installers[1]
$env:AGENT_QUEUE_INSTALLER_2 = $installers[2]
$env:AGENT_QUEUE_INSTALLER_LOGS = $logs
Push-Location (Join-Path $here '..')
try {
  go test -p 2 -count=1 -v -run '^TestInstallerAsAStandardUser$' ./internal/wintest
  if ($LASTEXITCODE -ne 0) { throw "The standard-user install failed (go test exited with $LASTEXITCODE)." }
} finally {
  Pop-Location
  Remove-Item Env:AGENT_QUEUE_INSTALLER_1, Env:AGENT_QUEUE_INSTALLER_2, Env:AGENT_QUEUE_INSTALLER_LOGS
}
Write-Host 'A process without administrator rights installed, updated and uninstalled.'

# --- 1b. The runner's own (elevated) install passes Go's check, and a standard user can update it. ---------------
# An elevated install leaves folders and files owned by Administrators (ADR 0015, owner decision of 2026-12-30). The check accepts
# that owner, and what the elevated process created (access lists, integrity label) must not stop a normal user's update.
Write-Host '=== standard user over an elevated install'
Assert-That ((Invoke-Setup $installers[1] @() (Join-Path $logs 'elevated-1.log')) -eq 0) 'The elevated install failed.'
Assert-That ((Build-Of $installDir) -eq '1') 'The elevated install is not build 1.'
Assert-PreflightClean $installDir
$env:AGENT_QUEUE_INSTALLER_1 = $installers[1]
$env:AGENT_QUEUE_INSTALLER_2 = $installers[2]
$env:AGENT_QUEUE_INSTALLER_LOGS = $logs
$env:AGENT_QUEUE_ELEVATED_INSTALL = '1'
Push-Location (Join-Path $here '..')
try {
  go test -p 2 -count=1 -v -run '^TestInstallerAsAStandardUserOverAnElevatedInstall$' ./internal/wintest
  if ($LASTEXITCODE -ne 0) { throw "The standard-user update over an elevated install failed (go test exited with $LASTEXITCODE)." }
} finally {
  Pop-Location
  Remove-Item Env:AGENT_QUEUE_INSTALLER_1, Env:AGENT_QUEUE_INSTALLER_2, Env:AGENT_QUEUE_INSTALLER_LOGS, Env:AGENT_QUEUE_ELEVATED_INSTALL
}
# Inno records that the uninstall of an elevated install needs administrative privileges, so this process removes it.
Assert-That ((Build-Of $installDir) -eq '2') 'The standard user did not update the elevated install.'
Uninstall $installDir (Join-Path $logs 'elevated-uninstall.log')
Write-Host 'The elevated install passed the check; a process without administrator rights updated it, and it passed again.'

# --- 2. An update over a running `agent-heavy run`. ------------------------------------------------------------------
Write-Host '=== running job'
# The user's PATH has neighbours the installer must leave alone, on the way in and out.
$originalPath = [Environment]::GetEnvironmentVariable('Path', 'User')
$neighbours = 'C:\aq-before-one;C:\aq-before-two'
[Environment]::SetEnvironmentVariable('Path', $neighbours, 'User')
try {
# Another folder is refused before anything is touched, in a silent run too: Inno honours /DIR= with the folder page hidden, and
# winget's --location is passed as /DIR=.
$custom = Join-Path $Output 'custom folder'
$refused = Invoke-Setup $installers[1] @("/DIR=`"$custom`"") (Join-Path $logs 'custom-dir.log')
Assert-That ($refused -ne 0) 'An install into another folder succeeded.'
Assert-That (-not (Test-Path $custom) -and -not (Test-Path $installDir)) 'A refused install left files behind.'
Assert-That ((Get-Content -Raw (Join-Path $logs 'custom-dir.log')) -match 'Refused the folder') 'The refusal is not in the install log.'
# An earlier install recorded in another folder is refused too: installing beside it would take over its uninstall entry (the old
# folder could no longer be uninstalled) and its PATH entry would keep running the old helpers. Inno records the folder under the
# uninstall key of the AppId; the case writes that value, as a pre-release install in another folder left it.
$previousKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\{F055AFBC-531D-4541-9AB7-5F2808CFAD59}_is1'
Assert-That (-not (Test-Path -LiteralPath $previousKey)) 'An uninstall record exists before the first install.'
New-Item -Path $previousKey -Force | Out-Null
try {
  Set-ItemProperty -LiteralPath $previousKey -Name 'Inno Setup: App Path' -Value 'C:\aq-earlier-install'
  $beside = Invoke-Setup $installers[1] @() (Join-Path $logs 'beside-previous.log')
  Assert-That ($beside -ne 0) 'An install beside an earlier install in another folder succeeded.'
  Assert-That (-not (Test-Path $installDir)) 'A refused install beside an earlier one left files behind.'
  Assert-That ((Get-Content -Raw (Join-Path $logs 'beside-previous.log')) -match 'earlier Agent Queue is recorded in another folder') 'The refusal is not in the install log.'
  Assert-That ((Get-ItemProperty -LiteralPath $previousKey).'Inno Setup: App Path' -eq 'C:\aq-earlier-install') 'The refused install changed the earlier install''s record.'
} finally {
  Remove-Item -LiteralPath $previousKey -Recurse -Force
}
# The default folder in another spelling is the default folder.
$capitals = $installDir.ToUpperInvariant()
Assert-That ((Invoke-Setup $installers[1] @("/DIR=`"$capitals`"") (Join-Path $logs 'capitals-dir.log')) -eq 0) 'The default folder, spelled in capitals, was refused.'
Uninstall $installDir (Join-Path $logs 'capitals-uninstall.log')
Assert-That ((Invoke-Setup $installers[1] @() (Join-Path $logs 'job-1.log')) -eq 0) 'The first install failed.'
Assert-That ((Build-Of $installDir) -eq '1') 'The installed build is not 1.'
Assert-That ([Environment]::GetEnvironmentVariable('Path', 'User') -eq "$neighbours;$installDir") 'The install did not append its directory to the user PATH and nothing else.'
# The app finds the installed copy by what Inno Setup records: InstallLocation under the uninstall key named for the script's AppId (the app's
# LoginItem.InstallerAppId, which a test holds equal to the script's). Start at sign-in is written only by the copy that is there.
$uninstallKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\{F055AFBC-531D-4541-9AB7-5F2808CFAD59}_is1'
Assert-That ((Get-ItemProperty -Path $uninstallKey).InstallLocation -eq "$installDir\") "The installer recorded InstallLocation '$((Get-ItemProperty -Path $uninstallKey).InstallLocation)', not '$installDir\'."
# The folder is never chosen (ADR 0015): the page is not shown and no previous install's folder is reused, which the script
# must say; /DIR= is the part only a run can show, and it is refused above. Go's installation check accepts only the default.
$script = Get-Content -Raw -LiteralPath (Join-Path $here '..\windows\installer\AgentQueue.iss')
Assert-That ($script -match '(?m)^DisableDirPage=yes\s*$') 'The installer script must set DisableDirPage=yes.'
Assert-That ($script -match '(?m)^UsePreviousAppDir=no\s*$') 'The installer script must set UsePreviousAppDir=no, so a previous install''s folder is not reused.'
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
}
# Whatever the app started from the install directory ends with it (its kill-on-close Job Object); a straggler is named.
function Installed-Processes { @(Get-CimInstance Win32_Process | Where-Object { $_.ExecutablePath -and $_.ExecutablePath -like "$installDir*" }) }
try {
  Wait-Until { Installed-Processes | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }; (Installed-Processes).Count -eq 0 } 60 'the installed programs to end'
} catch {
  Write-Host "still running: $((Installed-Processes | ForEach-Object { "$($_.ProcessId) $($_.CommandLine)" }) -join '; ')"
  throw
}
# The sign-in entry the app writes (ADR 0015) goes with the uninstall, and another program's entry does not. Whatever the person already had in the two
# values this test uses is saved first and put back after, so the test does no harm on a machine that is not a runner.
$runKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
# A fresh runner profile has no Run key until something writes one; the app creates it with its first value.
if (-not (Test-Path $runKey)) { New-Item -Path $runKey -Force | Out-Null }
# Each saved with its kind and unexpanded, so a REG_EXPAND_SZ value comes back as one.
$savedRun = @{}
foreach ($valueName in 'AgentQueue', 'aq-test-neighbour') {
  $key = Get-Item -Path $runKey
  if ($key.GetValueNames() -contains $valueName) { $savedRun[$valueName] = @{ Value = $key.GetValue($valueName, $null, 'DoNotExpandEnvironmentNames'); Kind = $key.GetValueKind($valueName).ToString() } }
}
function Restore-RunValues {
  foreach ($valueName in 'AgentQueue', 'aq-test-neighbour') {
    Remove-ItemProperty -Path $runKey -Name $valueName -ErrorAction SilentlyContinue
    if ($savedRun.ContainsKey($valueName)) { New-ItemProperty -Path $runKey -Name $valueName -Value $savedRun[$valueName].Value -PropertyType $savedRun[$valueName].Kind -Force | Out-Null }
  }
}
try {
Set-ItemProperty -Path $runKey -Name 'AgentQueue' -Value ('"' + (Join-Path $installDir 'AgentQueue.exe') + '" --background')
Set-ItemProperty -Path $runKey -Name 'aq-test-neighbour' -Value 'C:\aq-neighbour.exe'
Uninstall $installDir (Join-Path $logs 'job-uninstall.log')
Assert-That ($null -eq (Get-ItemProperty -Path $runKey).PSObject.Properties['AgentQueue']) 'Uninstall left the sign-in entry in the Run key.'
Assert-That ((Get-ItemProperty -Path $runKey).'aq-test-neighbour' -eq 'C:\aq-neighbour.exe') 'Uninstall changed a Run value that is not its own.'
} finally {
  Restore-RunValues
}
Assert-That (([Environment]::GetEnvironmentVariable('Path', 'User') -split ';') -notcontains $installDir) 'Uninstall left the install directory on PATH.'
Assert-That ([Environment]::GetEnvironmentVariable('Path', 'User') -eq $neighbours) 'Uninstall changed the PATH entries that were not its own.'
} finally {
  [Environment]::SetEnvironmentVariable('Path', $originalPath, 'User') # also when a check above failed
}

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
  # The installer retried before it gave up, and said which error it met (32 is ERROR_SHARING_VIOLATION, 5 ERROR_ACCESS_DENIED).
  $scanLog = Get-Content -Raw (Join-Path $logs 'scan-2.log')
  Assert-That ($scanLog -match 'agent-remote\.exe was refused with error (32|5); retrying') 'The installer did not retry a rename a scanner refused.'
  Assert-That ($scanLog -match 'agent-remote\.exe was still refused with error (32|5) after 40 retries') 'The installer did not say it gave up after its retries.'
} finally {
  $scanner.Dispose()
}
# A scanner that lets go: the installer starts while it holds agent-remote.exe, and the holder is released only once the
# installer's log shows its rename was refused, so the retry is what makes this update succeed (no guessed delay).
$scanner = [System.IO.File]::Open((Join-Path $installDir 'agent-remote.exe'), 'Open', 'Read', 'Read')
$transientLog = Join-Path $logs 'scan-3.log'
$setup = $null
try {
  $setup = Start-Process -FilePath $installers[2] -ArgumentList @('/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART', '/NoLaunch', "/LOG=$transientLog") -PassThru -WindowStyle Hidden -WorkingDirectory $Output
  Wait-Until {
    Assert-That (-not $setup.HasExited) "The installer ended with $($setup.ExitCode) before it met the scanner."
    try { (Get-Content -Raw $transientLog -ErrorAction Stop) -match 'agent-remote\.exe was refused with error (32|5); retrying' } catch { $false }
  } 120 'the installer to meet the scanner'
} finally {
  $scanner.Dispose()
  if ($setup -and -not $setup.WaitForExit(120 * 1000)) { Stop-Process -Id $setup.Id -Force }
}
Show-Log $transientLog
Assert-That ($setup.ExitCode -eq 0) "The install failed with $($setup.ExitCode) although the scanner let go within the retry window."
Assert-That ((Build-Of $installDir) -eq '2') 'The retried install did not update.'
Assert-That ((Get-Content -Raw $transientLog) -match 'Renamed .*agent-remote\.exe to ') 'The log does not show agent-remote.exe renamed after the retry.'
# A value of our name that starts something outside this installation is somebody else's: uninstall leaves it alone.
$elsewhere = '"C:\aq-elsewhere\AgentQueue.exe" --background'
try {
  Set-ItemProperty -Path $runKey -Name 'AgentQueue' -Value $elsewhere
  Uninstall $installDir (Join-Path $logs 'scan-uninstall.log')
  Assert-That ((Get-ItemProperty -Path $runKey).AgentQueue -eq $elsewhere) 'Uninstall removed or changed an AgentQueue Run value that starts something outside the installation.'
} finally {
  Restore-RunValues
}
Write-Host 'A scanner that stayed aborted the install and every original name was restored; one that let go was waited out.'

# --- 4. An update that fails after the renames leaves a working agent-heavy.exe. ----------------------------------------
Write-Host '=== aborted update'
Assert-That ((Invoke-Setup $installers[1] @() (Join-Path $logs 'abort-1.log')) -eq 0) 'The first install failed.'
# The app's own file is not renamed, so a hold on it makes the copy fail after both helpers were renamed. The installer looks at the folder
# before it renames anything, and a hold on AgentQueue.exe then stops it with nothing changed (the 'launch and quit' section checks that); so
# the hold must start after that look. A scanner holds agent-remote.exe, which the installer retries for about two seconds after it renamed
# agent-heavy.exe: once its log shows that, AgentQueue.exe is held and then the scanner lets go (no guessed delay).
$scanner = [System.IO.File]::Open((Join-Path $installDir 'agent-remote.exe'), 'Open', 'Read', 'Read')
$holder = $null
$setup = $null
$abortLog = Join-Path $logs 'abort-2.log'
try {
  $setup = Start-Process -FilePath $installers[2] -ArgumentList @('/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART', '/NoLaunch', "/LOG=$abortLog") -PassThru -WindowStyle Hidden -WorkingDirectory $Output
  Wait-Until {
    Assert-That (-not $setup.HasExited) "The installer ended with $($setup.ExitCode) before it met the scanner."
    try { (Get-Content -Raw $abortLog -ErrorAction Stop) -match 'agent-remote\.exe was refused with error (32|5); retrying' } catch { $false }
  } 120 'the installer to meet the scanner'
  $holder = [System.IO.File]::Open((Join-Path $installDir 'AgentQueue.exe'), 'Open', 'Read', 'None')
} finally {
  $scanner.Dispose()
  if ($setup -and -not $setup.WaitForExit(240 * 1000)) { Stop-Process -Id $setup.Id -Force }
}
try {
  Show-Log $abortLog
  Assert-That ($setup.ExitCode -ne 0) 'The update succeeded although it could not replace AgentQueue.exe.'
  Assert-That (Select-String -Path $abortLog -Pattern 'Renamed .*agent-heavy' -Quiet) 'The failure came before the helpers were renamed, so the rollback was not exercised.'
  # The case is only worth anything if the installer got as far as the copy: agent-remote.exe renamed after its retry, then AgentQueue.exe
  # refused (a slow run that gave up on the rename would roll back by another path and pass every other check).
  Assert-That (Select-String -Path $abortLog -Pattern 'Renamed .*agent-remote\.exe to ' -Quiet) 'The installer gave up on agent-remote.exe, so the rollback after a failed copy was not exercised.'
  Assert-That ((Get-Content -Raw $abortLog) -match 'AgentQueue\.exe\s+An error occurred while trying to replace the existing file') 'The log does not show the failed copy of AgentQueue.exe, so the rollback after it was not exercised.'
  foreach ($name in 'agent-heavy.exe', 'agent-remote.exe') { Assert-That (Test-Path (Join-Path $installDir $name)) "$name is missing after the aborted update." }
  Assert-That ((Old-Images $installDir).Count -eq 0) "The aborted update left renamed images: $((Old-Images $installDir).Name -join ', ')"
  Assert-That ((Build-Of $installDir) -eq '1') 'agent-heavy.exe does not work, or is not the original, after the aborted update.'
} finally {
  if ($holder) { $holder.Dispose() }
}
Uninstall $installDir (Join-Path $logs 'abort-uninstall.log')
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
Uninstall $installDir (Join-Path $logs 'wait-uninstall.log')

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
# A /WaitSeconds that is not a whole number from 0 to 86400 is refused before anything changes.
foreach ($bad in 'abc', '-1', '86401', '99999999999') {
  $code = Invoke-Setup $installers[2] @("/WaitForPid=$($PID)", "/WaitSeconds=$bad") (Join-Path $logs "wait-bad-$bad.log")
  Assert-That ($code -ne 0) "The installer accepted /WaitSeconds=$bad."
  Assert-That ((Build-Of $installDir) -eq '1' -and (Old-Images $installDir).Count -eq 0) "/WaitSeconds=$bad changed files."
  $refusal = Get-Content -Raw (Join-Path $logs "wait-bad-$bad.log")
  Assert-That ($refusal -match '/WaitSeconds must be a whole number' -and $refusal -notmatch 'Waiting up to') "/WaitSeconds=$bad was not refused for its value (a wait that timed out would also exit non-zero)."
}
Uninstall $installDir (Join-Path $logs 'wait-uninstall-2.log')
Write-Host 'The update waited for the app, and left everything alone when it did not exit.'
# --- 6. An installer killed between its renames and its copy leaves no current helper; the next install restores them. ---
Write-Host '=== killed installer'
Assert-That ((Invoke-Setup $installers[1] @() (Join-Path $logs 'killed-1.log')) -eq 0) 'The first install failed.'
# What a killed installer leaves behind: both helpers renamed, nothing copied, no code run to put them back. An older
# image from an earlier update is there too, and only the newest one may come back.
foreach ($name in 'agent-heavy', 'agent-remote') {
  Rename-Item (Join-Path $installDir "$name.exe") "$name.old-20261219000000$(if ($name -eq 'agent-heavy') { '00001' } else { '00002' }).exe"
}
Set-Content -Path (Join-Path $installDir 'agent-heavy.old-2026121800000000009.exe') -Value 'an older build'
Assert-That (-not (Test-Path $heavy)) 'The simulated kill left agent-heavy.exe in place.'
$log = Join-Path $logs 'killed-2.log'
Assert-That ((Invoke-Setup $installers[2] @() $log) -eq 0) 'The install after a killed one failed.'
Assert-That (Select-String -Path $log -Pattern 'Restored .*agent-heavy\.exe from agent-heavy\.old-2026121900000000001\.exe' -Quiet) 'The installer did not restore the newest renamed agent-heavy.exe.'
Assert-That ((Build-Of $installDir) -eq '2') 'The install after a killed one did not update.'
Assert-That ((Old-Images $installDir).Count -eq 3) "The update left $((Old-Images $installDir).Count) renamed images, expected 3 (two renamed now, the older leftover)."
Uninstall $installDir (Join-Path $logs 'killed-uninstall.log')
Write-Host 'The install after a killed one restored the helpers first.'

# --- 7. /NoLaunch decides whether a silent install starts the app. --------------------------------------------------------
# Inno's {param:} only matches /NoLaunch=value, so the bare switch the docs pass was once ignored. The real app (build 3)
# stays running once started, so a process from the install folder is the observation; the log says which way the script chose.
Write-Host '=== launch switch'
function Installed-App { @(Installed-Processes | Where-Object { $_.Name -eq 'AgentQueue.exe' }) }
foreach ($case in @(@{ Name = 'bare'; Arguments = @(); Launch = $false }, @{ Name = 'value'; Arguments = @('/NoLaunch=1'); Launch = $true })) {
  $log = Join-Path $logs "nolaunch-$($case.Name).log"
  Assert-That ((Invoke-Setup $installers[3] $case.Arguments $log -Launch:$case.Launch) -eq 0) "The install with /NoLaunch ($($case.Name)) failed."
  Assert-That ((Get-Content -Raw $log) -match '/NoLaunch was given') "/NoLaunch ($($case.Name)) was not honoured in the install log."
  Assert-That ((Installed-App).Count -eq 0) "/NoLaunch ($($case.Name)) still started AgentQueue.exe from the install folder."
  Uninstall $installDir (Join-Path $logs "nolaunch-$($case.Name)-uninstall.log")
}
$log = Join-Path $logs 'launch.log'
Assert-That ((Invoke-Setup $installers[3] @() $log -Launch) -eq 0) 'The install without /NoLaunch failed.'
try {
  Assert-That ((Get-Content -Raw $log) -match 'Launching Agent Queue after the install') 'The install without /NoLaunch did not choose to launch the app.'
  Wait-Until { (Installed-App).Count -ge 1 } 60 'the install without /NoLaunch to start AgentQueue.exe'
} finally {
  Wait-Until { Installed-Processes | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }; (Installed-Processes).Count -eq 0 } 60 'the launched programs to end'
}
Uninstall $installDir (Join-Path $logs 'launch-uninstall.log')
Write-Host 'A bare /NoLaunch and /NoLaunch=1 start no app; an install without it does.'

# --- 8. The app is running when the installer or the uninstaller runs. -----------------------------------------------------
# With the real app (build 3) in the tray, `unins000.exe /SILENT` used to exit 0 and log success while every file stayed (in use, error 5),
# and the entry, the shortcut, the PATH entry and the uninstaller were gone: a half app with no way to remove it. Now the app is asked to quit
# first, the way its own Quit does it, and what cannot be freed stops the run with the files in place, a failure status, and the app started again.
Write-Host '=== running app'
$lockFile = Join-Path $env:LOCALAPPDATA 'AgentQueue\app\instance.lock'
$shortcut = Join-Path ([Environment]::GetFolderPath('Programs')) 'Agent Queue.lnk'
function Test-AppLock {
  try { [System.IO.File]::Open($lockFile, 'Open', 'ReadWrite', 'None').Dispose(); return $false }
  catch [System.IO.FileNotFoundException], [System.IO.DirectoryNotFoundException] { return $false }
  catch [System.IO.IOException] { return $true }
}
# A file another program holds open without sharing delete (or no file at all).
function Test-FileHeld([string]$Path) {
  try { [System.IO.File]::Open($Path, 'Open', 'ReadWrite', 'None').Dispose(); return $false } catch [System.IO.IOException] { return $true }
}
# The real app, started as a person starts it, once its helpers answer: the uninstall must stop those too.
function Start-InstalledApp {
  $process = Start-Process -FilePath (Join-Path $installDir 'AgentQueue.exe') -PassThru
  Wait-Until { Test-AppLock } 120 'the app to take its lock'
  Wait-Until { & $heavy status --json 2>$null | Out-Null; $LASTEXITCODE -eq 0 } 120 'the app to start its helpers'
  return $process
}
# Everything the uninstaller removes, or all of it still there; -ExceptFiles looks only at what the uninstaller removes last (an uninstall
# that stopped after it deleted files has deleted them, and has to be run again).
function Assert-Installed([bool]$Present, [string]$What, [switch]$ExceptFiles) {
  $state = [ordered]@{
    'the uninstaller'     = Test-Path (Join-Path $installDir 'unins000.exe')
    'the uninstall entry' = Test-Path $uninstallKey
    'the shortcut'        = Test-Path $shortcut
    'the PATH entry'      = (([Environment]::GetEnvironmentVariable('Path', 'User') -split ';') -contains $installDir)
  }
  if (-not $ExceptFiles) { $state['AgentQueue.exe'] = Test-Path (Join-Path $installDir 'AgentQueue.exe'); $state['agent-heavy.exe'] = Test-Path $heavy }
  foreach ($name in $state.Keys) { Assert-That ($state[$name] -eq $Present) "$What`: $name is $(if ($state[$name]) { 'still there' } else { 'gone' })." }
}
function Stop-Installed {
  Wait-Until { Installed-Processes | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }; (Installed-Processes).Count -eq 0 } 60 'the installed programs to end'
}
function Stop-HeldApp($Holder) {
  if ($Holder -and -not $Holder.HasExited) { Stop-Process -Id $Holder.Id -Force }
  Wait-Until { -not (Test-AppLock) } 60 'the held lock to be let go'
}
# A program that holds the app's lock and is not the installed app: 'silent' has no pipe to answer, 'answers' says yes and stays (and
# leaves a marker when it was asked anything). -HoldFile also holds a file of the install folder, as a running app does.
$holderScript = Join-Path $Output 'hold-app-lock.ps1'
Set-Content -LiteralPath $holderScript -Value @'
param([string]$Mode, [string]$HoldFile, [string]$Asked, [int]$ExitAfter)
$directory = Join-Path $env:LOCALAPPDATA 'AgentQueue\app'
New-Item -ItemType Directory -Force -Path $directory | Out-Null
$held = if ($HoldFile) { [System.IO.File]::Open($HoldFile, 'Open', 'Read', 'Read') }
$lock = [System.IO.File]::Open((Join-Path $directory 'instance.lock'), 'OpenOrCreate', 'ReadWrite', 'None')
if ($Mode -eq 'answers') {
  $sid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
  $pipe = [System.IO.Pipes.NamedPipeServerStream]::new("AgentQueue.Launch.$sid", 'InOut', 1, 'Byte', 'CurrentUserOnly')
  $pipe.WaitForConnection()
  if ($Asked) { New-Item -ItemType File -Path $Asked -Force | Out-Null }
  $buffer = New-Object byte[] 512
  $null = $pipe.Read($buffer, 0, $buffer.Length)
  $reply = [System.Text.Encoding]::UTF8.GetBytes("Served`n")
  $pipe.Write($reply, 0, $reply.Length)
  $pipe.Flush()
  $pipe.WaitForPipeDrain()
  $pipe.Dispose()
}
# An app that answers a quit and then takes its time (-ExitAfter), or one that is held until the test ends it: this program stands for an
# app, not for a wait.
if ($ExitAfter) { Start-Sleep -Seconds $ExitAfter; exit 0 }
while ($true) { Start-Sleep -Seconds 1 }
'@
function Start-StandIn([string]$Mode, [string]$HoldFile = '', [string]$Asked = '', [int]$ExitAfter = 0) {
  $arguments = @('-NoProfile', '-File', $holderScript, '-Mode', $Mode)
  if ($ExitAfter) { $arguments += @('-ExitAfter', $ExitAfter) }
  # Start-Process joins the arguments with spaces and quotes none: a path with a space (the install folder) needs its own quotes.
  if ($HoldFile) { $arguments += @('-HoldFile', "`"$HoldFile`"") }
  if ($Asked) { $arguments += @('-Asked', "`"$Asked`"") }
  $process = Start-Process -FilePath 'pwsh' -ArgumentList $arguments -PassThru -WindowStyle Hidden
  Wait-Until { Test-AppLock } 60 'the stand-in app to take the lock'
  if ($HoldFile) { Wait-Until { Test-FileHeld $HoldFile } 60 'the stand-in app to hold its file' }
  return $process
}
# A program that stands where an older build of the app stood: one that never answers `--quit`, and one that ends with its own error.
function New-FakeApp([string]$Path, [string]$Body) {
  $source = "public class P { public static int Main(string[] a) { $Body } }"
  & powershell.exe -NoProfile -Command "Add-Type -TypeDefinition '$source' -OutputAssembly '$Path' -OutputType ConsoleApplication"
  Assert-That ($LASTEXITCODE -eq 0 -and (Test-Path $Path)) "Could not build the stand-in program $Path."
}
$fakeStuck = Join-Path $Output 'fake-stuck.exe'
$fakeExits = Join-Path $Output 'fake-exits.exe'
New-FakeApp $fakeStuck 'System.Threading.Thread.Sleep(-1); return 0;'
New-FakeApp $fakeExits 'return 2;'

# 8a. Uninstall over the running app, as the report did it (/SILENT alone: no message box may be needed).
Assert-That ((Invoke-Setup $installers[3] @() (Join-Path $logs 'running-1.log')) -eq 0) 'The install of the real app failed.'
$app = Start-InstalledApp
Uninstall $installDir (Join-Path $logs 'running-uninstall.log') -Silent
Assert-That (-not (Test-AppLock)) 'The app still holds its lock after the uninstall.'
Assert-That ($app.WaitForExit(60000)) 'The app did not end with the uninstall.'
Assert-Installed $false 'After the uninstall over the running app'
Assert-That ((Installed-Processes).Count -eq 0) "The uninstall left programs running from the install folder: $((Installed-Processes | ForEach-Object { $_.Name }) -join ', ')"
Write-Host 'Uninstall quit the running app and removed everything.'

# 8b. A newer installer run by hand over the running app.
Assert-That ((Invoke-Setup $installers[3] @() (Join-Path $logs 'running-2.log')) -eq 0) 'The install of the real app failed.'
$app = Start-InstalledApp
Assert-That ((Invoke-Setup $installers[2] @() (Join-Path $logs 'running-update.log') -Silent) -eq 0) 'An update run by hand over the running app failed.'
Assert-That ($app.WaitForExit(60000)) 'The app did not end with the update.'
Assert-That ((Build-Of $installDir) -eq '2') 'The update over the running app did not install.'
Assert-That (-not (Test-AppLock)) 'The app still holds its lock after the update.'
Uninstall $installDir (Join-Path $logs 'running-update-uninstall.log')
Write-Host 'An update run by hand quit the running app and installed.'

# 8c. Another copy of the app (a development build, say) holds the lock, and nothing in the install folder is in use: it is not asked
# anything and does not block the update or the uninstall. The look at the folder decides.
Assert-That ((Invoke-Setup $installers[3] @() (Join-Path $logs 'other-1.log')) -eq 0) 'The install of the real app failed.'
$asked = Join-Path $Output 'other-copy-was-asked'
Remove-Item -LiteralPath $asked -ErrorAction SilentlyContinue
$other = Start-StandIn 'answers' -Asked $asked
try {
  Assert-That ((Invoke-Setup $installers[2] @() (Join-Path $logs 'other-update.log') -Silent) -eq 0) 'Another copy of the app that holds the lock stopped the update.'
  Assert-That ((Build-Of $installDir) -eq '2') 'The update beside another copy of the app did not install.'
  Uninstall $installDir (Join-Path $logs 'other-uninstall.log') -Silent
  Assert-That (-not (Test-Path $asked)) 'The other copy of the app was asked something.'
  Assert-That (-not $other.HasExited) 'The other copy of the app was ended.'
} finally {
  Stop-HeldApp $other
}
Write-Host 'Another copy of the app neither blocked the update and the uninstall nor was asked to quit.'

# 8d. A program of the installed app is in use and the app does not quit: nothing changes, the run fails and says what happened, and the
# stand-in app is left running. 'silent' has no pipe to answer; 'answers' says yes and stays.
Assert-That ((Invoke-Setup $installers[3] @() (Join-Path $logs 'refuse-1.log')) -eq 0) 'The install of the real app failed.'
foreach ($mode in 'silent', 'answers') {
  $held = Start-StandIn $mode -HoldFile (Join-Path $installDir 'AgentQueue.runtimeconfig.json')
  try {
    $log = Join-Path $logs "refuse-uninstall-$mode.log"
    $code = Invoke-Setup (Join-Path $installDir 'unins000.exe') @('/WaitSeconds=3') $log -Silent
    Show-Log $log
    Assert-That ($code -ne 0) "The uninstall exited with 0 although the app ($mode) did not quit."
    Assert-Installed $true "After an uninstall the app ($mode) did not allow"
    Assert-That ((Get-Content -Raw $log) -match 'The uninstall stopped, nothing was changed') 'The log does not say why the uninstall stopped.'
    $log = Join-Path $logs "refuse-update-$mode.log"
    $code = Invoke-Setup $installers[2] @('/WaitSeconds=3') $log -Silent
    Assert-That ($code -ne 0) "The update exited with 0 although the app ($mode) did not quit."
    Assert-That ((Build-Of $installDir) -eq '3' -and (Old-Images $installDir).Count -eq 0) "An update the app ($mode) did not allow changed files."
    Assert-That ((Get-Content -Raw $log) -match 'The install stopped, nothing was changed') 'The log does not say why the install stopped.'
    Assert-That (-not $held.HasExited) "The app ($mode) was ended by the installer."
  } finally {
    Stop-HeldApp $held
  }
}
Uninstall $installDir (Join-Path $logs 'refuse-uninstall.log')
Write-Host 'An app that did not quit stopped the uninstall and the update with nothing changed.'

# 8e. An older build of the app, which cannot be asked to quit: the request is bounded, the older app is never ended, and the run says
# so. The first answers with a message box of its own and never ends (a silent run could not click it); the second ends with its own error.
foreach ($fake in @(@{ Name = 'stuck'; Path = $fakeStuck }, @{ Name = 'exits'; Path = $fakeExits })) {
  Assert-That ((Invoke-Setup $installers[1] @() (Join-Path $logs "older-$($fake.Name)-1.log")) -eq 0) 'The first install failed.'
  Copy-Item -LiteralPath $fake.Path -Destination (Join-Path $installDir 'AgentQueue.exe') -Force
  $older = Start-StandIn 'silent' -HoldFile (Join-Path $installDir 'agent-remote.exe')
  try {
    $log = Join-Path $logs "older-$($fake.Name)-uninstall.log"
    $clock = [System.Diagnostics.Stopwatch]::StartNew()
    $code = Invoke-Setup (Join-Path $installDir 'unins000.exe') @('/WaitSeconds=3') $log -Silent -Seconds 120
    Show-Log $log
    Assert-That ($code -ne 0) "The uninstall exited with 0 although an older app ($($fake.Name)) could not be asked to quit."
    Assert-That ($clock.Elapsed.TotalSeconds -lt 100) "The uninstall waited $([int]$clock.Elapsed.TotalSeconds) s for an older app ($($fake.Name))."
    Assert-That ((Get-Content -Raw $log) -match 'cannot be asked to quit') "The log does not say that the older app ($($fake.Name)) cannot be asked to quit."
    Assert-Installed $true "After an uninstall an older app ($($fake.Name)) did not allow"
    Assert-That (-not $older.HasExited) "The older app ($($fake.Name)) was ended."
    Assert-That (@(Installed-Processes | Where-Object { $_.Name -eq 'AgentQueue.exe' }).Count -eq 0) "The request to the older app ($($fake.Name)) was left running."
  } finally {
    Stop-HeldApp $older
  }
  Uninstall $installDir (Join-Path $logs "older-$($fake.Name)-uninstall-2.log")
}
Write-Host 'An older app that cannot be asked to quit stopped the uninstall within its bound.'

# 8f. A running job still uses the helper programs, through the real app: the app quits, the job goes on, the uninstall stops with
# everything in place and a failure, and the app is started again; once the job has ended the uninstall goes through. The job has a
# queue of its own, so what the earlier cases left in the shared one cannot decide whether it starts.
Assert-That ((Invoke-Setup $installers[3] @() (Join-Path $logs 'job-uninstall-1.log')) -eq 0) 'The install of the real app failed.'
$sharedQueue = @{ State = $env:AGENT_HEAVY_STATE; Config = $env:AGENT_HEAVY_CONFIG; Slot = $env:AGENT_HEAVY_LEGACY_SLOT }
$jobQueue = Join-Path $state 'job-uninstall'
$env:AGENT_HEAVY_STATE = Join-Path $jobQueue 'queue'
$env:AGENT_HEAVY_CONFIG = Join-Path $jobQueue 'config.yml'
$env:AGENT_HEAVY_LEGACY_SLOT = Join-Path $jobQueue 'slot'
$jobClient = $null
$pingIds = @()
try {
  $app = Start-InstalledApp
  $before = @(Get-Process ping -ErrorAction SilentlyContinue | ForEach-Object { $_.Id })
  $jobClient = Start-Process -FilePath $heavy -ArgumentList @('run', '--', 'ping', '-n', '600', '127.0.0.1') -PassThru -WindowStyle Hidden
  try {
    Wait-Until { $status = & $heavy status --json 2>$null | ConvertFrom-Json -ErrorAction SilentlyContinue; $status -and @($status.jobs | Where-Object { $_.list -eq 'running' -and $_.kind -eq 'command' }).Count -ge 1 } 90 'the queue job to start'
    Wait-Until { $script:pingIds = @(Get-Process ping -ErrorAction SilentlyContinue | ForEach-Object { $_.Id } | Where-Object { $before -notcontains $_ }); $script:pingIds.Count -ge 1 } 60 'the job command to run'
  } catch {
    Write-Host '--- the queue when the job did not start'; & $heavy status --json
    throw
  }
  $log = Join-Path $logs 'job-uninstall-2.log'
  $code = Invoke-Setup (Join-Path $installDir 'unins000.exe') @('/WaitSeconds=30') $log -Silent
  Show-Log $log
  Assert-That ($code -ne 0) 'The uninstall exited with 0 although a queue job still uses the helper programs.'
  $text = Get-Content -Raw $log
  Assert-That ($text -match 'The request to quit ended with 0') 'The uninstaller did not ask the app to quit.'
  Assert-That ($app.HasExited) 'The app did not quit for the uninstall.'
  Assert-That (@($pingIds | Where-Object { Get-Process -Id $_ -ErrorAction SilentlyContinue }).Count -eq $pingIds.Count) 'The job did not survive the app''s quit.'
  Assert-Installed $true 'After an uninstall a running job did not allow'
  Assert-That ($text -match '\(agent-heavy\.exe\)') 'The log does not name the program that is in use.'
  Assert-That ($text -match 'Agent Queue was closed for this run and is started again') 'The log does not say that the app was started again.'
  Wait-Until { Test-AppLock } 60 'the app to be started again'
  Assert-That (@(Installed-Processes | Where-Object { $_.Name -eq 'AgentQueue.exe' }).Count -ge 1) 'The app is not running again after the refused uninstall.'
  Wait-Until { & $heavy status --json 2>$null | Out-Null; $LASTEXITCODE -eq 0 } 120 'the app put back to start its helpers'
  # The job ends; the app is running, and the uninstall quits it again and goes through.
  foreach ($id in $pingIds) { Stop-Process -Id $id -Force -ErrorAction SilentlyContinue }
  if ($jobClient -and -not $jobClient.HasExited) { Stop-Process -Id $jobClient.Id -Force -ErrorAction SilentlyContinue }
  Wait-Until { $status = & $heavy status --json 2>$null | ConvertFrom-Json -ErrorAction SilentlyContinue; $status -and @($status.jobs | Where-Object { $_.list -eq 'running' }).Count -eq 0 } 60 'the job to end'
  Uninstall $installDir (Join-Path $logs 'job-uninstall-3.log') -Silent
  Assert-Installed $false 'After the job ended and the uninstall ran'
} finally {
  foreach ($id in $pingIds) { Stop-Process -Id $id -Force -ErrorAction SilentlyContinue }
  if ($jobClient) { Stop-Process -Id $jobClient.Id -Force -ErrorAction SilentlyContinue }
  if (Test-Path $heavy) { Stop-Installed }
  $env:AGENT_HEAVY_STATE = $sharedQueue.State; $env:AGENT_HEAVY_CONFIG = $sharedQueue.Config; $env:AGENT_HEAVY_LEGACY_SLOT = $sharedQueue.Slot
}
Write-Host 'A running job stopped the uninstall with everything in place and the app started again, and it went through once the job ended.'

# 8h. An update run by hand closes the running app and then cannot go on (a file stays in use, held here by the test): the app is started
# again and gets its helpers up, although the installer held Local\AgentQueue.Installer a moment before, which the app's setup check waits on.
Assert-That ((Invoke-Setup $installers[3] @() (Join-Path $logs 'put-back-1.log')) -eq 0) 'The install of the real app failed.'
$app = Start-InstalledApp
$stays = [System.IO.File]::Open((Join-Path $installDir 'AgentQueue.runtimeconfig.json'), 'Open', 'Read', 'Read')
try {
  $log = Join-Path $logs 'put-back-update.log'
  $code = Invoke-Setup $installers[2] @('/WaitSeconds=30') $log -Silent
  Show-Log $log
  Assert-That ($code -ne 0) 'The update exited with 0 although a file stayed in use.'
  Assert-That ((Get-Content -Raw $log) -match 'The request to quit ended with 0') 'The installer did not ask the app to quit.'
  Assert-That ((Get-Content -Raw $log) -match 'Agent Queue was closed for this run and is started again') 'The log does not say that the app was started again.'
  # The installer lets go of its mutex before it starts the app. A silent installer ends a moment later and Windows frees the mutex then,
  # so only the order of the two log lines shows the release; it matters while a Retry dialog keeps the installer open, which has no test.
  Assert-That ((Get-Content -Raw $log) -match '(?s)Let go of Local\\AgentQueue\.Installer.*is started again') 'The installer did not let go of its mutex before it started the app again.'
  Assert-That ($app.HasExited) 'The app did not quit for the update.'
  Assert-That ((Build-Of $installDir) -eq '3' -and (Old-Images $installDir).Count -eq 0) 'The refused update changed files.'
  Wait-Until { Test-AppLock } 60 'the app to be started again'
  Wait-Until { & $heavy status --json 2>$null | Out-Null; $LASTEXITCODE -eq 0 } 120 'the app put back to start its helpers'
} finally {
  $stays.Dispose()
  Stop-Installed
}
Uninstall $installDir (Join-Path $logs 'put-back-uninstall.log')
Write-Host 'An update that closed the app and then stopped started it again, with its helpers.'

# 8g. Something refuses a delete after the look at the folder (the look skips a read-only file, and a held one is the case here): the
# script's own removal catches it, so the uninstall fails with the uninstaller and the entry in place, and runs again to the end. Inno's
# own delete used to fail on it and report success.
Assert-That ((Invoke-Setup $installers[3] @() (Join-Path $logs 'late-1.log')) -eq 0) 'The install of the real app failed.'
$late = Join-Path $installDir 'AgentQueue.deps.json'
Set-ItemProperty -LiteralPath $late -Name IsReadOnly -Value $true
$lateHolder = [System.IO.File]::Open($late, 'Open', 'Read', 'Read')
try {
  $log = Join-Path $logs 'late-uninstall-1.log'
  $code = Invoke-Setup (Join-Path $installDir 'unins000.exe') @() $log -Silent
  Show-Log $log
  Assert-That ($code -ne 0) 'The uninstall exited with 0 although a file could not be removed.'
  Assert-That ((Get-Content -Raw $log) -match 'AgentQueue\.deps\.json could not be removed') 'The log does not say which file could not be removed.'
  Assert-Installed $true 'After an uninstall that could not remove a file' -ExceptFiles
} finally {
  $lateHolder.Dispose()
}
Uninstall $installDir (Join-Path $logs 'late-uninstall-2.log') -Silent
Assert-Installed $false 'After the uninstall that was run again'
Write-Host 'An uninstall that could not remove a file failed, kept its uninstaller, and finished when run again.'

# 8i. The folder holds files that are not the product's: they stay, with the folders that hold them, the uninstall succeeds and says so in
# its log, and nothing is deleted through a link, even when the list of installed files has been edited to reach through one.
Assert-That ((Invoke-Setup $installers[3] @() (Join-Path $logs 'strangers-1.log')) -eq 0) 'The install of the real app failed.'
$outside = Join-Path $Output 'outside-the-folder'
New-Item -ItemType Directory -Force -Path $outside | Out-Null
Set-Content -LiteralPath (Join-Path $outside 'victim.txt') -Value 'behind a junction'
$aside = Join-Path (Split-Path $installDir) 'agent-queue-keep-outside.txt'
Set-Content -LiteralPath $aside -Value 'beside the install folder'
$notes = Join-Path $installDir 'notes.txt'
Set-Content -LiteralPath $notes -Value 'a person''s file'
New-Item -ItemType Directory -Force -Path (Join-Path $installDir 'my-stuff'), (Join-Path $installDir 'notes') | Out-Null
Set-Content -LiteralPath (Join-Path $installDir 'my-stuff\keep.txt') -Value 'a person''s file in a person''s folder'
# Names like the product's own, in a folder the product never made.
Set-Content -LiteralPath (Join-Path $installDir 'notes\AgentQueue.dll') -Value 'not the product''s'
Set-Content -LiteralPath (Join-Path $installDir 'notes\agent-heavy.exe') -Value 'not the product''s'
New-Item -ItemType Junction -Path (Join-Path $installDir 'linked') -Target $outside | Out-Null
# A list that was edited to reach through the junction and out of the folder: both entries must be ignored.
# A name that is on the list twice, and one that is no longer there, are files already gone, not failures.
Add-Content -LiteralPath (Join-Path $installDir 'agent-queue-files.txt') -Value @('linked\victim.txt', '..\agent-queue-keep-outside.txt', 'AgentQueue.dll', 'AgentQueue.dll', 'no-such-file.bin')
# A person's file that another program holds open does not stop an uninstall either.
$notesHeld = [System.IO.File]::Open($notes, 'Open', 'Read', 'None')
try {
  $log = Join-Path $logs 'strangers-uninstall.log'
  Uninstall $installDir $log -Silent -FolderStays
} finally {
  $notesHeld.Dispose()
}
$text = Get-Content -Raw $log
# Five: the junction (kept as the link it is, not followed), the file in the person's folder, the two in the folder named like the product's, and notes.txt.
Assert-That ($text -match 'was kept because it holds other files \(5\)') 'The log does not say that the folder was kept, and how many things it holds.'
Assert-That ($text -match 'keep\.txt') 'The log does not name the person''s files.'
foreach ($name in 'AgentQueue.exe', 'agent-heavy.exe', 'agent-remote.exe', 'AgentQueue.dll', 'agent-queue-files.txt', 'unins000.exe') { Assert-That (-not (Test-Path (Join-Path $installDir $name))) "$name was left by the uninstall." }
Assert-Installed $false 'After the uninstall that kept a folder'
foreach ($kept in $notes, (Join-Path $installDir 'my-stuff\keep.txt'), (Join-Path $installDir 'notes\AgentQueue.dll'), (Join-Path $installDir 'notes\agent-heavy.exe'), $aside, (Join-Path $outside 'victim.txt')) {
  Assert-That (Test-Path -LiteralPath $kept) "The uninstall deleted $kept, which it did not install."
}
Assert-That ((Get-Item -LiteralPath (Join-Path $installDir 'linked')).LinkType -eq 'Junction') 'The uninstall removed the junction in the folder.'
# The junction goes first, as a link (rmdir never follows it), then what the test made.
cmd /c rmdir "$(Join-Path $installDir 'linked')"
Remove-Item -LiteralPath $installDir, $outside, $aside -Recurse -Force
Write-Host 'An uninstall left a person''s files and folders alone, kept the folder, followed no link, and succeeded.'

# 8j. The list of installed files is rewritten after the copy, and that can never undo or fail an update: the list is held open while the
# update runs, and both helpers are the new build when it ends, with exit 0. The older version that shipped old-only.txt installed it.
Assert-That ((Invoke-Setup $installers['old'] @() (Join-Path $logs 'list-1.log')) -eq 0) 'The install of the older version failed.'
$listFile = Join-Path $installDir 'agent-queue-files.txt'
Assert-That ((Get-Content -LiteralPath $listFile) -contains 'old-only.txt') 'The older version''s list does not name its file.'
$listLog = Join-Path $logs 'list-update.log'
$setup = Start-Process -FilePath $installers[3] -ArgumentList @('/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART', '/NoLaunch', "/LOG=$listLog") -PassThru -WindowStyle Hidden -WorkingDirectory $Output
$listHeld = $null
try {
  # The list is among the first files copied and the app's many files follow, so there is time between the two.
  Wait-Until {
    Assert-That (-not $setup.HasExited) "The installer ended with $($setup.ExitCode) before it copied the list."
    try { (Get-Content -Raw $listLog -ErrorAction Stop) -match '(?s)Dest filename: [^\r\n]*agent-queue-files\.txt(?:(?!-- File entry --).)*?Successfully installed the file' } catch { $false }
  } 120 'the installer to copy the list of installed files'
  $listHeld = [System.IO.File]::Open($listFile, 'Open', 'Read', 'Read')
} finally {
  if ($setup -and -not $setup.WaitForExit(240 * 1000)) { Stop-Process -Id $setup.Id -Force }
  if ($listHeld) { $listHeld.Dispose() }
}
Show-Log $listLog
Assert-That ($setup.ExitCode -eq 0) "The update exited with $($setup.ExitCode) because its list of installed files was in use."
Assert-That ((Build-Of $installDir) -eq '3') 'The update did not leave the new agent-heavy.exe.'
& (Join-Path $installDir 'agent-remote.exe') version --build | Out-Null
Assert-That ($LASTEXITCODE -eq 0 -and (Get-Content -Raw $listLog) -match 'could not be brought up to date') 'The log does not say that the list of installed files could not be brought up to date.'
Assert-That (-not (Test-Path ($listFile + '.new'))) 'A half-written copy of the list was left behind.'
Uninstall $installDir (Join-Path $logs 'list-uninstall-1.log')
Write-Host 'An update finished with its list of installed files in use: the new helpers stayed and the exit was 0.'

# 8k. The list is cumulative: a file that only an older version shipped is still on it after an update, so it is the product's at the uninstall.
Assert-That ((Invoke-Setup $installers['old'] @() (Join-Path $logs 'cumulative-1.log')) -eq 0) 'The install of the older version failed.'
Assert-That ((Invoke-Setup $installers[3] @() (Join-Path $logs 'cumulative-2.log')) -eq 0) 'The update failed.'
$names = @(Get-Content -LiteralPath $listFile | Where-Object { $_ })
foreach ($name in 'old-only.txt', 'AgentQueue.deps.json', 'agent-queue-files.txt') { Assert-That ($names -contains $name) "The list does not name $name after the update." }
Assert-That (@($names | Group-Object { $_.ToLowerInvariant() } | Where-Object { $_.Count -gt 1 }).Count -eq 0) 'The list names a file twice.'
Assert-That (Test-Path (Join-Path $installDir 'old-only.txt')) 'The update removed the older version''s file.'
$oldOnly = [System.IO.File]::Open((Join-Path $installDir 'old-only.txt'), 'Open', 'Read', 'Read')
try {
  $log = Join-Path $logs 'cumulative-uninstall-1.log'
  $code = Invoke-Setup (Join-Path $installDir 'unins000.exe') @('/WaitSeconds=3') $log -Silent
  Assert-That ($code -ne 0) 'The uninstall exited with 0 although a file only an older version shipped was in use.'
  Assert-Installed $true 'After an uninstall that an older version''s file stopped'
} finally {
  $oldOnly.Dispose()
}
Uninstall $installDir (Join-Path $logs 'cumulative-uninstall-2.log') -Silent
Write-Host 'A file only an older version shipped is still the product''s: it stopped the uninstall while in use, and went with it after.'

# 8l. An empty, cut short or damaged list is no list: with the app running the uninstall still asks it to quit and removes everything.
foreach ($damage in 'empty', 'cut', 'zeros') {
  Assert-That ((Invoke-Setup $installers[3] @() (Join-Path $logs "damaged-$damage-1.log")) -eq 0) 'The install of the real app failed.'
  $app = Start-InstalledApp
  switch ($damage) {
    'empty' { [System.IO.File]::WriteAllBytes($listFile, [byte[]]@()) }
    'cut' { Set-Content -LiteralPath $listFile -Value @(Get-Content -LiteralPath $listFile | Select-Object -First 3) }
    'zeros' { [System.IO.File]::WriteAllBytes($listFile, (New-Object byte[] 512)) }
  }
  Uninstall $installDir (Join-Path $logs "damaged-$damage-uninstall.log") -Silent
  Assert-That ($app.WaitForExit(60000)) "The app did not end with the uninstall ($damage list)."
  Assert-Installed $false "After the uninstall with a $damage list"
}
Write-Host 'A damaged list of installed files did not turn an uninstall over a running app into a success with everything left.'

# 8m. An app that answers the quit and then takes longer than the time it was given: it is gone by the time the run decides, and it is started
# again, whatever the request said. The file that stops the run is held here, not by the stand-in.
Assert-That ((Invoke-Setup $installers[3] @() (Join-Path $logs 'late-quit-1.log')) -eq 0) 'The install of the real app failed.'
$lateApp = Start-StandIn 'answers' -ExitAfter 7
$stays = [System.IO.File]::Open((Join-Path $installDir 'AgentQueue.runtimeconfig.json'), 'Open', 'Read', 'Read')
try {
  $log = Join-Path $logs 'late-quit-uninstall.log'
  $code = Invoke-Setup (Join-Path $installDir 'unins000.exe') @('/WaitSeconds=3') $log -Silent
  Show-Log $log
  Assert-That ($code -ne 0) 'The uninstall exited with 0 although a file stayed in use.'
  Assert-That ((Get-Content -Raw $log) -match 'The request to quit ended with 11') 'The request did not end with the app still running when its time was over.'
  Assert-That ((Get-Content -Raw $log) -match 'Agent Queue was closed for this run and is started again') 'The app that quit late was not started again.'
  Wait-Until { Test-AppLock } 60 'the app to be started again'
  Assert-That (@(Installed-Processes | Where-Object { $_.Name -eq 'AgentQueue.exe' }).Count -ge 1) 'The app is not running again.'
} finally {
  $stays.Dispose()
  Stop-Installed
  if (-not $lateApp.HasExited) { Stop-Process -Id $lateApp.Id -Force }
}
Uninstall $installDir (Join-Path $logs 'late-quit-uninstall-2.log')
Write-Host 'An app that quit after the request''s time was over was started again.'

# 8n. Something has the Start menu shortcut open when the uninstall comes to it (a shell or an indexer that has just looked at a new shortcut):
# Inno deletes it once and reported success with the shortcut left, error 32 in CI. The uninstall retries it, and succeeds once the holder lets go.
Assert-That ((Invoke-Setup $installers[3] @() (Join-Path $logs 'shortcut-1.log')) -eq 0) 'The install of the real app failed.'
$shortcutHeld = [System.IO.File]::Open($shortcut, 'Open', 'Read', 'Read')
$shortcutLog = Join-Path $logs 'shortcut-uninstall.log'
$remover = Start-Process -FilePath (Join-Path $installDir 'unins000.exe') -ArgumentList @('/SILENT', '/NORESTART', "/LOG=$shortcutLog") -PassThru -WindowStyle Hidden -WorkingDirectory $Output
try {
  Wait-Until {
    Assert-That (-not $remover.HasExited) "The uninstaller ended with $($remover.ExitCode) before it met the shortcut's holder."
    try { (Get-Content -Raw $shortcutLog -ErrorAction Stop) -match 'Agent Queue\.lnk was refused with error (32|5); retrying' } catch { $false }
  } 120 'the uninstaller to meet the shortcut''s holder'
} finally {
  $shortcutHeld.Dispose()
  if (-not $remover.WaitForExit(240 * 1000)) { Stop-Process -Id $remover.Id -Force }
}
Assert-That ($remover.ExitCode -eq 0) "The uninstall failed with $($remover.ExitCode) although the holder of the shortcut let go."
Wait-UninstallDone $installDir
Wait-Until { -not (Test-Path $installDir) } 60 'the uninstaller to remove its folder'
Assert-Installed $false 'After the uninstall that waited for the shortcut'
Write-Host 'An uninstall waited for the Start menu shortcut to be free, and removed it.'

# --- 9. What the installer starts does not inherit RedirectionGuard. ---------------------------------------------------------
# Inno Setup 6.6 and later enforces RedirectionGuard in the installer, and a child of a process that enforces it may refuse to follow a
# junction a standard user made (error 448), which pnpm's node_modules are made of. The Go test installs with the launch, updates over a
# running app, and has the installer start the app again; each time the app's queue runs a job that reads through such a junction.
Write-Host '=== junctions'
$env:AGENT_QUEUE_INSTALLER_3 = $installers[3]
$env:AGENT_QUEUE_INSTALLER_LOGS = $logs
Push-Location (Join-Path $here '..')
try {
  go test -p 2 -count=1 -v -run '^TestInstalledAppJobsFollowAJunctionTheUserMade$' ./internal/wintest
  if ($LASTEXITCODE -ne 0) { throw "The junction check failed (go test exited with $LASTEXITCODE)." }
} finally {
  Pop-Location
  Remove-Item Env:AGENT_QUEUE_INSTALLER_3, Env:AGENT_QUEUE_INSTALLER_LOGS
}
Write-Host 'Jobs of an app the installer started read through a junction the user made.'

# --- 10. An update the app started that fails after the app quit puts the app back; uninstalling removes what its notifications registered. ---------------
# The updater quits the app itself and starts the installer with /WaitForPid, so the installer did not close it and Inno's own message is hidden by /SUPPRESSMSGBOXES: a run that is
# refused or fails must start the app again, or the queue stays down. Another installer holding its mutex is the refusal; the process id is one that has already ended.
Write-Host '=== failed update and notification registration'
Assert-That ((Invoke-Setup $installers[3] @() (Join-Path $logs 'failed-update-install.log')) -eq 0) 'The install of the real app failed.'
$gone = Start-Process -FilePath cmd.exe -ArgumentList '/c', 'exit' -PassThru -WindowStyle Hidden
$gone.WaitForExit()
$held = $false
$mutex = [System.Threading.Mutex]::new($true, 'Local\AgentQueue.Installer', [ref]$held)
try {
  Assert-That $held 'The test could not take the installer''s mutex.'
  Assert-That ((Installed-App).Count -eq 0) 'The app is running before the failed update.'
  $failed = Invoke-Setup $installers[3] @("/WaitForPid=$($gone.Id)") (Join-Path $logs 'failed-update.log') -Launch
  Assert-That ($failed -ne 0) 'An update that another installer blocked reported success.'
} finally {
  $mutex.ReleaseMutex()
  $mutex.Dispose()
}
Wait-Until { (Installed-App).Count -ge 1 } 90 'the app to be started again after the failed update'
Assert-That ((Get-Content -Raw (Join-Path $logs 'failed-update.log')) -match 'is started again, in the background') 'The installer did not say it started the app again.'
Write-Host 'An update that failed after the app quit started the app again.'
foreach ($process in Installed-Processes) { Stop-Process -Id $process.ProcessId -Force -ErrorAction SilentlyContinue }
Wait-Until { (Installed-Processes).Count -eq 0 } 60 'the app and its helpers to end'
# A scripted update that asked for no launch gets none, failed or not.
$held = $false
$mutex = [System.Threading.Mutex]::new($true, 'Local\AgentQueue.Installer', [ref]$held)
try {
  Assert-That $held 'The test could not take the installer''s mutex again.'
  $quiet = Invoke-Setup $installers[3] @("/WaitForPid=$($gone.Id)") (Join-Path $logs 'failed-update-nolaunch.log') # Invoke-Setup passes /NoLaunch unless -Launch is given
  Assert-That ($quiet -ne 0) 'An update that another installer blocked reported success.'
} finally {
  $mutex.ReleaseMutex()
  $mutex.Dispose()
}
Assert-That ((Installed-App).Count -eq 0) 'An update that asked for no launch started the app after it failed.'
Write-Host 'A failed update that asked for no launch did not start the app.'
# What the app's notifications register for an unpackaged app: a class that starts this folder's program, and an AppUserModelId that names it. A look-alike of another program stays.
$classes = 'HKCU:\Software\Classes\CLSID'
$ids = 'HKCU:\Software\Classes\AppUserModelId'
$ours = '{5E2B1C58-0B7E-4C52-9A10-7E2E4D5F0A11}'
$other = '{5E2B1C58-0B7E-4C52-9A10-7E2E4D5F0A12}'
foreach ($entry in @(@{ Class = $ours; Command = "`"$installDir\AgentQueue.exe`" ----AppNotificationActivated:"; Id = 'AgentQueue.Test.Ours' }, @{ Class = $other; Command = '"C:\Other\Other.exe" ----AppNotificationActivated:'; Id = 'Other.Test.Decoy' })) {
  New-Item -Path "$classes\$($entry.Class)\LocalServer32" -Force | Out-Null
  Set-Item -Path "$classes\$($entry.Class)\LocalServer32" -Value $entry.Command
  New-Item -Path "$ids\$($entry.Id)" -Force | Out-Null
  Set-ItemProperty -Path "$ids\$($entry.Id)" -Name CustomActivator -Value $entry.Class
}
try {
  Uninstall $installDir (Join-Path $logs 'registration-uninstall.log')
  Assert-That (-not (Test-Path "$classes\$ours") -and -not (Test-Path "$ids\AgentQueue.Test.Ours")) 'The uninstall left the notification registration of this folder''s program.'
  Assert-That ((Test-Path "$classes\$other") -and (Test-Path "$ids\Other.Test.Decoy")) 'The uninstall removed a registration that is not this program''s.'
} finally {
  Remove-Item -Recurse -Force -ErrorAction SilentlyContinue "$classes\$ours", "$classes\$other", "$ids\AgentQueue.Test.Ours", "$ids\Other.Test.Decoy"
}
Write-Host 'The uninstall removed this folder''s notification registration and left another program''s.'

Write-Host 'Installer acceptance passed.'
exit 0
