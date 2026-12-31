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
  # The release version the helpers report (`agent-heavy version`); the repository's VERSION unless a release names one.
  [string]$Version = ((Get-Content -Raw (Join-Path (Join-Path $PSScriptRoot '..') 'VERSION')).Trim()),
  [switch]$StubApp,
  # A release build: the app is built as a published build, which is what lets it check for updates (ADR 0015). Without it the app is untracked and never contacts a feed.
  [switch]$Published,
  # The base64 Ed25519 key the app trusts for updates. Defaults to packaging/windows/update-public-key.txt, which the owner commits with the key (docs/windows-signing.md);
  # a published build without a key says so on its page and never contacts the feed.
  [string]$UpdatePublicKey = '',
  # Optional: another feed (an acceptance run against a local server), and the Authenticode subject the installer must be signed by.
  [string]$UpdateFeedUrl = '',
  [string]$UpdateSigner = ''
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
  $link = "-s -w -X github.com/Dunky13/agent-job-queue/internal/buildinfo.build=$Build -X github.com/Dunky13/agent-job-queue/internal/buildinfo.version=$Version"
  foreach ($program in 'agent-heavy', 'agent-remote') {
    Invoke-Native go @('build', '-p', '2', '-trimpath', "-ldflags=$link", '-o', (Join-Path $Output "$program.exe"), "./cmd/$program")
  }
  if ($StubApp) {
    Copy-Item (Join-Path $Output 'agent-heavy.exe') (Join-Path $Output 'AgentQueue.exe')
  } else {
    # The repository's global.json pins the SDK (scripts/check-windows-toolchain.ps1 checks it).
    $publish = @('publish', 'windows/AgentQueue/AgentQueue.csproj', '--configuration', 'Release', '--runtime', 'win-x64', '--self-contained', 'true', '-p:RestoreLockedMode=true', "-p:AgentQueueBuild=$Build", "-p:AgentQueueVersion=$Version")
    if ($Published) {
      $publicKeyFile = Join-Path $root 'packaging/windows/update-public-key.txt'
      if (-not $UpdatePublicKey -and (Test-Path $publicKeyFile)) { $UpdatePublicKey = (Get-Content -Raw $publicKeyFile).Trim() }
      if (-not $UpdatePublicKey) { Write-Host '::notice::This published build has no update key (packaging/windows/update-public-key.txt is not committed), so its About and updates page says it cannot update and it never contacts the feed.' }
      $publish += '-p:AgentQueuePublished=true'
      if ($UpdatePublicKey) { $publish += "-p:UpdatePublicKey=$UpdatePublicKey" }
      if ($UpdateFeedUrl) { $publish += "-p:UpdateFeedUrl=$UpdateFeedUrl" }
      if ($UpdateSigner) { $publish += "-p:UpdateSigner=$UpdateSigner" }
    }
    Invoke-Native dotnet ($publish + @('--output', $Output))
  }
} finally {
  Pop-Location
}
# The app's third-party notices (NetSparkle's MIT license among them) are installed beside it.
Copy-Item -LiteralPath (Join-Path $root 'THIRD-PARTY-NOTICES.md') -Destination (Join-Path $Output 'THIRD-PARTY-NOTICES.md')
$linked = (& (Join-Path $Output 'agent-heavy.exe') version --build).Trim()
if ($linked -ne "$Build") { throw "agent-heavy links build $linked, expected $Build." }
$report = (& (Join-Path $Output 'agent-heavy.exe') version --json) | ConvertFrom-Json
if ($report.version -ne $Version -or $report.build -ne $Build) { throw "agent-heavy reports version $($report.version) build $($report.build), expected $Version build $Build." }
Write-Host "Payload for build $Build is in $Output."
