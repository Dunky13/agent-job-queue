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
  [Parameter(Mandatory)][string]$Output
)
$ErrorActionPreference = 'Stop'
if ($Version -notmatch '^[0-9]+(\.[0-9]+){1,3}$') { throw "Version '$Version' is not a dotted number." }
$compiler = Join-Path ${env:ProgramFiles(x86)} 'Inno Setup 6\ISCC.exe'
if (-not (Test-Path $compiler)) { throw "Inno Setup 6 is not installed: $compiler is missing." }
$script = Resolve-Path (Join-Path $PSScriptRoot '..\windows\installer\AgentQueue.iss')
New-Item -ItemType Directory -Force -Path $Output | Out-Null
$Payload = Resolve-Path $Payload
$Output = Resolve-Path $Output
& $compiler "/DVersion=$Version" "/DPublish=$Payload" "/DOutputDir=$Output" $script
if ($LASTEXITCODE -ne 0) { throw "ISCC exited with $LASTEXITCODE." }
$setup = Join-Path $Output "Agent-Queue-Setup-$Version-x64.exe"
if (-not (Test-Path $setup)) { throw "The installer was not produced: $setup." }
$setup # the last line of output, for callers that capture it
