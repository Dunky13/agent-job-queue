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
# The recorded running job started a moment before the capture: pin the clock 95 seconds after its start, so the
# elapsed time matches the Mac's capture of the same fixture ("1m 35s") instead of growing with the fixture's age.
$recorded = Get-Content -Raw $fixture | ConvertFrom-Json
$started = [datetimeoffset]::Parse(($recorded.jobs | Where-Object { $_.list -eq 'running' } | Select-Object -First 1).startedAt, [System.Globalization.CultureInfo]::InvariantCulture)
$fixedNow = $started.AddSeconds(95).ToString('o')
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
  $process = Start-Process -FilePath $exe -ArgumentList (@('--status-fixture', $fixture, '--smoke-report', $report, '--fixed-now', $fixedNow) + $Arguments) -PassThru
  try {
    $deadline = (Get-Date).AddSeconds(90)
    while (-not (Test-Path $report)) {
      if ($process.HasExited) { throw "${Name}: the app exited with code $($process.ExitCode) before its report." }
      if ((Get-Date) -gt $deadline) { throw "${Name}: no report within 90 seconds." }
      Start-Sleep -Milliseconds 500
    }
    $result = Get-Content -Raw $report | ConvertFrom-Json
    Write-Host "$Name report: $(Get-Content -Raw $report)"
    function Assert-That([bool]$Condition, [string]$Message) { if (-not $Condition) { throw "${Name}: $Message`n$(Get-Content -Raw $report)" } }
    Assert-That ($result.window -eq 'Agent Queue') "window title is '$($result.window)'."
    Assert-That ($result.pages -eq 9) "$($result.pages) pages, expected 9."
    Assert-That ($result.navigationItems -eq 9) "$($result.navigationItems) navigation items, expected 9."
    Assert-That ([bool]$result.trayIconAdded) 'Windows did not accept the notification-area icon.'
    Assert-That ($null -ne $result.trayIconBounds) 'the shell never placed the notification-area icon.'
    Assert-That (-not $result.error) "the app reported an error: $($result.error)"
    Assert-That (-not $result.errorBarOpen) 'the Queue page shows an error.'
    Assert-That ($result.queueStatusWord -eq 'Running' -and $result.jobs -eq 3) 'the Queue page did not read the fixture.'
    Assert-That ($result.renderedRows -eq 3) "the Queue page drew $($result.renderedRows) job rows, expected 3."
    if ($Dialog) { Assert-That ($result.openPopups -ge 1) 'the confirmation dialog is not open.' }
    if ($Revisit) {
      Assert-That ($result.queueLoads -ge 2 -and [bool]$result.queueListening) "the Queue page is not listening after leaving and returning (loads $($result.queueLoads))."
      $update = $result.inPlaceUpdate
      Assert-That ($null -ne $update) 'the in-place update proof did not run.'
      Assert-That ([bool]$update.Acquired) 'a row button could not take the keyboard focus, so the focus proof proves nothing.'
      Assert-That ([bool]$update.SameRows) 'a status update replaced a row view.'
      Assert-That ([bool]$update.FocusKept) 'a status update moved the keyboard focus off its control.'
      Assert-That ([bool]$update.Updated) 'a status update did not change the other row.'
      $moves = $result.reorder
      Assert-That ($null -ne $moves) 'the reorder proof did not run.'
      Assert-That ([bool]$moves.Swapped) 'swapping two waiting jobs did not reorder the same row views.'
      Assert-That ([bool]$moves.Promoted) 'promoting a waiting job to Running did not move its row.'
      Assert-That ([bool]$moves.Removed) 'removing a waiting job did not remove its row.'
      Assert-That ([bool]$moves.Restored) 'the page did not return to the recorded status.'
      $tick = $result.elapsedTick
      Assert-That ($null -ne $tick) 'the elapsed-time proof did not run.'
      Assert-That ([bool]$tick.Ticked) 'a running job''s elapsed time did not advance when the clock did.'
      Assert-That ([bool]$tick.Restored) 'the elapsed time did not return when the clock did.'
      $names = @($moves.RowNames -split '\|')
      Assert-That ($names.Count -eq 3 -and -not ($names | Where-Object { [string]::IsNullOrWhiteSpace($_) })) "rows have no accessible name: '$($moves.RowNames)'."
      Assert-That ($names -contains 'Build API and run unit tests, Running') "the running row's name is not its title and status word: '$($moves.RowNames)'."
    }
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
