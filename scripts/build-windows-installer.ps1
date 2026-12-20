<#
.SYNOPSIS
  Compiles the per-user installer (windows/installer/AgentQueue.iss) around a built payload directory.
.DESCRIPTION
  scripts/build-windows-payload.ps1 makes the payload; the distribution workflow signs its files between the two.
  Inno Setup 6 is preinstalled on the windows-2025 runner image.
#>
param(
  [Parameter(Mandatory)][string]$Payload,
  [Parameter(Mandatory)][string]$Version,
  [Parameter(Mandatory)][string]$Output,
  # Appended to the installer's file name: "-unsigned" names a build that carries no signature.
  [string]$Suffix = '',
  # Has ISCC sign the installer and the uninstaller it embeds through scripts/sign-windows.ps1, which skips when no
  # certificate is configured.
  [switch]$Sign
)
$ErrorActionPreference = 'Stop'
if ($Version -notmatch '^[0-9]+(\.[0-9]+){1,3}$') { throw "Version '$Version' is not a dotted number." }
$compiler = Join-Path ${env:ProgramFiles(x86)} 'Inno Setup 6\ISCC.exe'
if (-not (Test-Path $compiler)) { throw "Inno Setup 6 is not installed: $compiler is missing." }
$script = Resolve-Path (Join-Path $PSScriptRoot '..\windows\installer\AgentQueue.iss')
New-Item -ItemType Directory -Force -Path $Output | Out-Null
$Payload = Resolve-Path $Payload
$Output = Resolve-Path $Output
$arguments = @("/DVersion=$Version", "/DPublish=$Payload", "/DOutputDir=$Output", "/DSuffix=$Suffix")
# Signing is wired in only when a certificate is configured, as in sign-windows.ps1; without one the build is unsigned.
if ($Sign -and -not [string]::IsNullOrWhiteSpace($env:WINDOWS_SIGNING_THUMBPRINT)) {
  $signer = Resolve-Path (Join-Path $PSScriptRoot 'sign-windows.ps1')
  $arguments += '/DSigned=1', "/Saqsign=pwsh -NoProfile -NonInteractive -File `$q$signer`$q `$f"
}
# ISCC takes $q for a quotation mark inside a /S command, and $f for the quoted file it signs.
Write-Host "ISCC: $($arguments -join ' ')"
& $compiler @arguments $script | Out-Host # the compile log must show even when this script's output is captured
if ($LASTEXITCODE -ne 0) { throw "ISCC exited with $LASTEXITCODE." }
$setup = Join-Path $Output "Agent-Queue-Setup-$Version-x64$Suffix.exe"
if (-not (Test-Path $setup)) { throw "The installer was not produced: $setup." }
$setup # the last line of output, for callers that capture it
