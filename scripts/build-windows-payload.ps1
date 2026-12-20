<#
.SYNOPSIS
  Builds what the Windows installer carries: the self-contained app and the two Go helpers, in one directory.
.DESCRIPTION
  ADR 0015 puts AgentQueue.exe, agent-heavy.exe and agent-remote.exe side by side. The Go binaries and the app carry
  the same build number, so `agent-heavy version --build` and the app's assembly metadata agree (ADR 0014).
  -StubApp skips the .NET publish and puts a copy of agent-heavy.exe where AgentQueue.exe goes; the installer
  acceptance uses it for the older version it updates from, which needs no real app.
#>
param(
  [Parameter(Mandatory)][string]$Output,
  [Parameter(Mandatory)][int]$Build,
  [switch]$StubApp
)
$ErrorActionPreference = 'Stop'
$root = Resolve-Path (Join-Path $PSScriptRoot '..')
New-Item -ItemType Directory -Force -Path $Output | Out-Null
$Output = Resolve-Path $Output

function Invoke-Native {
  param([Parameter(Mandatory)][string]$Command, [string[]]$Arguments)
  & $Command @Arguments
  if ($LASTEXITCODE -ne 0) { throw "$Command exited with $LASTEXITCODE." }
}

Push-Location $root
try {
  $link = "-s -w -X github.com/Dunky13/agent-job-queue/internal/buildinfo.build=$Build"
  foreach ($program in 'agent-heavy', 'agent-remote') {
    Invoke-Native go @('build', '-p', '2', '-trimpath', "-ldflags=$link", '-o', (Join-Path $Output "$program.exe"), "./cmd/$program")
  }
  if ($StubApp) {
    Copy-Item (Join-Path $Output 'agent-heavy.exe') (Join-Path $Output 'AgentQueue.exe')
  } else {
    # From windows/, so its global.json picks the SDK; from the repository root the newest installed SDK would build it.
    Push-Location (Join-Path $root 'windows')
    try {
      Invoke-Native dotnet @('publish', 'AgentQueue/AgentQueue.csproj', '--configuration', 'Release', '--runtime', 'win-x64', '--self-contained', 'true', '-p:RestoreLockedMode=true', "-p:AgentQueueBuild=$Build", '--output', $Output)
    } finally {
      Pop-Location
    }
  }
} finally {
  Pop-Location
}
$linked = (& (Join-Path $Output 'agent-heavy.exe') version --build).Trim()
if ($linked -ne "$Build") { throw "agent-heavy links build $linked, expected $Build." }
Write-Host "Payload for build $Build is in $Output."
