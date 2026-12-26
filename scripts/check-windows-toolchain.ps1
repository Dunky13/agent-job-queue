<#
.SYNOPSIS
  Fails unless the installer toolchain on this machine is the one the packaging was written and tested against.
.DESCRIPTION
  A runner image update that changes Inno Setup, winget or the .NET SDK changes what ships, so the versions are pinned the
  way the Xcode version is: a new image fails here first, and the pin moves with a reviewed change. -SkipWinget is for jobs
  that only compile the installer.
#>
param(
  [switch]$SkipWinget,
  [switch]$SkipInno,
  # The .NET SDK the repository's global.json must resolve to.
  [string]$ExpectedDotnet
)
$ErrorActionPreference = 'Stop'
$expectedInno = '6.7.1'
# winget is not in the image readme; the windows-2025 label now resolves to the windows-2025-vs2026 image, which ships v1.30.320
# (docs/handoffs/ci-winget-pin-1.30.md). Move this with a reviewed change, as the .DESCRIPTION says.
$expectedWinget = '1.30.'

if (-not $SkipInno) {
$compiler = Join-Path ${env:ProgramFiles(x86)} 'Inno Setup 6\ISCC.exe'
if (-not (Test-Path $compiler)) { throw "Inno Setup 6 is missing from the runner image: $compiler" }
# The compiler reports its engine version while it compiles, so a trivial script asks it.
$probe = Join-Path ([IO.Path]::GetTempPath()) ('aq-iscc-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $probe | Out-Null
try {
  Set-Content -Path (Join-Path $probe 'probe.iss') -Value "[Setup]`nAppName=Probe`nAppVersion=1`nDefaultDirName={tmp}\probe`nOutputDir=$probe`nOutputBaseFilename=probe`nPrivilegesRequired=lowest"
  $report = (& $compiler (Join-Path $probe 'probe.iss') | Out-String)
  if ($LASTEXITCODE -ne 0) { throw "ISCC could not compile the probe script: $report" }
} finally {
  Remove-Item -Recurse -Force $probe -ErrorAction SilentlyContinue
}
if ($report -notmatch "Compiler engine version: Inno Setup $([regex]::Escape($expectedInno))") { throw "Expected Inno Setup $expectedInno, the compiler said: $(($report -split "`n" | Select-String 'version') -join ' ')" }
Write-Host "Inno Setup $expectedInno"
}

if (-not $SkipWinget) {
  $winget = (Get-Command winget -ErrorAction SilentlyContinue)
  if (-not $winget) { throw 'winget is missing from the runner image.' }
  $version = (& $winget.Source --version).Trim()
  if (-not $version.StartsWith("v$expectedWinget")) { throw "Expected winget v$expectedWinget*, found $version." }
  Write-Host "winget $version"
}

if ($ExpectedDotnet) {
  Push-Location (Join-Path $PSScriptRoot '..')
  try { $sdk = (& dotnet --version).Trim() } finally { Pop-Location }
  if ($sdk -ne $ExpectedDotnet) { throw "Expected .NET SDK $ExpectedDotnet from global.json, found $sdk." }
  Write-Host ".NET SDK $sdk"
}
