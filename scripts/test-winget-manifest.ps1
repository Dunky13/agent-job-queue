<#
.SYNOPSIS
  Validates the winget manifest template and a manifest filled in for a release, with the real `winget validate`.
.DESCRIPTION
  The windows-2025 runner image ships a winget client. Nothing is submitted anywhere.
#>
param([Parameter(Mandatory)][string]$Output)
$ErrorActionPreference = 'Stop'
New-Item -ItemType Directory -Force -Path $Output | Out-Null
$Output = (Resolve-Path $Output).Path

function Find-Winget {
  $command = Get-Command winget -ErrorAction SilentlyContinue
  if ($command) { return $command.Source }
  $package = Get-AppxPackage -Name Microsoft.DesktopAppInstaller -ErrorAction SilentlyContinue | Select-Object -First 1
  if ($package) { return Join-Path $package.InstallLocation 'winget.exe' }
  return $null
}

$winget = Find-Winget
if (-not $winget) { throw 'There is no winget client on this machine; the windows-2025 image ships one.' }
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
$installerFile = Join-Path $Output 'installer.exe'
Set-Content -Path $installerFile -Value 'installer'
$hash = (Get-FileHash -Algorithm SHA256 $installerFile).Hash
& (Join-Path $PSScriptRoot 'winget-manifest.ps1') -Winget $winget -Version '1.2.3' -Url 'https://github.com/Dunky13/agent-job-queue/releases/download/v1.2.3/Agent-Queue-Setup-1.2.3-x64.exe' -InstallerPath $installerFile -Output $filled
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
