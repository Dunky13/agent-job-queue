<#
.SYNOPSIS
  Authenticode-signs the given files, and every unsigned program in the given directory, with timestamping, when a
  signing certificate is configured.
.DESCRIPTION
  ADR 0015: an OV certificate whose key lives in the certificate authority's cloud signing service. The certificate
  must be usable from this machine through the authority's signing client, which registers it in the Windows
  certificate store; signtool then selects it by thumbprint. Configuration comes from the environment:
    WINDOWS_SIGNING_THUMBPRINT     SHA-1 thumbprint of that certificate. Absent: this script skips and exits 0, unless
                                   WINDOWS_SIGNING_REQUIRED is "true", which makes a missing certificate an error.
    WINDOWS_SIGNING_TIMESTAMP_URL  RFC 3161 timestamp service of the authority (default: http://timestamp.digicert.com).
  One variable exists for the acceptance test, which signs with a throwaway self-signed certificate that chains to no
  trusted root:
    WINDOWS_SIGNING_TEST_UNTRUSTED "true" signs without a timestamp and skips `signtool verify /pa` and the checks that
                                   every signature is valid and timestamped, which such a certificate cannot satisfy.
  -Directory signs every .exe and .dll below it whose signature is not already valid (the runtime files Microsoft ships
  are). Every signature is verified with `signtool verify /pa` and must carry a countersignature timestamp, which `/pa`
  does not demand. When it runs under GitHub Actions it writes `signed=true` or `signed=false` to the step outputs, so
  the workflow can name an unsigned build as one. docs/windows-signing.md lists the steps the owner takes.
#>
param(
  [string[]]$Path = @(),
  [string]$Directory
)
$ErrorActionPreference = 'Stop'

function Write-Signed([bool]$Value) {
  if ($env:GITHUB_OUTPUT) { "signed=$($Value.ToString().ToLowerInvariant())" | Out-File -FilePath $env:GITHUB_OUTPUT -Append -Encoding utf8 }
}

if ([string]::IsNullOrWhiteSpace($env:WINDOWS_SIGNING_THUMBPRINT)) {
  if ($env:WINDOWS_SIGNING_REQUIRED -eq 'true') { throw 'WINDOWS_SIGNING_REQUIRED is true and WINDOWS_SIGNING_THUMBPRINT is not set.' }
  Write-Host '::notice title=Authenticode signing skipped::WINDOWS_SIGNING_THUMBPRINT is not set, so these files stay unsigned. See docs/windows-signing.md for the owner steps.'
  Write-Host "Not signed: $(($Path + @($Directory)) -join ', ')"
  Write-Signed $false
  exit 0
}
$thumbprint = $env:WINDOWS_SIGNING_THUMBPRINT -replace '\s', ''
if ($thumbprint -notmatch '^[0-9A-Fa-f]{40}$') { throw 'WINDOWS_SIGNING_THUMBPRINT is not a SHA-1 thumbprint of 40 hexadecimal digits.' }
$timestamp = if ($env:WINDOWS_SIGNING_TIMESTAMP_URL) { $env:WINDOWS_SIGNING_TIMESTAMP_URL } else { 'http://timestamp.digicert.com' }

$untrusted = $env:WINDOWS_SIGNING_TEST_UNTRUSTED -eq 'true'
$signtool = & {
  Get-ChildItem -Path "${env:ProgramFiles(x86)}\Windows Kits\10\bin\*\x64\signtool.exe" -ErrorAction SilentlyContinue |
    Sort-Object { [version]$_.Directory.Parent.Name } -Descending | Select-Object -First 1
}
if (-not $signtool) { throw 'signtool.exe was not found in the Windows SDK.' }

$files = @($Path)
if ($Directory) {
  $files += Get-ChildItem -Path $Directory -Recurse -File -Include '*.exe', '*.dll' |
    Where-Object { (Get-AuthenticodeSignature $_.FullName).Status -ne 'Valid' } | ForEach-Object { $_.FullName }
}
foreach ($file in $files) {
  if (-not (Test-Path $file)) { throw "Cannot sign ${file}: it does not exist." }
  if ($untrusted) {
    & $signtool.FullName sign /fd SHA256 /sha1 $thumbprint $file
  } else {
    & $signtool.FullName sign /fd SHA256 /td SHA256 /tr $timestamp /sha1 $thumbprint $file
  }
  if ($LASTEXITCODE -ne 0) { throw "signtool sign failed for $file with exit code $LASTEXITCODE." }
  if ($untrusted) { continue }
  & $signtool.FullName verify /pa $file
  if ($LASTEXITCODE -ne 0) { throw "signtool verify /pa failed for $file with exit code $LASTEXITCODE." }
  if (-not (Get-AuthenticodeSignature $file).TimeStamperCertificate) { throw "$file carries no timestamp: the signature would expire with the certificate." }
}
if ($Directory -and -not $untrusted) {
  $bad = @(Get-ChildItem -Path $Directory -Recurse -File -Include '*.exe', '*.dll' | Where-Object { (Get-AuthenticodeSignature $_.FullName).Status -ne 'Valid' })
  if ($bad) { throw "These programs are still not validly signed: $($bad.FullName -join ', ')" }
}
if ($untrusted) { Write-Host "Signed $($files.Count) file(s) with an untrusted test certificate; not verified." } else { Write-Host "Signed and verified $($files.Count) file(s)." }
Write-Signed $true
