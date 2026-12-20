<#
.SYNOPSIS
  Writes the winget manifest of one release from the template in packaging/winget.
.DESCRIPTION
  The template carries version 0.0.0, a placeholder URL and an all-zero hash. This script sets the three values, keeps
  everything else, and checks the result with `winget validate`. It downloads the installer from the URL and hashes
  what it got, so the hash is never typed in; -InstallerPath hashes a local file instead (the tests). It never submits anything: submitting a manifest to
  microsoft/winget-pkgs is the owner's step (docs/windows-signing.md).
#>
param(
  [string]$Winget = 'winget',
  [Parameter(Mandatory)][string]$Version,
  [Parameter(Mandatory)][string]$Url,
  [string]$InstallerPath,
  [Parameter(Mandatory)][string]$Output
)
$ErrorActionPreference = 'Stop'
if ($Version -notmatch '^[0-9]+(\.[0-9]+){1,3}$') { throw "Version '$Version' is not a dotted number." }
if ($Url -notmatch '^https://') { throw 'The installer URL must be https.' }
$downloaded = -not $InstallerPath
try {
  if ($downloaded) {
    $InstallerPath = Join-Path ([IO.Path]::GetTempPath()) ('aq-installer-' + [guid]::NewGuid().ToString('N') + '.exe')
    Invoke-WebRequest -Uri $Url -OutFile $InstallerPath
  }
  $Sha256 = (Get-FileHash -Algorithm SHA256 $InstallerPath).Hash
} finally {
  if ($downloaded -and $InstallerPath) { Remove-Item $InstallerPath -Force -ErrorAction SilentlyContinue }
}
$template = Resolve-Path (Join-Path $PSScriptRoot '..\packaging\winget')
New-Item -ItemType Directory -Force -Path $Output | Out-Null
foreach ($file in Get-ChildItem -Path $template -Filter '*.yaml') {
  $text = Get-Content -Raw $file.FullName
  $text = $text -replace '(?m)^PackageVersion: .*$', "PackageVersion: $Version"
  $text = $text -replace '(?m)^(\s*InstallerUrl: ).*$', "`${1}$Url"
  $text = $text -replace '(?m)^(\s*InstallerSha256: ).*$', "`${1}$($Sha256.ToUpperInvariant())"
  Set-Content -Path (Join-Path $Output $file.Name) -Value $text -NoNewline
}
& $Winget validate --manifest $Output
if ($LASTEXITCODE -ne 0) { throw "winget validate exited with $LASTEXITCODE." }
Write-Host "Manifest for $Version is in $Output."
