# Launches the published Windows app against the recorded status fixture, checks that its window and
# notification-area icon exist, and captures the window in light and dark for the evidence artifacts.
# The app writes a report once its first read has finished and the shell has placed the icon; this script
# reads it, so the check covers the real process and not a stand-in.
param(
  [Parameter(Mandatory)][string]$Publish,
  [Parameter(Mandatory)][string]$Output
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$root = Resolve-Path (Join-Path $PSScriptRoot '..')
$fixture = Join-Path $root 'docs/screenshots/native-fixture.json'
$exe = Join-Path (Resolve-Path $Publish) 'AgentQueue.exe'
New-Item -ItemType Directory -Force -Path $Output | Out-Null
$Output = Resolve-Path $Output

Add-Type -AssemblyName System.Drawing
Add-Type -AssemblyName System.Windows.Forms
Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class Native {
  [StructLayout(LayoutKind.Sequential)] public struct RECT { public int Left, Top, Right, Bottom; }
  [DllImport("dwmapi.dll")] public static extern int DwmGetWindowAttribute(IntPtr hwnd, int attribute, out RECT rect, int size);
  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr hwnd);
}
'@

Write-Host ('explorer processes: ' + @(Get-Process explorer -ErrorAction SilentlyContinue).Count)

# A failed check still captures whatever is on screen, so the artifact shows what the app drew.
function Save-Screen([string]$Name) {
  $bounds = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
  $bitmap = New-Object System.Drawing.Bitmap $bounds.Width, $bounds.Height
  try {
    $graphics = [System.Drawing.Graphics]::FromImage($bitmap)
    $graphics.CopyFromScreen($bounds.Location, [System.Drawing.Point]::Empty, $bounds.Size)
    $graphics.Dispose()
    $bitmap.Save((Join-Path $Output "$Name-failed.png"), [System.Drawing.Imaging.ImageFormat]::Png)
  } finally { $bitmap.Dispose() }
}

function Invoke-Case([string]$Name, [string[]]$Arguments, [bool]$Dialog, [bool]$Revisit = $false) {
  $report = Join-Path $Output "$Name.json"
  Remove-Item -ErrorAction SilentlyContinue $report
  $process = Start-Process -FilePath $exe -ArgumentList (@('--status-fixture', $fixture, '--smoke-report', $report) + $Arguments) -PassThru
  try {
    $deadline = (Get-Date).AddSeconds(90)
    while (-not (Test-Path $report)) {
      if ($process.HasExited) { throw "${Name}: the app exited with code $($process.ExitCode) before its report." }
      if ((Get-Date) -gt $deadline) { throw "${Name}: no report within 90 seconds." }
      Start-Sleep -Milliseconds 500
    }
    $result = Get-Content -Raw $report | ConvertFrom-Json
    Write-Host "$Name report: $(Get-Content -Raw $report)"
    if ($result.window -ne 'Agent Queue') { throw "${Name}: window title is '$($result.window)'." }
    if ($result.pages -ne 9) { throw "${Name}: $($result.pages) pages, expected 9." }
    if (-not $result.trayIconAdded) { throw "${Name}: Windows did not accept the notification-area icon." }
    if ($null -eq $result.trayIconBounds) { throw "${Name}: the shell never placed the notification-area icon." }
    if ($result.error) { throw "${Name}: the app reported an error: $($result.error)" }
    if ($result.queueStatusWord -ne 'Running' -or $result.jobs -ne 3) { throw "${Name}: the Queue page did not read the fixture." }
    if ($Dialog -and $result.openPopups -lt 1) { throw "${Name}: the confirmation dialog is not open." }
    $process.Refresh()
    if ($process.HasExited) { throw "${Name}: the app exited." }
    if ($process.MainWindowHandle -eq 0) { throw "${Name}: the app has no main window." }
    [void][Native]::SetForegroundWindow($process.MainWindowHandle)
    $rect = New-Object Native+RECT
    $status = [Native]::DwmGetWindowAttribute($process.MainWindowHandle, 9, [ref]$rect, [System.Runtime.InteropServices.Marshal]::SizeOf($rect))
    if ($status -ne 0) { throw "${Name}: could not read the window bounds (HRESULT $status)." }
    $width = $rect.Right - $rect.Left
    $height = $rect.Bottom - $rect.Top
    $bitmap = New-Object System.Drawing.Bitmap $width, $height
    try {
      $graphics = [System.Drawing.Graphics]::FromImage($bitmap)
      $graphics.CopyFromScreen($rect.Left, $rect.Top, 0, 0, $bitmap.Size)
      $graphics.Dispose()
      $bitmap.Save((Join-Path $Output "$Name.png"), [System.Drawing.Imaging.ImageFormat]::Png)
    } finally { $bitmap.Dispose() }
  } catch {
    Save-Screen $Name
    throw
  } finally {
    if (-not $process.HasExited) { Stop-Process -Id $process.Id -Force; $process.WaitForExit() }
  }
}

foreach ($theme in 'light', 'dark') {
  Invoke-Case "queue-$theme" @('--theme', $theme, '--revisit') $false $true
  Invoke-Case "start-now-$theme" @('--theme', $theme, '--confirm', 'start') $true
}
Write-Host "Launch checks passed; evidence in $Output."
