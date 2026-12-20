<#
.SYNOPSIS
  Installs the finished (and possibly signed) installer, checks what it installed and uninstalls it.
.DESCRIPTION
  The distribution workflow runs this on the installer it is about to publish, since the full acceptance
  (scripts/test-windows-installer.ps1) builds its own unsigned installers. -ExpectSigned also requires a valid
  Authenticode signature with a timestamp on the installer and on every program it installed.
#>
param(
  [Parameter(Mandatory)][string]$Installer,
  [Parameter(Mandatory)][int]$Build,
  [switch]$ExpectSigned
)
$ErrorActionPreference = 'Stop'
$log = Join-Path ([IO.Path]::GetTempPath()) 'agent-queue-smoke.log'
$directory = Join-Path $env:LOCALAPPDATA 'Programs\Agent Queue'

function Invoke-Run([string]$Path, [string[]]$Arguments) {
  $process = Start-Process -FilePath $Path -ArgumentList (@('/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART', '/NoLaunch', "/LOG=$log") + $Arguments) -PassThru -WindowStyle Hidden
  if (-not $process.WaitForExit(300000)) { Stop-Process -Id $process.Id -Force; throw "$Path did not finish." }
  return $process.ExitCode
}

function Assert-Signed([string]$File) {
  $signature = Get-AuthenticodeSignature $File
  if ($signature.Status -ne 'Valid' -or -not $signature.TimeStamperCertificate) { throw "$File is not validly signed and timestamped: $($signature.Status)." }
}

if ($ExpectSigned) { Assert-Signed $Installer }
$code = Invoke-Run $Installer @()
if ($code -ne 0) { Get-Content $log -ErrorAction SilentlyContinue | Select-Object -Last 30; throw "The installer exited with $code." }
$linked = (& (Join-Path $directory 'agent-heavy.exe') version --build).Trim()
if ($linked -ne "$Build") { throw "The installed agent-heavy is build $linked, expected $Build." }
foreach ($name in 'AgentQueue.exe', 'agent-remote.exe') { if (-not (Test-Path (Join-Path $directory $name))) { throw "$name was not installed." } }
if ($ExpectSigned) {
  foreach ($name in 'AgentQueue.exe', 'AgentQueue.dll', 'agent-heavy.exe', 'agent-remote.exe', 'unins000.exe') { Assert-Signed (Join-Path $directory $name) }
}
$code = Invoke-Run (Join-Path $directory 'unins000.exe') @()
if ($code -ne 0) { throw "The uninstaller exited with $code." }
$deadline = [DateTime]::UtcNow.AddSeconds(120)
while (Test-Path (Join-Path $directory 'unins000.exe')) {
  if ([DateTime]::UtcNow -gt $deadline) { throw 'The uninstaller never finished.' }
  Start-Sleep -Milliseconds 200 # polling a condition with a deadline
}
if (Test-Path (Join-Path $directory 'agent-heavy.exe')) { throw 'Uninstall left agent-heavy.exe.' }
Write-Host "The installer installed build $Build and uninstalled cleanly."
exit 0
