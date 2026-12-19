<#
.SYNOPSIS
  Validates the winget manifest template and a manifest filled in for a release, with the real `winget validate`.
.DESCRIPTION
  The windows-2025 runner image has no winget client. This installs the pinned App Installer bundle (a release of
  microsoft/winget-cli, checked against the SHA-256 the release publishes) when `winget` is missing. Nothing is
  submitted anywhere.
#>
param([Parameter(Mandatory)][string]$Output)
$ErrorActionPreference = 'Stop'
New-Item -ItemType Directory -Force -Path $Output | Out-Null
$Output = (Resolve-Path $Output).Path

# winget-cli v1.30.320 and the SHA-256 digests GitHub shows for its assets.
$release = 'https://github.com/microsoft/winget-cli/releases/download/v1.30.320'
$bundle = @{ Name = 'Microsoft.DesktopAppInstaller_8wekyb3d8bbwe.msixbundle'; Sha256 = 'b2e5161a4e767b18965712a709ddb1b9c01e277a315deb0e125637fa2e627a3c' }
$dependencies = @{ Name = 'DesktopAppInstaller_Dependencies.zip'; Sha256 = '30201a7a84d2204ec2f22729794f86f726cde5c6f33437d1e54a2bc113b500a0' }

function Get-Verified($Asset) {
  $path = Join-Path $Output $Asset.Name
  Invoke-WebRequest -Uri "$release/$($Asset.Name)" -OutFile $path
  $actual = (Get-FileHash -Algorithm SHA256 $path).Hash
  if ($actual -ne $Asset.Sha256.ToUpperInvariant()) { throw "$($Asset.Name) has SHA-256 $actual, not the pinned $($Asset.Sha256)." }
  return $path
}

function Find-Winget {
  $command = Get-Command winget -ErrorAction SilentlyContinue
  if ($command) { return $command.Source }
  $package = Get-AppxPackage -Name Microsoft.DesktopAppInstaller -ErrorAction SilentlyContinue | Select-Object -First 1
  if ($package) { return Join-Path $package.InstallLocation 'winget.exe' }
  return $null
}

$winget = Find-Winget
if (-not $winget) {
  Write-Host 'No winget client on this machine: installing the pinned App Installer.'
  $bundlePath = Get-Verified $bundle
  $zip = Get-Verified $dependencies
  $folder = Join-Path $Output 'dependencies'
  Expand-Archive -Path $zip -DestinationPath $folder -Force
  $required = @(Get-ChildItem -Path (Join-Path $folder 'x64') -Filter '*.appx' | ForEach-Object { $_.FullName })
  Add-AppxPackage -Path $bundlePath -DependencyPath $required
  $winget = Find-Winget
  if (-not $winget -or -not (Test-Path $winget)) { throw 'winget is still missing after installing the App Installer.' }
}
Write-Host "winget: $winget ($(& $winget --version))"

function Invoke-Validate([string]$Directory) {
  & $winget validate --manifest $Directory | Out-Host
  return $LASTEXITCODE
}

$template = Resolve-Path (Join-Path $PSScriptRoot '..\packaging\winget')
if ((Invoke-Validate $template) -ne 0) { throw 'The committed manifest template does not validate.' }
Write-Host 'The template validates.'

# A manifest filled in for a release, as the delivery step writes it.
$filled = Join-Path $Output 'release'
$hash = (Get-FileHash -Algorithm SHA256 -InputStream ([IO.MemoryStream]::new([Text.Encoding]::UTF8.GetBytes('installer')))).Hash
& (Join-Path $PSScriptRoot 'winget-manifest.ps1') -Winget $winget -Version '1.2.3' -Url 'https://github.com/Dunky13/agent-job-queue/releases/download/v1.2.3/Agent-Queue-Setup-1.2.3-x64.exe' -Sha256 $hash -Output $filled
$installer = Get-Content -Raw (Join-Path $filled 'Dunky13.AgentQueue.installer.yaml')
if ($installer -notmatch 'PackageVersion: 1\.2\.3' -or $installer -notmatch [regex]::Escape($hash)) { throw 'The filled manifest does not carry the version and hash.' }

# A deliberately broken manifest must fail, or the check proves nothing.
$broken = Join-Path $Output 'broken'
Copy-Item -Recurse $filled $broken
$file = Join-Path $broken 'Dunky13.AgentQueue.installer.yaml'
(Get-Content -Raw $file) -replace 'Architecture: x64', 'Architecture: sparc' | Set-Content -NoNewline $file
if ((Invoke-Validate $broken) -eq 0) { throw 'winget validate accepted a manifest with an unknown architecture.' }
Write-Host 'A broken manifest is refused.'
exit 0
