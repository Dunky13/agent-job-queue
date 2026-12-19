<#
.SYNOPSIS
  Authenticode-signs the given files with timestamping, when a signing certificate is configured.
.DESCRIPTION
  ADR 0015: an OV certificate whose key lives in the certificate authority's cloud signing service. The certificate
  must be usable from this machine through the authority's signing client, which registers it in the Windows
  certificate store; signtool then selects it by thumbprint. Configuration comes from the environment:
    WINDOWS_SIGNING_THUMBPRINT     SHA-1 thumbprint of that certificate. Absent: this script skips and exits 0.
    WINDOWS_SIGNING_TIMESTAMP_URL  RFC 3161 timestamp service of the authority (default: http://timestamp.digicert.com).
  Every signature is verified with `signtool verify /pa` before this script succeeds. docs/windows-signing.md lists
  the steps the owner takes to put the certificate in place.
#>
param([Parameter(Mandatory, ValueFromRemainingArguments)][string[]]$Path)
$ErrorActionPreference = 'Stop'

if ([string]::IsNullOrWhiteSpace($env:WINDOWS_SIGNING_THUMBPRINT)) {
  Write-Host '::notice title=Authenticode signing skipped::WINDOWS_SIGNING_THUMBPRINT is not set, so these files stay unsigned. See docs/windows-signing.md for the owner steps.'
  Write-Host "Not signed: $($Path -join ', ')"
  exit 0
}
$thumbprint = $env:WINDOWS_SIGNING_THUMBPRINT -replace '\s', ''
if ($thumbprint -notmatch '^[0-9A-Fa-f]{40}$') { throw 'WINDOWS_SIGNING_THUMBPRINT is not a SHA-1 thumbprint of 40 hexadecimal digits.' }
$timestamp = if ($env:WINDOWS_SIGNING_TIMESTAMP_URL) { $env:WINDOWS_SIGNING_TIMESTAMP_URL } else { 'http://timestamp.digicert.com' }

$signtool = Get-ChildItem -Path "${env:ProgramFiles(x86)}\Windows Kits\10\bin\*\x64\signtool.exe" -ErrorAction SilentlyContinue |
  Sort-Object { [version]$_.Directory.Parent.Name } -Descending | Select-Object -First 1
if (-not $signtool) { throw 'signtool.exe was not found in the Windows SDK.' }

foreach ($file in $Path) {
  if (-not (Test-Path $file)) { throw "Cannot sign ${file}: it does not exist." }
  & $signtool.FullName sign /fd SHA256 /td SHA256 /tr $timestamp /sha1 $thumbprint $file
  if ($LASTEXITCODE -ne 0) { throw "signtool sign failed for $file with exit code $LASTEXITCODE." }
  & $signtool.FullName verify /pa $file
  if ($LASTEXITCODE -ne 0) { throw "signtool verify /pa failed for $file with exit code $LASTEXITCODE." }
}
Write-Host "Signed and verified $($Path.Count) file(s)."
