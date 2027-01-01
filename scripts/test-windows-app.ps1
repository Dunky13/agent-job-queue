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
# The Mac's capture shifts the recorded times to the moment it runs (queue-tool shift-fixture); this run does the same, so the
# dates in the detail are the same day's, and pins the culture, so both read "Dec 20, 2026 at 3:04:05 PM".
$shifted = Join-Path ([System.IO.Path]::GetTempPath()) "native-fixture-$PID.json"
$text = Get-Content -Raw $fixture
$updated = [datetimeoffset]::Parse(([regex]::Match($text, '"updatedAt":\s*"([^"]+)"')).Groups[1].Value, [System.Globalization.CultureInfo]::InvariantCulture)
$offset = [datetimeoffset]::UtcNow - $updated
$text = [regex]::Replace($text, '"(submittedAt|startedAt|finishedAt|updatedAt)":\s*"([^"]+)"', {
    param($m)
    $moment = [datetimeoffset]::Parse($m.Groups[2].Value, [System.Globalization.CultureInfo]::InvariantCulture) + $offset
    '"' + $m.Groups[1].Value + '": "' + $moment.ToUniversalTime().ToString('o') + '"'
  })
[System.IO.File]::WriteAllText($shifted, $text)
$fixture = $shifted
$recorded = Get-Content -Raw $fixture | ConvertFrom-Json
$started = [datetimeoffset]::Parse(($recorded.jobs | Where-Object { $_.list -eq 'running' } | Select-Object -First 1).startedAt, [System.Globalization.CultureInfo]::InvariantCulture)
$fixedNow = $started.AddSeconds(95).ToString('o')
# The System page and the Queue page's meters read the status Go writes for a Windows host (native/tests/fixtures/status-windows.json, pinned
# by TestStatusContractGolden), shifted to today the same way, with its own clock pin, and the advice Go writes (learning-advice.json).
$windowsShifted = Join-Path ([System.IO.Path]::GetTempPath()) "status-windows-$PID.json"
$windowsText = Get-Content -Raw (Join-Path $root 'native/tests/fixtures/status-windows.json')
$windowsUpdated = [datetimeoffset]::Parse(([regex]::Match($windowsText, '"updatedAt":\s*"([^"]+)"')).Groups[1].Value, [System.Globalization.CultureInfo]::InvariantCulture)
$windowsOffset = [datetimeoffset]::UtcNow - $windowsUpdated
$windowsText = [regex]::Replace($windowsText, '"(submittedAt|startedAt|finishedAt|updatedAt)":\s*"([^"]+)"', {
    param($m)
    $moment = [datetimeoffset]::Parse($m.Groups[2].Value, [System.Globalization.CultureInfo]::InvariantCulture) + $windowsOffset
    '"' + $m.Groups[1].Value + '": "' + $moment.ToUniversalTime().ToString('o') + '"'
  })
[System.IO.File]::WriteAllText($windowsShifted, $windowsText)
$windowsRecorded = Get-Content -Raw $windowsShifted | ConvertFrom-Json
$windowsStarted = [datetimeoffset]::Parse(($windowsRecorded.jobs | Where-Object { $_.list -eq 'running' } | Select-Object -First 1).startedAt, [System.Globalization.CultureInfo]::InvariantCulture)
$windowsNow = $windowsStarted.AddSeconds(95).ToString('o')
$advice = Join-Path $root 'native/tests/fixtures/learning-advice.json'
# The Scheduling page reads the headroom Go writes (learning-settings.json), and the Queue page's advice hint shows while the advice is about the
# limit the queue has: Go's advice is about a limit of 2, so that capture reads the same recorded status with its limit at 2.
$settings = Join-Path $root 'native/tests/fixtures/learning-settings.json'
# The Learning page reads the groups and the group Go writes (learning-catalog.json, learning-empty-catalog.json, learning-detail.json and, for a group with parameters and
# more workloads than a page, learning-significance.json, pinned by TestLearningContractGolden).
$learningCatalog = Join-Path $root 'native/tests/fixtures/learning-catalog.json'
$learningEmpty = Join-Path $root 'native/tests/fixtures/learning-empty-catalog.json'
$learningDetail = Join-Path $root 'native/tests/fixtures/learning-detail.json'
$learningSignificance = Join-Path $root 'native/tests/fixtures/learning-significance.json'
$learningSignificantGroup = (Get-Content -Raw $learningSignificance | ConvertFrom-Json).profile.id
# The Agents page reads the agents Go writes on Windows (agents-status-windows.json, and agents-status-registry-error-windows.json with a runner registry
# that Go cannot load), pinned by TestWindowsIntegrationContractGolden.
$agents = Join-Path $root 'native/tests/fixtures/agents-status-windows.json'
$agentsError = Join-Path $root 'native/tests/fixtures/agents-status-registry-error-windows.json'
# An injected failure of the first read (the CLI cannot be started, or exits with a message): Go answers `agents status` for every account, so there is no
# real refusal of the whole read to record. The page must tell the sentence once and offer only Refresh.
$agentsFailure = 'agent-heavy: the agents command could not be started'
$windowsLimit2 = Join-Path ([System.IO.Path]::GetTempPath()) "status-windows-limit2-$PID.json"
# The quick panel's failed row needs a queue that has failed jobs lately: the same recorded queue with two.
$windowsFailures = Join-Path ([System.IO.Path]::GetTempPath()) "status-windows-failures-$PID.json"
[System.IO.File]::WriteAllText($windowsFailures, [regex]::Replace($windowsText, '("recentFailures":\s*)0', '${1}2'))
[System.IO.File]::WriteAllText($windowsLimit2, [regex]::Replace($windowsText, '(?m)^(\s*"limit":\s*)1,', '${1}2,'))
New-Item -ItemType Directory -Force -Path $Output | Out-Null
$Output = Resolve-Path $Output

Add-Type -AssemblyName System.Drawing
Add-Type -AssemblyName System.Windows.Forms
Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class Menus { [DllImport("user32.dll", CharSet = CharSet.Unicode)] public static extern IntPtr FindWindowW(string className, string windowName); }
'@
Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class Native {
  [StructLayout(LayoutKind.Sequential)] public struct RECT { public int Left, Top, Right, Bottom; }
  [DllImport("dwmapi.dll")] public static extern int DwmGetWindowAttribute(IntPtr hwnd, int attribute, out RECT rect, int size);
  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr hwnd);
}
'@

# What a captured frame is made of: the share of the most common colour, and every pixel (the script hashes them). A window that has not drawn yet
# is one colour (black or white, 99.5 % of the frame with its caption buttons); a drawn page is under 72 % of one colour. A window that is
# fading in keeps that share, so only its pixels still changing from one frame to the next show it.
# The assemblies that hold the drawing types where this PowerShell runs: System.Drawing.Common and System.Drawing.Primitives on
# PowerShell 7 (.NET), System.Drawing on Windows PowerShell. They are compiled here, before any app is launched.
$drawing = @([System.Drawing.Bitmap].Assembly.Location, [System.Drawing.Rectangle].Assembly.Location) | Select-Object -Unique
Add-Type -ReferencedAssemblies $drawing -TypeDefinition @'
using System;
using System.Drawing;
using System.Drawing.Imaging;
public static class Frames {
  public static byte[] Pixels(Bitmap bitmap) {
    var data = bitmap.LockBits(new Rectangle(0, 0, bitmap.Width, bitmap.Height), ImageLockMode.ReadOnly, PixelFormat.Format32bppArgb);
    try {
      var bytes = new byte[data.Stride * data.Height];
      System.Runtime.InteropServices.Marshal.Copy(data.Scan0, bytes, 0, bytes.Length);
      return bytes;
    } finally { bitmap.UnlockBits(data); }
  }
  // The share of the most common colour inside a rectangle of the bitmap (clipped to it); 1 when nothing of it is inside, so a part that is not there is never drawn.
  public static double DominantShareIn(Bitmap bitmap, int x, int y, int width, int height) {
    var left = Math.Max(0, x); var top = Math.Max(0, y);
    var right = Math.Min(bitmap.Width, x + width); var bottom = Math.Min(bitmap.Height, y + height);
    if (right <= left || bottom <= top) return 1.0;
    var bytes = Pixels(bitmap);
    var stride = bytes.Length / bitmap.Height;
    var keys = new int[(right - left) * (bottom - top)];
    var n = 0;
    for (var row = top; row < bottom; row++)
      for (var column = left; column < right; column++) { var i = row * stride + column * 4; keys[n++] = bytes[i] | (bytes[i + 1] << 8) | (bytes[i + 2] << 16); }
    Array.Sort(keys);
    var best = 0;
    for (int start = 0, i = 1; i <= keys.Length; i++) {
      if (i == keys.Length || keys[i] != keys[start]) { if (i - start > best) best = i - start; start = i; }
    }
    return (double)best / keys.Length;
  }
  public static double DominantShare(Bitmap bitmap) {
    var bytes = Pixels(bitmap);
    var keys = new int[bytes.Length / 4];
    for (var i = 0; i < keys.Length; i++) keys[i] = bytes[i * 4] | (bytes[i * 4 + 1] << 8) | (bytes[i * 4 + 2] << 16);
    Array.Sort(keys);
    var best = 0;
    for (int start = 0, i = 1; i <= keys.Length; i++) {
      if (i == keys.Length || keys[i] != keys[start]) { if (i - start > best) best = i - start; start = i; }
    }
    return (double)best / keys.Length;
  }
}
'@

Write-Host ('explorer processes: ' + @(Get-Process explorer -ErrorAction SilentlyContinue).Count)

# A failed check still captures whatever is on screen, so the artifact shows what the app drew.
function Wait-Until([scriptblock]$Condition, [int]$Seconds, [string]$Failure) {
  $deadline = (Get-Date).AddSeconds($Seconds)
  while (-not (& $Condition)) {
    if ((Get-Date) -gt $deadline) { throw $Failure }
    Start-Sleep -Milliseconds 200
  }
}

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

# A capture is saved only once it is a drawn page and has stopped changing. Two things are checked, each for a different failure: the
# share of the most common colour catches a window that has not drawn yet (blank), and the same pixels twice running catches one that is
# still changing (a half faded window keeps its colour share, so only its pixels moving betray it). The app also shows its window
# without the show animation in this mode, so the fade does not happen at all. A frame equal to another case's saved frame is not settled
# either. Whatever the window is still doing is watched, not waited for by a fixed time; it fails, naming the case, when it never settles.
$MaxDominantShare = 0.9
# A page that is mostly one colour by design (the all-good setup page) proves it is drawn another way: the parts the report says are on screen, each with real bounds,
# are not one colour inside them (text and a button's edge are drawn there; a blank window is one colour everywhere). No part may be more than this much one colour.
$MaxPartShare = 0.98
$savedFrames = @{}
function Test-Settled([double]$Share, [string]$Hash, [string]$Previous, [hashtable]$Saved, [bool]$PartsDrawn = $false) {
  return ($Share -le $MaxDominantShare -or $PartsDrawn) -and $Hash -eq $Previous -and -not $Saved.ContainsKey($Hash)
}

# Whether every part is drawn inside the bitmap: there are parts, each has a real size, and none is one colour. A bitmap with no parts proves nothing.
function Test-PartsDrawn($Bitmap, $Parts) {
  $list = @($Parts | Where-Object { $null -ne $_ })
  if ($list.Count -eq 0) { return $false }
  foreach ($part in $list) {
    if ($part.width -le 0 -or $part.height -le 0) { return $false }
    if ([Frames]::DominantShareIn($Bitmap, $part.x, $part.y, $part.width, $part.height) -gt $MaxPartShare) { return $false }
  }
  return $true
}

# Polls frames from $Grab (which returns a bitmap the caller disposes) until one has settled, saves it, and says how many it took. $CapturedBy names the case
# whose picture this one's end state is on purpose: the frame must still be drawn and unchanging, and is then neither saved nor compared with the saved ones.
function Save-Settled([string]$Name, [scriptblock]$Grab, $Parts = @(), [string]$CapturedBy = '') {
  # An `if` that finds no parts hands back $null, not an empty list: a missing part is no part.
  $Parts = @($Parts | Where-Object { $null -ne $_ })
  $deadline = (Get-Date).AddSeconds(30)
  $previous = $null
  $share = 1.0
  $frames = 0
  $sha = [System.Security.Cryptography.SHA256]::Create()
  try {
    while ($true) {
      $bitmap = & $Grab
      try {
        $hash = [BitConverter]::ToString($sha.ComputeHash([Frames]::Pixels($bitmap)))
        $share = [Frames]::DominantShare($bitmap)
        $frames++
        $partsDrawn = Test-PartsDrawn $bitmap $Parts
        if (Test-Settled $share $hash $previous $(if ($CapturedBy) { @{} } else { $savedFrames }) $partsDrawn) {
          if ($CapturedBy) {
            Write-Host "${Name}: drawn; the page in this state is captured by '$CapturedBy'."
            return
          }
          $savedFrames[$hash] = $Name
          $bitmap.Save((Join-Path $Output "$Name.png"), [System.Drawing.Imaging.ImageFormat]::Png)
          Write-Host ('{0}: saved after {1} frames, dominant colour {2:P1}' -f $Name, $frames, $share)
          return
        }
        if ((Get-Date) -gt $deadline) {
          # Named apart from the whole-screen frame the failure handler saves.
          $bitmap.Save((Join-Path $Output "$Name-unsettled.png"), [System.Drawing.Imaging.ImageFormat]::Png)
          $why = if ($savedFrames.ContainsKey($hash)) { "it is pixel for pixel the frame saved for '$($savedFrames[$hash])'" }
                 elseif (@($Parts).Count -gt 0 -and -not $partsDrawn) { "a part the page reports is not drawn (one colour covers more than {0:P0} of it): $((@($Parts) | ForEach-Object { $_.name }) -join ', ')" -f $MaxPartShare }
                 elseif ($share -gt $MaxDominantShare) { "one colour covers {0:P1} of it (at most {1:P0} is a page)" -f $share, $MaxDominantShare }
                 else { 'it was still changing' }
          throw "${Name}: the capture never settled into a drawn page within 30 seconds: $why."
        }
        $previous = $hash
      } finally { $bitmap.Dispose() }
      Start-Sleep -Milliseconds 250
    }
  } finally { $sha.Dispose() }
}

# The app's window, its bounds read again on every poll.
function Save-SettledWindow([string]$Name, [System.Diagnostics.Process]$Process, $Parts = @(), [string]$CapturedBy = '') {
  Save-Settled $Name {
    $rect = New-Object Native+RECT
    $status = [Native]::DwmGetWindowAttribute($Process.MainWindowHandle, 9, [ref]$rect, [System.Runtime.InteropServices.Marshal]::SizeOf($rect))
    if ($status -ne 0) { throw "${Name}: could not read the window bounds (HRESULT $status)." }
    $width = $rect.Right - $rect.Left
    $height = $rect.Bottom - $rect.Top
    if ($width -le 0 -or $height -le 0) { throw "${Name}: the window has no size ($width x $height)." }
    $bitmap = New-Object System.Drawing.Bitmap $width, $height
    $graphics = [System.Drawing.Graphics]::FromImage($bitmap)
    try { $graphics.CopyFromScreen($rect.Left, $rect.Top, 0, 0, $bitmap.Size) } finally { $graphics.Dispose() }
    return $bitmap
  } $Parts $CapturedBy
}

# The whole primary screen, where an open notification-area menu stands over the taskbar.
function Save-SettledScreen([string]$Name) {
  Save-Settled $Name {
    $bounds = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
    $bitmap = New-Object System.Drawing.Bitmap $bounds.Width, $bounds.Height
    $graphics = [System.Drawing.Graphics]::FromImage($bitmap)
    try { $graphics.CopyFromScreen($bounds.Location, [System.Drawing.Point]::Empty, $bounds.Size) } finally { $graphics.Dispose() }
    return $bitmap
  }
}

# The check itself must be able to fail: one colour is refused, a drawn page (two colours here) is not, and a frame settles only when it
# is drawn, equal to the one before and not a copy of a saved one.
$probe = New-Object System.Drawing.Bitmap 64, 64
try {
  $graphics = [System.Drawing.Graphics]::FromImage($probe)
  try { $graphics.Clear([System.Drawing.Color]::Black) } finally { $graphics.Dispose() }
  $blank = [Frames]::DominantShare($probe)
  $graphics = [System.Drawing.Graphics]::FromImage($probe)
  try { $graphics.FillRectangle([System.Drawing.Brushes]::White, 0, 0, 32, 64) } finally { $graphics.Dispose() }
  $drawn = [Frames]::DominantShare($probe)
  if ($blank -le $MaxDominantShare) { throw 'the frame check accepts a blank frame.' }
  if ($drawn -gt $MaxDominantShare) { throw 'the frame check refuses a drawn frame.' }
  if (Test-Settled $blank 'a' 'a' @{}) { throw 'a blank frame settles.' }
  if (Test-Settled $drawn 'a' 'b' @{}) { throw 'a frame that is still changing settles.' }
  if (Test-Settled $drawn 'a' 'a' @{ 'a' = 'another case' }) { throw 'a copy of another case''s frame settles.' }
  if (-not (Test-Settled $drawn 'a' 'a' @{})) { throw 'a drawn frame that stopped changing does not settle.' }
  # A sparse page: nearly all one colour, but the parts it reports are drawn. The proof must pass it, and must fail a blank one, parts that are not there, and parts with no size.
  $sparse = New-Object System.Drawing.Bitmap 200, 100
  $empty = New-Object System.Drawing.Bitmap 200, 100
  try {
    foreach ($bitmap in $sparse, $empty) { $graphics = [System.Drawing.Graphics]::FromImage($bitmap); try { $graphics.Clear([System.Drawing.Color]::Black) } finally { $graphics.Dispose() } }
    $graphics = [System.Drawing.Graphics]::FromImage($sparse)
    try { $graphics.FillRectangle([System.Drawing.Brushes]::White, 24, 24, 10, 4) } finally { $graphics.Dispose() }
    $part = [pscustomobject]@{ name = 'headline'; x = 20; y = 20; width = 40; height = 20 }
    if ([Frames]::DominantShare($sparse) -le $MaxDominantShare) { throw 'the sparse frame is not sparse enough to need the parts.' }
    if (-not (Test-PartsDrawn $sparse @($part))) { throw 'a sparse page whose parts are drawn is refused.' }
    if (-not (Test-Settled ([Frames]::DominantShare($sparse)) 'a' 'a' @{} $true)) { throw 'a sparse page with its parts drawn does not settle.' }
    if (Test-PartsDrawn $empty @($part)) { throw 'a blank window passes the parts check.' }
    if (Test-Settled ([Frames]::DominantShare($empty)) 'a' 'a' @{} (Test-PartsDrawn $empty @($part))) { throw 'a blank window settles through the parts check.' }
    if (Test-PartsDrawn $sparse @()) { throw 'a page with no reported parts passes the parts check.' }
    if (Test-PartsDrawn $sparse @($part, [pscustomobject]@{ name = 'note'; x = 100; y = 60; width = 40; height = 20 })) { throw 'a part that is one colour passes the parts check.' }
    if (Test-PartsDrawn $sparse @([pscustomobject]@{ name = 'outside'; x = 500; y = 500; width = 40; height = 20 })) { throw 'a part outside the window passes the parts check.' }
    if (Test-PartsDrawn $sparse @([pscustomobject]@{ name = 'flat'; x = 20; y = 20; width = 0; height = 20 })) { throw 'a part with no width passes the parts check.' }
  } finally { $sparse.Dispose(); $empty.Dispose() }
  Write-Host 'frame check self-test: blank, still-changing and duplicate frames do not settle, a drawn unchanged one does; a sparse page settles only through parts that are drawn.'
} finally { $probe.Dispose() }

# The startup line while a quit waits for the helpers (PanelStartup.Finishing).
$finishingLine = 'Waiting for the helpers to finish…'

# $Prove is the page proof the case asserts: 'system' (the System page's), 'scheduling', 'general' and 'agents' (theirs, with a UI Automation read of the controls), 'agent-rows' (the Agents page over the answer in $AgentsFile: its rows and switches read in the process and from outside it), 'agents-unavailable' (its first read failing with the injected sentence in $AgentsFile), 'agents-input' and 'agents-input-refused' (the same page driven by real key presses, read from the journal the app writes), 'meters' (the Queue page's meters and notes), 'hint' (its advice hint), 'queue-input' (picking waiting jobs with real keys and clicks, read from the journal) or 'login' (a recorded sign-in state, which $Login describes: the switch, whether it can be used, whether Startup apps is offered and the sentence). $FixturePath and $Now
# replace the Mac's recorded queue and its clock pin; $Jobs and $Rows are what that recording holds.
function Invoke-Case([string]$Name, [string[]]$Arguments, [bool]$Dialog, [bool]$Revisit = $false, [string]$StartupBar = '', [bool]$NoFixture = $false, [bool]$TrayMenu = $false, [string]$Prove = '', [string]$FixturePath = '', [string]$Now = '', [int]$Jobs = 3, [int]$Rows = 3, [hashtable]$Login = @{}, [string]$AgentsFile = '', [string]$CapturedBy = '') {
  $report = Join-Path $Output "$Name.json"
  # The side files a case writes beside its report (the journal, the release of a held change) go with it, so a rerun into the same directory starts clean.
  Remove-Item -ErrorAction SilentlyContinue $report, "$report.journal", "$report.release"
  # (PowerShell names are case-insensitive: this list must not be called $arguments beside the parameter $Arguments.)
  $launch = @()
  if (-not $NoFixture) { $launch += @('--status-fixture', $(if ($FixturePath) { $FixturePath } else { $fixture })) }
  $launch += @('--smoke-report', $report, '--fixed-now', $(if ($Now) { $Now } else { $fixedNow }), '--culture', 'en-US')
  $launch += $Arguments
  $process = Start-Process -FilePath $exe -ArgumentList $launch -PassThru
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
    # The title names the page the window is on (the taskbar and Alt+Tab show it): the page asked for, or any page where a proof moves about.
    # A title with spaces is passed with its own quotes (Start-Process joins the arguments as they are), which the window does not have.
    $titled = if ($Arguments -contains '--page') { $Arguments[[array]::IndexOf($Arguments, '--page') + 1].Trim('"') } else { 'Queue' }
    if ($Prove) { Assert-That ($result.window -match '^(Queue|Learning|System|General|Scheduling|Agents|Phone access|About and updates|Permissions) - Agent Queue$') "window title is '$($result.window)'." }
    else { Assert-That ($result.window -eq "$titled - Agent Queue") "window title is '$($result.window)', expected '$titled - Agent Queue'." }
    Assert-That ($result.pages -eq 9) "$($result.pages) pages, expected 9."
    Assert-That ($result.navigationItems -eq 9) "$($result.navigationItems) navigation items, expected 9."
    Assert-That ([bool]$result.trayIconAdded) 'Windows did not accept the notification-area icon.'
    Assert-That ($null -ne $result.trayIconBounds) 'the shell never placed the notification-area icon.'
    if (-not $NoFixture) {
      Assert-That (-not $result.error) "the app reported an error: $($result.error)"
      Assert-That (-not $result.errorBarOpen) 'the Queue page shows an error.'
    }
    if (-not $NoFixture) {
      Assert-That ($result.queueStatusWord -eq 'Running' -and $result.jobs -eq $Jobs) 'the Queue page did not read the fixture.'
      # The badge on Queue counts running plus waiting, and the item's name says both.
      Assert-That ($result.queueBadge.Name -match '^Queue, (\d+) running, (\d+) waiting$' -and $result.queueBadge.Value -eq [int]$Matches[1] + [int]$Matches[2]) "the Queue item is named '$($result.queueBadge.Name)' with the badge '$($result.queueBadge.Value)'."
      Assert-That ($result.renderedRows -eq $Rows) "the Queue page drew $($result.renderedRows) job rows, expected $Rows."
      # No row's detail line is cut at the default window size (a narrowed window may shorten a part wider than the row).
      if ($Arguments -notcontains '--window-width' -and $Arguments -notcontains '--window-state') { Assert-That ($result.trimmedRowTexts -eq 0) "$($result.trimmedRowTexts) parts of the rows' detail lines are cut with an ellipsis at the default window size." }
    }
    Assert-That (-not $result.overflowHintShown) 'the first-run hint showed over the recorded status.'
    Assert-That ($result.overflowHintCloseName -eq 'Dismiss the notification area hint') "the first-run hint's close button is named '$($result.overflowHintCloseName)' to UI Automation, not for what it dismisses."
    if ($StartupBar) {
      Assert-That ($result.startupBar -eq $StartupBar) "the window's startup bar says '$($result.startupBar)', expected '$StartupBar'."
      # The line's one button: Retry for a failure, Stop waiting while a quit waits for the helpers, none while they start.
      $action = if ($StartupBar -eq $finishingLine) { 'Stop waiting' } elseif ($StartupBar -eq 'Starting…') { '' } else { 'Retry' }
      Assert-That ($result.startupAction -eq $action) "the startup bar's button is '$($result.startupAction)', expected '$action'."
    }
    $bar = if ($Arguments -contains '--pick-waiting') { '2 selected' } else { '' }
    if (-not $NoFixture -and -not $Revisit) { Assert-That ($result.selectionBar -eq $bar) "the selection bar says '$($result.selectionBar)', expected '$bar'." }
    if ($Dialog) { Assert-That ($result.openPopups -ge 1) 'the confirmation dialog is not open.' } else { Assert-That ($result.openPopups -eq 0) "a popup is open: $($result.openPopups)." }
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
      Assert-That ([bool]$moves.FocusKeptOnSwap) 'the keyboard did not stay with the job whose row was swapped.'
      Assert-That ([bool]$moves.FocusKeptOnPromote) 'the keyboard did not follow the job promoted to Running.'
      $change = $result.change
      Assert-That ($null -ne $change) 'the real change path was not exercised.'
      Assert-That ([bool]$change.Acquired) 'the Run next button could not take the keyboard focus.'
      Assert-That ([bool]$change.NoticeShown) 'a change through the real path did not report the backend''s sentence.'
      Assert-That ([bool]$change.FocusKept) 'the keyboard left the job''s row after a real change.'
      Assert-That ([bool]$change.CloseNamed) 'the failure bar''s close button is not named for what it dismisses the first time it shows (it reads "Close", as the window''s own does).'
      Assert-That ([bool]$change.NoticeExpires) 'the change''s sentence stayed in the footer; the Mac clears it after five seconds.'
      Assert-That ([bool]$change.LayoutStable) 'the change''s sentence moved the page (the Mac''s footer keeps the list''s height).'
      Assert-That ([bool]$change.ErrorAnnounced) 'a failure was not said once to a screen reader.'
      $bulk = $result.bulk
      Assert-That ($null -ne $bulk) 'the proof of moving several jobs did not run.'
      Assert-That (@($bulk.Failed).Count -eq 0) "moving several jobs: $(@($bulk.Failed) -join '; ')."
      $hidden = $result.hiddenTimer
      Assert-That ($null -ne $hidden) 'the hidden-window timer proof did not run.'
      Assert-That ([bool]$hidden.StoppedWhenHidden) 'the elapsed timer kept running while the window was hidden.'
      Assert-That ([bool]$hidden.RunningWhenShown) 'the elapsed timer did not run again when the window was shown.'
      $tick = $result.elapsedTick
      Assert-That ($null -ne $tick) 'the elapsed-time proof did not run.'
      Assert-That ([bool]$tick.Ticked) 'a running job''s elapsed time did not advance when the clock did.'
      Assert-That ([bool]$tick.Restored) 'the elapsed time did not return when the clock did.'
      Assert-That ($tick.Timer -ge 2) "the page's own timer ticked $($tick.Timer) times, expected at least 2."
      $detail = $result.detail
      Assert-That ($null -ne $detail) 'the job detail proof did not run.'
      if ($detail.PSObject.Properties['Error']) { throw "${Name}: the job detail proof stopped: $($detail.Error)" }
      foreach ($check in @(
          @('TapOnAButtonIgnored', 'a tap on one of the row''s buttons opened the detail instead of being the button''s'),
          @('ClickOpens', 'a click on the row did not open the detail beside the page'),
          @('EnterOpens', 'Enter on the row did not open the detail'),
          @('SpaceOpens', 'Space on the row did not open the detail'),
          @('EnterOnAButtonLeftAlone', 'Enter on a row''s button was taken for the row'),
          @('InvokeOpens', 'UI Automation''s Invoke on the row did not open the detail'),
          @('SelectionItem', 'the row whose detail is open is not the selected item to UI Automation'),
          @('MenuOpens', 'Show details in the row menu did not open the detail'),
          @('FocusOnDone', 'opening the detail did not put the keyboard on Done'),
          @('EscapeCloses', 'Escape did not close the detail'),
          @('FocusReturnedToTheRow', 'closing the detail did not return the keyboard to the job''s row'),
          @('LearningLink', 'a job with a learning reference has no link to its learned workload'),
          @('OutputIsTheSample', "the detail's output is '$($detail.Output)'"),
          @('OpenLogRequested', 'Open log did not ask the desktop to open the job''s log'),
          @('RowFocusSurvivesARestore', 'a restored keyboard jumped off the row it was on'),
          @('RefreshStaysEnabled', 'Refresh disabled itself while it read, which drops the keyboard'),
          @('RefreshKeepsFocus', 'Refresh lost the keyboard'),
          @('ReopenReadsAgain', 'reopening a job after Done did not read its output again'),
          @('FinishedRowOpensItsLog', 'a finished job''s own Open log button did not reach the desktop'),
          @('CopyRequested', 'Copy did not put the agent command on the clipboard'),
          @('RowsFitBesideTheInspector', 'a row''s title, buttons or tags are cut off beside the inspector'),
          @('ANarrowPageShowsTheDetailAsAPage', 'a page too narrow for the detail beside it did not show the detail as a page'),
          @('NeighbourRowGetsTheKeyboard', 'the keyboard on a removed row did not go to its neighbour row'),
          @('ClosingFindsTheMovedRow', 'closing the detail of a job that moved lists did not return the keyboard to its new row'),
          @('LastChangeIgnoresRepeatsAndRecoveries', 'Last change moved on a repeated read or a recovery to the same queue'),
          @('RefreshDropsAPressDuringARead', 'presses during a read started more reads'),
          @('RefreshWorksAfterAJobWithoutALog', 'Refresh was stuck after a job without a log was opened during a read'),
          @('AStaleReadIsIgnored', 'a replaced read replaced the output on screen'),
          @('RefreshKeepsTheOutput', 'Refresh replaced the output with "Loading output…" while it read'),
          @('FinishPreconditionHolds', 'the proof could not put the keyboard on the job it then finishes'),
          @('TheLastRowOfAListGoingHandsTheKeyboardOn', 'the last running job leaving the queue left the keyboard to WinUI''s tab order, not Refresh'),
          @('FinishingIntoAnEmptyListKeepsTheKeyboard', 'a job finishing into an empty Finished list lost the keyboard'),
          @('StartingIntoAnEmptyListKeepsTheKeyboard', 'a job starting into an empty Running list lost the keyboard'),
          @('KeyboardFollowsAFinishedJob', 'the keyboard did not follow a job the daemon finished to its new row and button'),
          @('ReorderKeepsTheKeyboardOnItsButton', 'a reorder moved the keyboard off the button it was on'),
          @('FoldHandsTheKeyboardToItsToggle', 'folding the focused job away did not hand the keyboard to the fold toggle'),
          @('DeclinedConfirmationKeepsTheKeyboard', "declining a confirmation, after its job moved, left the keyboard where WinUI's fallback put it ($($detail.DeclinedFallback))"),
          @('AcceptedConfirmationKeepsTheKeyboard', "accepting a confirmation, after its job moved, left the keyboard where WinUI's fallback put it ($($detail.AcceptedFallback))"),
          @('OpenMenuHandsTheKeyboardToTheMovedJob', 'a job moving while its row''s menu was open did not hand the keyboard to its new row'),
          @('OpenMenuHandsTheKeyboardOnWhenTheJobLeaves', 'a job leaving the queue while its row''s menu was open did not hand the keyboard to its neighbour'),
          @('HiddenButtonHandsTheKeyboardToItsRow', 'a button hidden by an update while it held the keyboard did not hand it to its row'),
          @('DisabledButtonHandsTheKeyboardToItsRow', 'a button disabled by an unreachable queue while it held the keyboard did not hand it to its row'),
          @('CopyHandsTheKeyboardToTheFirstJob', 'the first job arriving while Copy held the keyboard did not hand it to that job'),
          @('NarrowPageKeepsTheKeyboardFlow', 'in a narrow page the keyboard did not go to Done and back to the row'),
          @('OpenQuestionFollowsItsJob', "an open Cancel question did not follow its job ($($detail.QuestionSeen))"),
          @('ResumeSaysResuming', 'Resume did not have its help, or did not say Resuming while it was on its way'),
          @('RowsShowChevronAndHover', 'a row has no chevron, or no pointer-over fill'),
          @('ControlsStayInSight', 'the status, controls or meters scroll away with the lists'),
          @('AShortPageScrollsItsControls', "a short page leaves the lists no room ($($detail.ShortPageSeen))"),
          @('RowsCompact', 'a row''s buttons do not follow its width: labels at 560 px and over, icons only below'),
          @('MenuEnabledAsGoSays', "the row menu is '$($detail.MenuItems)', expected '$($detail.ExpectedMenuItems)', each enabled as Go says"),
          @('NothingLeftOver', 'the proof left its inspector or a notice on screen for the captures'))) {
        # Name the field and print the detail proof alone: the whole report is long and the other fields are not the point.
        if (-not [bool]$detail.($check[0])) { throw "${Name}: $($check[1]) [$($check[0])]`n$($detail | ConvertTo-Json -Compress)" }
      }
      $pane = $result.pane
      Assert-That ($null -ne $pane) 'the navigation pane proof did not run.'
      if ($pane.PSObject.Properties['Error']) { throw "${Name}: the pane proof stopped: $($pane.Error)" }
      foreach ($check in @(@('Started', 'the pane did not start expanded and open, so the proof could not tell anything'), @('Restored', 'the pane''s mode was not put back as it was after the detail'), @('NotOverTheContent', 'the pane floated open over the page after the window was narrowed while the detail was open'), @('RestoredAfterTheWidthWasBack', 'the pane was not as it was once the width was back'))) {
        if (-not [bool]$pane.($check[0])) { throw "${Name}: $($check[1]) [$($check[0])] $($pane.Seen)" }
      }
      Assert-That ($detail.DetailRows -ge 10) "the detail shows $($detail.DetailRows) rows, expected the job's facts and resources."
      # What a screen reader sees: sections are Lists, rows are ListItems with their name and place in the set.
      $uia = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'test-windows-app-uia.ps1') -ProcessId $process.Id) | ConvertFrom-Json
      if ($LASTEXITCODE -ne 0) { throw "${Name}: the UI Automation read failed." }
      Write-Host "$Name UIA: $($uia | ConvertTo-Json -Depth 5 -Compress)"
      $byName = @{}; foreach ($list in @($uia)) { $byName[$list.name] = $list }
      foreach ($expected in @(
          @{ list = 'Running jobs'; items = @('Build API and run unit tests, Running, example-api, feature/search') },
          @{ list = 'Waiting jobs'; items = @('Position 1, Run browser tests, Waiting, for a free slot, example-web, fix/login', 'Position 2, Typecheck client, Waiting, for a free slot, example-client, feature/dashboard') })) {
        $list = $byName[$expected.list]
        Assert-That ($null -ne $list) "UI Automation has no List named '$($expected.list)': $(@($uia | ForEach-Object { $_.name }) -join ', ')."
        $items = @($list.items)
        Assert-That ($items.Count -eq $expected.items.Count) "the '$($expected.list)' List has $($items.Count) ListItems, expected $($expected.items.Count)."
        for ($i = 0; $i -lt $items.Count; $i++) {
          Assert-That ($items[$i].type -eq 'ControlType.ListItem') "an item of '$($expected.list)' is $($items[$i].type), not a ListItem."
          Assert-That ($items[$i].name -eq $expected.items[$i]) "item $($i + 1) of '$($expected.list)' is named '$($items[$i].name)', expected '$($expected.items[$i])'."
          Assert-That ([bool]$items[$i].invokable -and [bool]$items[$i].selectable) "item $($i + 1) of '$($expected.list)' does not expose Invoke and SelectionItem to UI Automation."
          Assert-That ($items[$i].position -eq $i + 1 -and $items[$i].size -eq $items.Count) "item $($i + 1) of '$($expected.list)' reports position $($items[$i].position) of $($items[$i].size)."
        }
      }
      $names = @($moves.RowNames -split '\|')
      Assert-That ($names.Count -eq 3 -and -not ($names | Where-Object { [string]::IsNullOrWhiteSpace($_) })) "rows have no accessible name: '$($moves.RowNames)'."
      Assert-That ($names -contains 'Build API and run unit tests, Running, example-api, feature/search') "the running row's name is not its title, status word and tags: '$($moves.RowNames)'."
    }
    if ($Prove -eq 'system') {
      $proof = $result.systemProof
      Assert-That ($null -ne $proof) 'the System page proof did not run.'
      # A proof that stopped keeps what had passed before it, so the first failing run shows how far the page got. Under strict mode a member
      # that is not there throws, so the error is read first and the checks only when they exist.
      $checks = if ($proof.PSObject.Properties['Checks']) { @($proof.Checks.PSObject.Properties) } else { @() }
      if ($proof.PSObject.Properties['Error'] -and $proof.Error) {
        $passed = @($checks | Where-Object { [bool]$_.Value } | ForEach-Object { $_.Name }) -join '; '
        $seenText = if ($proof.PSObject.Properties['Seen']) { $proof.Seen | ConvertTo-Json -Compress } else { '' }
        throw "${Name}: the System page proof stopped after $($checks.Count) checks: $($proof.Error)`n$passed`n$seenText"
      }
      # A proof that quietly checks nothing proves nothing: the page has this many named checks.
      Assert-That ($checks.Count -ge 50) "the System page proof ran $($checks.Count) checks, expected at least 50."
      $failed = @($checks | Where-Object { -not [bool]$_.Value } | ForEach-Object { $_.Name })
      if ($failed.Count -gt 0) { throw "${Name}: the System page failed these checks: $($failed -join '; ')`n$($proof.Seen | ConvertTo-Json -Compress)`n$($result.system | ConvertTo-Json -Compress)" }
      Assert-That ([bool]$result.systemListening) 'the System page is not listening to the monitor.'
      # What a screen reader sees from outside the process: two progress bars with a name and a read-only value, and the hogs as a list of items.
      $uia = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'test-windows-app-uia.ps1') -ProcessId $process.Id -Meters) | ConvertFrom-Json
      if ($LASTEXITCODE -ne 0) { throw "${Name}: the UI Automation read of the System page failed." }
      Write-Host "$Name UIA: $($uia | ConvertTo-Json -Depth 8 -Compress)"
      $bars = @($uia.meters)
      Assert-That ($bars.Count -eq 2) "UI Automation found $($bars.Count) progress bars on the System page, expected 2 (Memory and CPU)."
      Assert-That ($bars[0].name -eq 'Memory. Pressure high. Queue jobs 1 GiB · other apps 13.8 GiB · 1.2 GiB free of 16 GiB. Headroom 10%') "the memory meter is named '$($bars[0].name)'."
      Assert-That ($bars[1].name -eq 'CPU. Queue jobs 1.5 CPU cores · other apps 1 CPU core · 8 cores. Headroom 10%') "the CPU meter is named '$($bars[1].name)'."
      foreach ($bar in $bars) { Assert-That ([bool]$bar.readOnly -and $bar.minimum -eq 0 -and $bar.maximum -eq 1) "the '$($bar.name)' meter is not a read-only value from 0 to 1." }
      Assert-That ([math]::Abs($bars[0].value - 0.925) -lt 0.001 -and [math]::Abs($bars[1].value - 0.3125) -lt 0.001) "the meters read $($bars[0].value) and $($bars[1].value), expected 0.925 and 0.3125."
      $hogList = @($uia.lists | Where-Object { $_.name -eq 'Using the most' })
      Assert-That ($hogList.Count -eq 1) 'UI Automation has no List named Using the most.'
      $items = @($hogList[0].items)
      Assert-That ($items.Count -eq 4) "the hog list has $($items.Count) items, expected 4."
      Assert-That ($items[0].name -eq 'Containers and VMs, Containers, 4 GiB · 1.3 CPU cores · 1 process') "the first hog is named '$($items[0].name)'."
      # Read once: in the control view a hog with a suggestion has that one text and nothing else (the name, chip and numbers are in its name), and a hog without has none.
      $suggested = @('Stop idle containers (docker ps, then docker stop) or shut down unused VMs. Docker''s memory limit is in Docker Desktop > Settings > Resources > Memory.', 'Close unused tabs or windows.', $null, $null)
      for ($i = 0; $i -lt 4; $i++) {
        $texts = @($items[$i].children | Where-Object { $_ })
        $expected = @($suggested[$i] | Where-Object { $_ })
        Assert-That ($texts.Count -eq $expected.Count -and ($expected.Count -eq 0 -or $texts[0].name -eq $expected[0])) "hog $($i + 1) has these children in the control view: $($texts | ConvertTo-Json -Compress), expected $($expected | ConvertTo-Json -Compress)."
      }
      for ($i = 0; $i -lt 4; $i++) { Assert-That ($items[$i].type -eq 'ControlType.ListItem' -and $items[$i].position -eq $i + 1 -and $items[$i].size -eq 4) "hog $($i + 1) reports $($items[$i].type), position $($items[$i].position) of $($items[$i].size)." }
    }
    if ($Prove -in 'scheduling', 'general', 'agents') {
      $label = @{ scheduling = 'Scheduling'; general = 'General'; agents = 'Agents' }[$Prove]
      $proof = switch ($Prove) { 'scheduling' { $result.schedulingProof } 'general' { $result.generalProof } 'agents' { $result.agentsProof } }
      Assert-That ($null -ne $proof) "the $label page proof did not run."
      # A proof that stopped keeps what had passed before it, so the first failing run shows how far the page got.
      $checks = if ($proof.PSObject.Properties['Checks']) { @($proof.Checks.PSObject.Properties) } else { @() }
      if ($proof.PSObject.Properties['Error'] -and $proof.Error) {
        $passed = @($checks | Where-Object { [bool]$_.Value } | ForEach-Object { $_.Name }) -join '; '
        $seenText = if ($proof.PSObject.Properties['Seen']) { $proof.Seen | ConvertTo-Json -Compress } else { '' }
        throw "${Name}: the $label page proof stopped after $($checks.Count) checks: $($proof.Error)`n$passed`n$seenText"
      }
      # A proof that quietly checks nothing proves nothing: the page has this many named checks.
      $least = switch ($Prove) { 'scheduling' { 60 } 'general' { 25 } 'agents' { 50 } }
      Assert-That ($checks.Count -ge $least) "the $label page proof ran $($checks.Count) checks, expected at least $least."
      $failed = @($checks | Where-Object { -not [bool]$_.Value } | ForEach-Object { $_.Name })
      if ($failed.Count -gt 0) { throw "${Name}: the $label page failed these checks: $($failed -join '; ')`n$($proof.Seen | ConvertTo-Json -Compress)`n$($result.($Prove) | ConvertTo-Json -Compress)" }
      # What a screen reader sees from outside the process: each control with its name, its type and its value or toggle state.
      $uia = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'test-windows-app-uia.ps1') -ProcessId $process.Id -Controls) | ConvertFrom-Json
      if ($LASTEXITCODE -ne 0) { throw "${Name}: the UI Automation read of the $label page failed." }
      Write-Host "$Name UIA: $($uia | ConvertTo-Json -Depth 5 -Compress)"
      $byName = @{}; foreach ($control in @($uia)) { if (-not $byName.ContainsKey($control.name)) { $byName[$control.name] = $control } }
      if ($Prove -eq 'scheduling') {
        Assert-That ([bool]$result.schedulingListening) 'the Scheduling page is not listening to the monitor.'
        foreach ($expected in 'Parallel job limit', 'Scheduling') {
          Assert-That ($byName.ContainsKey($expected) -and $byName[$expected].type -eq 'ControlType.ComboBox') "UI Automation has no ComboBox named '$expected': $(@($uia | ForEach-Object { $_.name }) -join ', ')."
        }
        # A ComboBox exposes no value pattern to this client (the selected item is read in-process by the proof), so its name and type are what is asserted from outside.
        foreach ($expected in 'Memory headroom', 'CPU headroom') {
          Assert-That ($byName.ContainsKey($expected)) "UI Automation has no control named '$expected': $(@($uia | ForEach-Object { $_.name }) -join ', ')."
          Assert-That ($byName[$expected].minimum -eq 5 -and $byName[$expected].maximum -eq 50) "'$expected' reads the range $($byName[$expected].minimum) to $($byName[$expected].maximum), not Go's 5 to 50."
        }
        Assert-That ($byName['CPU headroom'].value -eq 10) "'CPU headroom' reads $($byName['CPU headroom'].value) to UI Automation, not Go's 10."
        # The proof leaves a refused memory value on the page, with Go's sentence as its status to UI Automation (its IsDataValidForForm is read in-process by the proof).
        Assert-That ($byName['Memory headroom'].status -eq 'Memory headroom is a whole percent from 5 to 50.') "'Memory headroom' has the status '$($byName['Memory headroom'].status)'."
        Assert-That ($byName['CPU headroom'].status -eq '') "'CPU headroom' carries the status '$($byName['CPU headroom'].status)'."
      } elseif ($Prove -eq 'agents') {
        # The proof leaves a refused removal of Gemini CLI on the page: its switch is on (the files were read again), and its status is the sentence.
        $sentence = 'The controller said no. Refresh status before retrying; some changes may have been saved.'
        foreach ($expected in @(@('Codex', 'On', $true, '', 'Installed. C:\Users\queue-account\.codex\AGENTS.md'), @('Claude Code', 'Off', $false, 'Instructions must not be group/world-writable', 'Not installed. C:\Users\queue-account\.claude\CLAUDE.md'), @('Gemini CLI', 'On', $true, $sentence, 'Installed. C:\Users\queue-account\.gemini\GEMINI.md'))) {
          $switch = $byName[$expected[0]]
          Assert-That ($null -ne $switch) "UI Automation has no switch named '$($expected[0])': $(@($uia | ForEach-Object { $_.name }) -join ', ')."
          Assert-That ($switch.toggle -eq $expected[1] -and [bool]$switch.enabled -eq $expected[2]) "the '$($expected[0])' switch reads toggle '$($switch.toggle)', enabled '$($switch.enabled)' to UI Automation."
          Assert-That ($switch.status -eq $expected[3]) "the '$($expected[0])' switch has the status '$($switch.status)'."
          Assert-That ($switch.help -eq $expected[4]) "the '$($expected[0])' switch has the help '$($switch.help)'."
        }
        Assert-That ($byName.ContainsKey('Refresh')) 'UI Automation has no Refresh button.'
      } else {
        $switch = 'Open Agent Queue at sign-in'
        Assert-That ($byName.ContainsKey($switch)) "UI Automation has no control named '$switch': $(@($uia | ForEach-Object { $_.name }) -join ', ')."
        Assert-That ($byName[$switch].toggle -eq 'Off' -and [bool]$byName[$switch].enabled) "the switch reads toggle '$($byName[$switch].toggle)', enabled '$($byName[$switch].enabled)' to UI Automation."
        Assert-That ($byName[$switch].status -eq '') "the switch carries the status '$($byName[$switch].status)'."
        Assert-That ($byName.ContainsKey('Refresh')) 'UI Automation has no Refresh button.'
      }
    }
    if ($Prove -in 'agent-rows', 'agents-input', 'agents-input-refused') {
      # The Agents page over the answer Go wrote: every agent it returned is a row (in the process), and a switch to a screen reader (from outside it), with
      # Go's reason as the status of an agent it refuses and the state and file as its help. What each should read is computed from the answer itself, so the two cannot drift.
      $answer = Get-Content -Raw $AgentsFile | ConvertFrom-Json
      $expectedRows = @($answer.runners | ForEach-Object {
          '{0}|{1}|{2}|{3}|{4}|{5}' -f $_.name, $(if ($_.configured) { 'Installed' } else { 'Not installed' }), $(if ($_.configured) { 'on' } else { 'off' }), $(if ($null -eq $_.error) { 'enabled' } else { 'disabled' }), $_.path, $(if ($null -eq $_.error) { '' } else { $_.error })
        }) -join ';'
      Assert-That ($result.agents.rows -eq $expectedRows) "the Agents page shows '$($result.agents.rows)', expected '$expectedRows'."
      Assert-That ($result.agents.other -eq "Copy the queue instructions into the harness's shared instructions, or list it in $($answer.registry) to manage it here.") "the Other harness sentence is '$($result.agents.other)'."
      Assert-That ($result.agents.instruction -eq $answer.instruction) 'the page does not show the instructions Go wrote.'
      Assert-That ($result.agents.subtitle -eq 'For this Windows account' -and $result.agents.caption -eq 'yes') "the card says '$($result.agents.subtitle)', caption shown: $($result.agents.caption)."
      Assert-That ($result.agents.checking -eq 'no' -and $result.agents.updating -eq 'no' -and $result.agents.error -eq '') 'a settled page shows a progress line or a failure.'
      # Nothing is clipped or pushed out of the window, in the wide window and the narrow one.
      Assert-That ($result.agents.fits -eq 'yes' -and $result.agents.horizontalScroll -eq 'no') "a switch is outside the page's width (fits: $($result.agents.fits)) or the page scrolls sideways ($($result.agents.horizontalScroll))."
      $uia = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'test-windows-app-uia.ps1') -ProcessId $process.Id -Controls) | ConvertFrom-Json
      if ($LASTEXITCODE -ne 0) { throw "${Name}: the UI Automation read of the Agents page failed." }
      Write-Host "$Name UIA: $($uia | ConvertTo-Json -Depth 5 -Compress)"
      $byName = @{}; foreach ($control in @($uia)) { if (-not $byName.ContainsKey($control.name)) { $byName[$control.name] = $control } }
      Assert-That ($byName.ContainsKey('Refresh')) 'UI Automation has no Refresh button.'
      # What a screen reader is told about Refresh's keys, as on the Queue page.
      $keys = @(Read-Uia $process.Id 'Accelerators' | Where-Object { $_.name -eq 'Refresh' })
      Assert-That ($keys.Count -eq 1 -and $keys[0].acceleratorKey -eq 'Control+R') "the Agents page's Refresh button reports accelerator key '$(@($keys | ForEach-Object { $_.acceleratorKey }) -join ', ')', expected Control+R."
      foreach ($runner in @($answer.runners)) {
        $switch = $byName[$runner.name]
        Assert-That ($null -ne $switch) "UI Automation has no switch named '$($runner.name)': $(@($uia | ForEach-Object { $_.name }) -join ', ')."
        Assert-That ($switch.toggle -eq $(if ($runner.configured) { 'On' } else { 'Off' }) -and [bool]$switch.enabled -eq ($null -eq $runner.error)) "the '$($runner.name)' switch reads toggle '$($switch.toggle)', enabled '$($switch.enabled)' to UI Automation."
        Assert-That ($switch.status -eq $(if ($null -eq $runner.error) { '' } else { $runner.error })) "the '$($runner.name)' switch has the status '$($switch.status)'."
        $help = '{0}. {1}' -f $(if ($runner.configured) { 'Installed' } else { 'Not installed' }), $runner.path
        Assert-That ($switch.help -eq $help) "the '$($runner.name)' switch has the help '$($switch.help)', expected '$help'."
      }
    }
    if ($Prove -eq 'agents-unavailable') {
      # The first read fails (injected): the card and its caption stay, there are no rows, no progress line and no Other harness, the sentence is told once,
      # and the only control is Refresh.
      $stub = $AgentsFile
      Assert-That ($result.agents.rows -eq '' -and $result.agents.other -eq '' -and $result.agents.instruction -eq '') "the page shows rows or Other harness although the first read failed: $($result.agents | ConvertTo-Json -Compress)."
      Assert-That ($result.agents.error -eq $stub) "the failure line is '$($result.agents.error)', expected the sentence '$stub'."
      Assert-That ($result.agents.announced -eq $stub) "the failure was said as '$($result.agents.announced)', expected the sentence once."
      Assert-That ($result.agents.subtitle -eq 'For this Windows account' -and $result.agents.caption -eq 'yes') "the card says '$($result.agents.subtitle)', caption shown: $($result.agents.caption)."
      Assert-That ($result.agents.checking -eq 'no' -and $result.agents.updating -eq 'no') 'a progress line is still showing after the first read failed.'
      $uia = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'test-windows-app-uia.ps1') -ProcessId $process.Id -Controls) | ConvertFrom-Json
      if ($LASTEXITCODE -ne 0) { throw "${Name}: the UI Automation read of the Agents page failed." }
      Write-Host "$Name UIA: $($uia | ConvertTo-Json -Depth 5 -Compress)"
      Assert-That (@($uia | Where-Object { $_.name -eq 'Refresh' }).Count -eq 1) 'UI Automation has no Refresh button.'
      Assert-That (@($uia | Where-Object { $null -ne $_.toggle }).Count -eq 0) "UI Automation shows a switch although Go gave no agents: $(@($uia | ForEach-Object { $_.name }) -join ', ')."
      Assert-That (@($uia | Where-Object { $_.name -eq 'Queue instructions' }).Count -eq 0) 'UI Automation shows the Other harness disclosure although Go gave no agents.'
    }
    if ($Prove -eq 'queue-input') {
      # Picking as a person does it, so the page's own reading of Space, Shift and Ctrl runs: each step waits for the count the app says.
      $journal = "$report.journal"
      $uiaScript = Join-Path $PSScriptRoot 'test-windows-app-uia.ps1'
      function Count-Said([string]$What) { if (Test-Path $journal) { @(Get-Content $journal | Where-Object { $_ -eq "said $What" }).Count } else { 0 } }
      function Wait-Said([string]$What, [int]$Times, [string]$Step) { Wait-Until { (Count-Said $What) -ge $Times } 20 "${Name}: $Step did not say '$What' within 20 seconds: $(Get-Content $journal -ErrorAction SilentlyContinue | Out-String)" }
      function Give-Keyboard([string]$Control) {
        $focus = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File $uiaScript -ProcessId $process.Id -Focus $Control) | ConvertFrom-Json
        if ($LASTEXITCODE -ne 0) { throw "${Name}: the keyboard could not be put on '$Control'." }
        Assert-That ([bool]$focus.focused) "'$Control' did not take the keyboard."
        return $focus
      }
      [void][Native]::SetForegroundWindow($process.MainWindowHandle)
      [void](Give-Keyboard 'Select job 103')
      [System.Windows.Forms.SendKeys]::SendWait(' ')
      Wait-Said '1 selected' 1 'Space on the checkbox of job 103'
      $box = Give-Keyboard 'Select job 102'
      $x = [int]($box.x + $box.width / 2); $y = [int]($box.y + $box.height / 2)
      [Flyouts]::Key($VK.Shift, $true)
      try { [Flyouts]::Click($x, $y); Wait-Said '2 selected' 1 'Shift+click on the checkbox of job 102' } finally { [Flyouts]::Key($VK.Shift, $false) }
      # The row itself, right of its checkbox: Ctrl+click picks and opens nothing.
      [Flyouts]::Key($VK.Ctrl, $true)
      try { [Flyouts]::Click([int]($box.x + $box.width + 60), $y); Wait-Said '1 selected' 2 'Ctrl+click on the row of job 102' } finally { [Flyouts]::Key($VK.Ctrl, $false) }
      # Shift+Tab from the checkbox is the row. Space held for two key presses picks once.
      [void](Give-Keyboard 'Select job 102')
      [System.Windows.Forms.SendKeys]::SendWait('+{TAB}')
      [Flyouts]::Key(0x20, $true); [Flyouts]::Key(0x20, $true); [Flyouts]::Key(0x20, $false)
      Wait-Said '2 selected' 2 'Space on the row of job 102'
      [void](Give-Keyboard 'Clear')
      [System.Windows.Forms.SendKeys]::SendWait(' ')
      Wait-Said 'Selection cleared' 1 'Clear'
      Assert-That ((Count-Said '1 selected') -eq 2) "a held Space flipped the pick: $(Get-Content $journal | Out-String)"
    }
    if ($Prove -in 'agents-input', 'agents-input-refused') {
      # Real key presses, as a person at the keyboard makes them: the switch is given the keyboard through UI Automation, Space is sent to the foreground window,
      # and the script waits on the journal the app writes (what its recorded controller received, what it finished and what it said to a screen reader), never a
      # fixed time. Every count is of lines in that file, so a duplicate sentence or a second command would show.
      $journal = "$report.journal"
      $saved = 'said Instructions saved. Start a new agent session to load them.'
      $uiaScript = Join-Path $PSScriptRoot 'test-windows-app-uia.ps1'
      function Read-Journal { if (Test-Path $journal) { @(Get-Content $journal) } else { @() } }
      function Count-Journal([string]$Line) { @(Read-Journal | Where-Object { $_ -eq $Line }).Count }
      function Read-Controls { (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File $uiaScript -ProcessId $process.Id -Controls) | ConvertFrom-Json }
      function Give-Keyboard([string]$Control) {
        $focus = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File $uiaScript -ProcessId $process.Id -Focus $Control) | ConvertFrom-Json
        if ($LASTEXITCODE -ne 0) { throw "${Name}: the keyboard could not be put on the $Control switch." }
        Assert-That ([bool]$focus.focused) "the $Control switch did not take the keyboard."
      }
      [void][Native]::SetForegroundWindow($process.MainWindowHandle)
      Give-Keyboard 'Gemini CLI'
      if ($Prove -eq 'agents-input-refused') {
        # Go refuses the install: the sentence is told once, Gemini CLI goes back to what is installed (off) and is marked, and the keyboard is still on it.
        $sentence = 'said The controller refused the change. Refresh status before retrying; some changes may have been saved.'
        [System.Windows.Forms.SendKeys]::SendWait(' ')
        Wait-Until { (Count-Journal 'done install gemini') -ge 1 } 20 "${Name}: Space on the Gemini CLI switch did not finish its change within 20 seconds."
        Assert-That ((Count-Journal 'sent agents install --runner gemini --json') -eq 1) 'Space sent the install command more than once.'
        Assert-That ((Count-Journal $sentence) -eq 1) "the failure was said $(Count-Journal $sentence) times, expected once: $(Read-Journal | Out-String)"
        Assert-That ((Count-Journal $saved) -eq 0) 'a refused change was told as saved.'
        $switch = @(Read-Controls | Where-Object { $_.name -eq 'Gemini CLI' })[0]
        Assert-That ($switch.toggle -eq 'Off' -and [bool]$switch.focused) "after the refusal the Gemini CLI switch reads '$($switch.toggle)', focused '$($switch.focused)', expected Off and the keyboard on it."
        Assert-That ($switch.status -eq $sentence.Substring(5)) "the refused switch has the status '$($switch.status)'."
      } else {
        # The first change is held until the script releases it, so a second one arrives while Go works: Space on Gemini CLI, then Shift+Tab and Space on Codex.
        [System.Windows.Forms.SendKeys]::SendWait(' ')
        Wait-Until { (Count-Journal 'sent agents install --runner gemini --json') -ge 1 } 20 "${Name}: Space on the Gemini CLI switch sent nothing within 20 seconds."
        [System.Windows.Forms.SendKeys]::SendWait('+{TAB}')
        Wait-Until { @(Read-Controls | Where-Object { $_.name -eq 'Codex' -and [bool]$_.focused }).Count -eq 1 } 30 "${Name}: Shift+Tab did not move the keyboard to the Codex switch."
        [System.Windows.Forms.SendKeys]::SendWait(' ')
        Wait-Until { (Count-Journal 'said Updating…') -ge 1 } 20 "${Name}: Space on the Codex switch, while a change was on its way, was not told as Updating."
        $switch = @(Read-Controls | Where-Object { $_.name -eq 'Codex' })[0]
        Assert-That ($switch.toggle -eq 'On') "the Codex switch reads '$($switch.toggle)' after a refused change, expected On: it must snap back to what is installed."
        Assert-That ((Count-Journal 'sent agents remove --runner codex --json') -eq 0) 'the change that was refused while Go worked was sent.'
        Save-SettledWindow "$Name-held" $process
        New-Item -ItemType File -Path "$report.release" | Out-Null
        Wait-Until { (Count-Journal 'done install gemini') -ge 1 } 20 "${Name}: the held change did not finish once it was released."
        Assert-That ((Count-Journal 'said Updating…') -eq 1) "'Updating…' was said $(Count-Journal 'said Updating…') times, expected once: $(Read-Journal | Out-String)"
        Assert-That ((Count-Journal $saved) -eq 1 -and (Count-Journal 'sent agents install --runner gemini --json') -eq 1) 'the install was sent or told as saved other than once.'
        Give-Keyboard 'Gemini CLI'
        [System.Windows.Forms.SendKeys]::SendWait(' ')
        Wait-Until { (Count-Journal 'done remove gemini') -ge 1 } 20 "${Name}: Space on the Gemini CLI switch did not finish its removal within 20 seconds."
        Assert-That ((Count-Journal 'sent agents remove --runner gemini --json') -eq 1 -and (Count-Journal $saved) -eq 2 -and (Count-Journal 'said Updating…') -eq 1) "the removal was sent, told or said other than once each: $(Read-Journal | Out-String)"
        $after = Read-Controls
        $switch = @($after | Where-Object { $_.name -eq 'Gemini CLI' })[0]
        Assert-That ($switch.toggle -eq 'Off' -and [bool]$switch.focused) "after the removal the Gemini CLI switch reads '$($switch.toggle)', focused '$($switch.focused)'."
        Assert-That (@($after | Where-Object { $_.name -eq 'Codex' })[0].toggle -eq 'On') 'the Codex switch is not as Go has it.'
      }
    }
    if ($Prove -in 'phone-state', 'phone') {
      # Settings > Phone access over the answers Go writes: what it shows in the process, and the controls a screen reader meets, read from outside it. 'phone-state' is a
      # recorded status, whose expected words are in $Login; 'phone' is the walkthrough, which leaves access available with nothing to say but good news.
      $phone = $result.phone
      Assert-That ($null -ne $phone) 'the Phone access page reported nothing.'
      Assert-That ($phone.fits -eq 'yes' -and $phone.horizontalScroll -eq 'no') "a control is outside the page's width (fits: $($phone.fits)) or the page scrolls sideways ($($phone.horizontalScroll))."
      if ($Prove -eq 'phone') {
        $proof = $result.phoneProof
        Assert-That ($null -ne $proof) 'the Phone access walkthrough did not run.'
        $checks = if ($proof.PSObject.Properties['Checks']) { @($proof.Checks.PSObject.Properties) } else { @() }
        if ($proof.PSObject.Properties['Error'] -and $proof.Error) {
          $passed = @($checks | Where-Object { [bool]$_.Value } | ForEach-Object { $_.Name }) -join '; '
          $seenText = if ($proof.PSObject.Properties['Seen']) { $proof.Seen | ConvertTo-Json -Compress } else { '' }
          throw "${Name}: the Phone access walkthrough stopped after $($checks.Count) checks: $($proof.Error)`n$passed`n$seenText"
        }
        # A walkthrough that quietly checks nothing proves nothing: the page has this many named checks.
        Assert-That ($checks.Count -ge 55) "the Phone access walkthrough ran $($checks.Count) checks, expected at least 55."
        $failed = @($checks | Where-Object { -not [bool]$_.Value } | ForEach-Object { $_.Name })
        if ($failed.Count -gt 0) { throw "${Name}: the Phone access page failed these checks: $($failed -join '; ')`n$($proof.Seen | ConvertTo-Json -Compress)`n$($result.phone | ConvertTo-Json -Compress)" }
        $Login = @{ word = 'Available over HTTPS on your home LAN'; switch = 'on'; switchEnabled = 'yes'; failure = ''; firewall = ''; button = 'Update password'; address = 'https://192.168.1.20:8443/'; openEnabled = 'yes'; reveal = 'yes' }
      }
      foreach ($key in $Login.Keys) { Assert-That ($phone.$key -eq $Login[$key]) "the Phone access page's $key is '$($phone.$key)', expected '$($Login[$key])'." }
      $uia = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'test-windows-app-uia.ps1') -ProcessId $process.Id -Controls) | ConvertFrom-Json
      if ($LASTEXITCODE -ne 0) { throw "${Name}: the UI Automation read of the Phone access page failed." }
      Write-Host "$Name UIA: $($uia | ConvertTo-Json -Depth 5 -Compress)"
      $byName = @{}; foreach ($control in @($uia)) { if (-not $byName.ContainsKey($control.name)) { $byName[$control.name] = $control } }
      $switch = $byName['Allow phone access']
      Assert-That ($null -ne $switch) "UI Automation has no switch named 'Allow phone access': $(@($uia | ForEach-Object { $_.name }) -join ', ')."
      Assert-That ($switch.toggle -eq $(if ($phone.switch -eq 'on') { 'On' } else { 'Off' }) -and [bool]$switch.enabled -eq ($phone.switchEnabled -eq 'yes')) "the switch reads toggle '$($switch.toggle)', enabled '$($switch.enabled)' to UI Automation, the page shows $($phone.switch), enabled $($phone.switchEnabled)."
      Assert-That ($switch.help -eq $phone.word) "the switch is helped by '$($switch.help)', expected the state word '$($phone.word)'."
      Assert-That ($byName.ContainsKey('Refresh')) 'UI Automation has no Refresh button.'
      Assert-That ($byName.ContainsKey('New password') -and $byName['New password'].type -eq 'ControlType.Edit') "UI Automation has no edit named 'New password': $(@($uia | ForEach-Object { $_.name }) -join ', ')."
      Assert-That ($byName.ContainsKey($phone.button)) "UI Automation has no button named '$($phone.button)'."
      # The walkthrough copied the address, so its button says Copied (the Mac's word) to a screen reader as well.
      $copyName = if ($Prove -eq 'phone') { 'Copied' } else { 'Copy address' }
      Assert-That ($byName.ContainsKey($copyName) -eq ($phone.address -ne '')) "UI Automation's $copyName button is $($byName.ContainsKey($copyName)), the page shows the address '$($phone.address)'."
      Assert-That ($byName.ContainsKey('Show in Explorer') -eq ($phone.reveal -eq 'yes')) "UI Automation's Show in Explorer button is $($byName.ContainsKey('Show in Explorer')), the page shows it: $($phone.reveal)."
      Assert-That (-not $byName.ContainsKey('Show in Finder') -and -not $byName.ContainsKey('Share certificate')) 'the page offers the Mac''s Finder or share sheet.'
    }
    if ($Prove -eq 'panel') {
      # The quick panel and the icon menu, proved in the process through their controls and UI Automation providers: what it did when it was hidden, how it was placed, what it
      # shows, where the keyboard went, what the menu has. Escape and real clicks are proved below, from outside, with real input.
      $proof = $result.panel
      Assert-That ($null -ne $proof) 'the quick panel proof did not run.'
      $checks = if ($proof.PSObject.Properties['Checks']) { @($proof.Checks.PSObject.Properties) } else { @() }
      if ($proof.PSObject.Properties['Error'] -and $proof.Error) {
        $passed = @($checks | Where-Object { [bool]$_.Value } | ForEach-Object { $_.Name }) -join '; '
        throw "${Name}: the quick panel proof stopped after $($checks.Count) checks: $($proof.Error)`n$passed`n$($proof.Seen | ConvertTo-Json -Compress)"
      }
      # Exactly the checks the proof has (a count, so a check that silently does not run fails here): 78.
      Assert-That ($checks.Count -eq 78) "the quick panel proof ran $($checks.Count) checks, expected 78."
      $failed = @($checks | Where-Object { -not [bool]$_.Value } | ForEach-Object { $_.Name })
      if ($failed.Count -gt 0) { throw "${Name}: the quick panel failed these checks: $($failed -join '; ')`n$($proof.Seen | ConvertTo-Json -Compress)" }
    }
    if ($Prove -in 'assist-consent', 'assist-answer', 'assist') {
      # Ask agent over the report and the answer Go wrote: what the dialog shows in the process, and the controls a screen reader meets, read from outside it.
      # 'assist-consent' is the report before Send, 'assist-answer' the answer after it, and 'assist' the walkthrough, which ends on an answer.
      $assist = $result.assist
      Assert-That ($null -ne $assist) 'Ask agent reported nothing.'
      Assert-That ($assist.title -eq 'Ask agent' -and $assist.phase -eq 'Idle') "the dialog is '$($assist.title)' in phase $($assist.phase)."
      if ($Prove -eq 'assist') {
        $proof = $result.assistProof
        Assert-That ($null -ne $proof) 'the Ask agent walkthrough did not run.'
        $checks = if ($proof.PSObject.Properties['Checks']) { @($proof.Checks.PSObject.Properties) } else { @() }
        if ($proof.PSObject.Properties['Error'] -and $proof.Error) {
          $passed = @($checks | Where-Object { [bool]$_.Value } | ForEach-Object { $_.Name }) -join '; '
          $seenText = if ($proof.PSObject.Properties['Seen']) { $proof.Seen | ConvertTo-Json -Compress } else { '' }
          throw "${Name}: the Ask agent walkthrough stopped after $($checks.Count) checks: $($proof.Error)`n$passed`n$seenText"
        }
        # A proof that quietly checks nothing proves nothing: the walkthrough has this many named checks.
        Assert-That ($checks.Count -ge 40) "the Ask agent walkthrough ran $($checks.Count) checks, expected at least 40."
        $failed = @($checks | Where-Object { -not [bool]$_.Value } | ForEach-Object { $_.Name })
        if ($failed.Count -gt 0) { throw "${Name}: Ask agent failed these checks: $($failed -join '; ')`n$($proof.Seen | ConvertTo-Json -Compress)`n$($result.assist | ConvertTo-Json -Compress)" }
      }
      $answered = $Prove -ne 'assist-consent'
      Assert-That ($assist.picker -eq 'Codex, Claude Code' -and $assist.pickerChoice -eq 'Claude Code') "the harness picker lists '$($assist.picker)' and shows '$($assist.pickerChoice)'."
      Assert-That ($assist.custom -eq 'no' -and $assist.names -eq 'off' -and $assist.namesNote.StartsWith('Projects, groups and workloads are sent as project-1')) "the consent part shows custom '$($assist.custom)', names '$($assist.names)', '$($assist.namesNote)'."
      Assert-That ($assist.send -eq 'yes' -and $assist.stop -eq 'no' -and $assist.failure -eq '' -and $assist.raw -eq '') "Send is '$($assist.send)', Stop '$($assist.stop)', failure '$($assist.failure)', raw '$($assist.raw)'."
      Assert-That ($assist.exact -match '^Exact text to send \(\d+(\.\d)? KB\)$') "the exact text's heading is '$($assist.exact)'."
      if ($answered) {
        Assert-That ($assist.suggestions -eq '7' -and $assist.sendIsDefault -eq 'no') "the answer shows $($assist.suggestions) suggestions, and Send is default: $($assist.sendIsDefault)."
        # The keyboard is on the answer's own region, never on an Apply (and Return, with no default button, applies nothing).
        Assert-That ($assist.focusIsRegion -eq 'yes') "the keyboard is on '$($assist.focus)', not the answer's region."
      } else {
        Assert-That ($assist.suggestions -eq '0' -and $assist.sendIsDefault -eq 'yes') "before Send there are $($assist.suggestions) suggestions, and Send is default: $($assist.sendIsDefault)."
      }
      $uia = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'test-windows-app-uia.ps1') -ProcessId $process.Id -Controls) | ConvertFrom-Json
      if ($LASTEXITCODE -ne 0) { throw "${Name}: the UI Automation read of Ask agent failed." }
      Write-Host "$Name UIA: $($uia | ConvertTo-Json -Depth 5 -Compress)"
      $byName = @{}; foreach ($control in @($uia)) { if (-not $byName.ContainsKey($control.name)) { $byName[$control.name] = $control } }
      foreach ($expected in 'Send', 'Close') { Assert-That ($byName.ContainsKey($expected) -and [bool]$byName[$expected].enabled) "UI Automation has no usable button named '$expected': $(@($uia | ForEach-Object { $_.name }) -join ', ')." }
      Assert-That (-not $byName.ContainsKey('Stop')) 'UI Automation has a Stop button although no harness runs.'
      Assert-That ($byName.ContainsKey('Harness') -and $byName['Harness'].type -eq 'ControlType.ComboBox' -and [bool]$byName['Harness'].enabled) "UI Automation reads the harness picker as '$($byName['Harness'] | ConvertTo-Json -Compress)'."
      Assert-That ($byName.ContainsKey('Include names') -and $byName['Include names'].toggle -eq 'Off' -and [bool]$byName['Include names'].enabled) "UI Automation reads Include names as '$($byName['Include names'] | ConvertTo-Json -Compress)'."
      Assert-That ($byName.ContainsKey('Command') -and $byName['Command'].type -eq 'ControlType.Edit' -and $byName['Command'].value -eq $assist.command) "UI Automation reads the command as '$($byName['Command'].value)', the dialog shows '$($assist.command)'."
      Assert-That ($byName.ContainsKey('The text sent to the harness') -and $byName['The text sent to the harness'].value.StartsWith('You are helping tune Agent Queue') -and $byName['The text sent to the harness'].value.Length -gt 1000) 'UI Automation does not read the exact text.'
      # The curly quotes and the arrow in an Apply's name are not in the console's code page, so they are matched as a few characters of any kind here; the walkthrough compares them exactly.
      $applies = @($uia | Where-Object { $_.name -like 'Apply suggestion *' })
      if ($answered) {
        Assert-That ($applies.Count -eq 6) "UI Automation found $($applies.Count) Apply buttons, expected 6 (the seventh suggestion is a note): $(@($uia | ForEach-Object { $_.name }) -join ', ')."
        Assert-That ((($applies | ForEach-Object { [regex]::Match($_.name, '^Apply suggestion (\d+): ').Groups[1].Value }) -join ',') -eq '1,2,3,4,5,7') "the Apply buttons are numbered '$((($applies | ForEach-Object { $_.name }) -join ' | '))'."
        Assert-That (@($applies | Where-Object { $_.name -match '^Apply suggestion 4: Limit 3 \S{1,4} 2$' }).Count -eq 1 -and @($applies | Where-Object { $_.name -match '^Apply suggestion 1: Merge \S{1,4}label-LABELSECRET\S{1,4} \(other-private-repo\) into \S{1,4}go test' }).Count -eq 1) "the Apply names are '$((($applies | ForEach-Object { $_.name }) -join ' | '))'."
        Assert-That (@($applies | Where-Object { -not [bool]$_.enabled }).Count -eq 0) 'an Apply is disabled (the walkthrough ends on a change Go refused, which can be tried again).'
        # From outside the process: no Apply has the keyboard. (The walkthrough ends after a click on one, which keeps the keyboard where the person's click was.)
        if ($Prove -ne 'assist') { Assert-That (@($applies | Where-Object { [bool]$_.focused }).Count -eq 0) "UI Automation says $(@($applies | Where-Object { [bool]$_.focused } | ForEach-Object { $_.name }) -join ', ') has the keyboard." }
      } else {
        Assert-That ($applies.Count -eq 0) "UI Automation found Apply buttons before Send: $(($applies | ForEach-Object { $_.name }) -join ' | ')."
      }
    }
    if ($Prove -like 'learning*') {
      # Learning over the groups and the group Go wrote: what the page shows in the process, and with its proof how it behaves.
      $learning = $result.learning
      Assert-That ($null -ne $learning) 'the Learning page reported nothing.'
      Assert-That ([bool]$result.learningListening) 'the Learning page is not listening to its session.'
      Assert-That ($learning.error -eq '') "the Learning page shows the failure '$($learning.error)'."
      Assert-That ($learning.text -cnotmatch 'Mac') "the Learning page names the Mac: $($learning.text)"
      $groups = @(if ($learning.rows) { $learning.rows -split ' \| ' })
      switch ($Prove) {
        'learning-empty' {
          Assert-That ($groups.Count -eq 0 -and $learning.status -eq 'Nothing learned yet | Learning fills as jobs run through the queue with resource monitoring on.') "the empty Learning page shows '$($learning.status)' and $($groups.Count) groups."
          Assert-That ($learning.group -eq '' -and $learning.pageLabel -eq 'No learned workloads') "the empty page shows the group '$($learning.group)' and the label '$($learning.pageLabel)'."
        }
        default {
          # The proof changes a recorded copy of the groups (a merge takes one away and two splits add two), so it ends with eight.
          $count = if ($Prove -eq 'learning-proof') { 8 } else { 7 }
          Assert-That ($groups.Count -eq $count -and $groups[0] -like 'Edited tests / Unknown confidence / big,Go,tests / 4 runs · 2 incomplete · peak 1 GiB · 1 CPU core · last run *') "the Learning page shows $($groups.Count) groups, the first '$($groups[0])'."
          Assert-That ($learning.pageLabel -eq "1–$count of $count") "the page label is '$($learning.pageLabel)'."
        }
      }
      switch ($Prove) {
        'learning' { Assert-That ($learning.group -eq 'Edited tests' -and $learning.groupIsThePage -eq 'False' -and $learning.narrow -eq 'False') "the first group is '$($learning.group)', as the page: $($learning.groupIsThePage), narrow: $($learning.narrow)." }
        'learning-parameters' {
          Assert-That ($learning.group -eq 'project · go tests' -and $learning.groupIsThePage -eq 'False') "the group is '$($learning.group)', as the page: $($learning.groupIsThePage)."
          foreach ($word in 'Pinned as significant', 'Kept apart by your pin. Only one workload has it.', 'Runs with it use 8× more memory than runs without it (8 against 8 runs).', 'Runs with it use 8× less memory than runs without it (8 against 8 runs).', 'Find a workload in this group') {
            Assert-That ($learning.text.Contains($word)) "the group's parameters do not say '$word'."
          }
        }
        'learning-narrow' { Assert-That ($learning.group -eq '' -and $learning.groupIsThePage -eq 'False' -and $learning.narrow -eq 'True') "a narrow window opened the group '$($learning.group)' over the list (as the page: $($learning.groupIsThePage))." }
        'learning-group-narrow' { Assert-That ($learning.group -eq 'project · go tests' -and $learning.groupIsThePage -eq 'True' -and $learning.narrow -eq 'True') "the group '$($learning.group)' is not the page in a narrow window (as the page: $($learning.groupIsThePage))." }
      }
      if ($Prove -eq 'learning-proof') {
        $proof = $result.learningProof
        Assert-That ($null -ne $proof) 'the Learning page proof did not run.'
        $checks = if ($proof.PSObject.Properties['Checks']) { @($proof.Checks.PSObject.Properties) } else { @() }
        if ($proof.PSObject.Properties['Error'] -and $proof.Error) {
          $passed = @($checks | Where-Object { [bool]$_.Value } | ForEach-Object { $_.Name }) -join '; '
          $seenText = if ($proof.PSObject.Properties['Seen']) { $proof.Seen | ConvertTo-Json -Compress } else { '' }
          throw "${Name}: the Learning page proof stopped after $($checks.Count) checks: $($proof.Error)`n$passed`n$seenText"
        }
        # A proof that quietly checks nothing proves nothing: the page has this many named checks.
        Assert-That ($checks.Count -ge 129) "the Learning page proof ran $($checks.Count) checks, expected at least 129."
        $failed = @($checks | Where-Object { -not [bool]$_.Value } | ForEach-Object { $_.Name })
        if ($failed.Count -gt 0) { throw "${Name}: the Learning page failed these checks: $($failed -join '; ')`n$($proof.Seen | ConvertTo-Json -Compress)`n$($result.learning | ConvertTo-Json -Compress)" }
      }
    }
    if ($Prove -in 'permissions-state', 'permissions') {
      # Settings > Permissions: the two rows in the process (Go's firewall sentence as written, Windows' notifications answer) and the controls from outside it.
      $permissions = $result.permissions
      Assert-That ($null -ne $permissions) 'the Permissions page reported nothing.'
      Assert-That ($permissions.title -eq 'Agent Queue asks for no permissions itself') "the card says '$($permissions.title)'."
      Assert-That ($permissions.fits -eq 'yes' -and $permissions.horizontalScroll -eq 'no') "a control is outside the page's width (fits: $($permissions.fits)) or the page scrolls sideways ($($permissions.horizontalScroll))."
      Assert-That ($permissions.local -eq '') "the Permissions page shows the failure '$($permissions.local)'."
      if ($Prove -eq 'permissions') {
        $proof = $result.permissionsProof
        Assert-That ($null -ne $proof) 'the Permissions page proof did not run.'
        $checks = if ($proof.PSObject.Properties['Checks']) { @($proof.Checks.PSObject.Properties) } else { @() }
        if ($proof.PSObject.Properties['Error'] -and $proof.Error) {
          $passed = @($checks | Where-Object { [bool]$_.Value } | ForEach-Object { $_.Name }) -join '; '
          $seenText = if ($proof.PSObject.Properties['Seen']) { $proof.Seen | ConvertTo-Json -Compress } else { '' }
          throw "${Name}: the Permissions page proof stopped after $($checks.Count) checks: $($proof.Error)`n$passed`n$seenText"
        }
        Assert-That ($checks.Count -ge 14) "the Permissions page proof ran $($checks.Count) checks, expected at least 14."
        $failed = @($checks | Where-Object { -not [bool]$_.Value } | ForEach-Object { $_.Name })
        if ($failed.Count -gt 0) { throw "${Name}: the Permissions page failed these checks: $($failed -join '; ')`n$($proof.Seen | ConvertTo-Json -Compress)`n$($result.permissions | ConvertTo-Json -Compress)" }
        $Login = @{ firewallWord = 'Allowed'; notificationsWord = 'Available' }
      }
      foreach ($key in $Login.Keys) { Assert-That ($permissions.$key -eq $Login[$key]) "the Permissions page's $key is '$($permissions.$key)', expected '$($Login[$key])'." }
      Assert-That ($permissions.firewallName -eq "Windows Firewall. $($permissions.firewallWord)$(if ($permissions.firewallSentence) { '. ' + $permissions.firewallSentence })") "the firewall row is named '$($permissions.firewallName)' to UI Automation."
      $uia = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'test-windows-app-uia.ps1') -ProcessId $process.Id -Controls) | ConvertFrom-Json
      if ($LASTEXITCODE -ne 0) { throw "${Name}: the UI Automation read of the Permissions page failed." }
      $byName = @{}; foreach ($control in @($uia)) { if (-not $byName.ContainsKey($control.name)) { $byName[$control.name] = $control } }
      foreach ($expected in 'Refresh', 'Open Windows Security', 'Open Notification Settings') { Assert-That ($byName.ContainsKey($expected) -and [bool]$byName[$expected].enabled) "UI Automation has no usable button named '$expected': $(@($uia | ForEach-Object { $_.name }) -join ', ')." }
    }
    if ($Prove -like 'setup-*') {
      # The setup page over a recorded answer of `setup next` (Go's own, native/tests/fixtures/setup-next-windows-*.json): what it shows in the process, then the controls from
      # outside it. 'setup-sound' is a start with a sound install, which shows nothing at all.
      $setup = $result.setup
      Assert-That ($null -ne $setup) 'the setup page reported nothing.'
      if ($Prove -eq 'setup-sound') {
        Assert-That (-not [bool]$setup.everShown -and -not [bool]$setup.pageShown -and [bool]$setup.navigationShown) "a start with a sound install showed the setup page (ever shown: $($setup.everShown))."
        Assert-That ($setup.kind -eq 'Ready' -or $null -eq $setup.kind) "the setup state is '$($setup.kind)'."
      } else {
        Assert-That ([bool]$setup.pageShown -and -not [bool]$setup.navigationShown) 'the setup page is not up in place of the navigation view.'
        Assert-That (-not $result.startupBar) "the startup bar shows '$($result.startupBar)' over the setup page."
        if ($Prove -like 'setup-issue*') {
          Assert-That ($setup.kind -eq 'Attention' -and $setup.headline -eq 'Review these requirements before continuing.') "the setup page says '$($setup.headline)' ($($setup.kind))."
          Assert-That (@($setup.issues).Count -eq 1 -and @($setup.issues)[0] -like 'Agent Queue has a file that cannot be verified. agent-remote.exe:*') "the requirements are named $(@($setup.issues) -join ' | ')."
          Assert-That ((@($setup.buttons) -join '|') -eq 'Download current release|Show affected file|Quit|Check again') "the buttons are $(@($setup.buttons) -join '|'), expected the recoveries, Quit and Check again."
          Assert-That ($setup.focus -eq 'button Check again') "the keyboard is on '$($setup.focus)' when the page arrives, expected Check again ($($setup.focusWish))."
          $expectedControls = @('Download current release', 'Show affected file', 'Quit', 'Check again')
        } else {
          Assert-That ($setup.kind -eq 'Ready' -and $setup.headline -eq 'Agent Queue is set up.' -and $setup.note -eq 'The installation is sound and nothing is waiting.') "the setup page says '$($setup.headline)' / '$($setup.note)' ($($setup.kind))."
          Assert-That (@($setup.issues).Count -eq 0) 'the all-good page lists a requirement.'
          Assert-That ((@($setup.buttons) -join '|') -eq 'Quit|Check again|Done') "the buttons are $(@($setup.buttons) -join '|'), expected Quit, Check again and Done."
          Assert-That ($setup.focus -eq 'button Done') "the keyboard is on '$($setup.focus)' when the page arrives, expected Done ($($setup.focusWish))."
          # The page is mostly one colour by design, so it proves it is drawn through its parts: the capture below must show each of them, with real bounds, not one colour.
          $named = @($setup.regions | ForEach-Object { $_.name })
          foreach ($part in 'headline', 'note', 'Quit', 'Check again', 'Done') { Assert-That ($named -contains $part) "the page reports no bounds for '$part': $($named -join ', ')." }
          foreach ($region in @($setup.regions)) { Assert-That ($region.width -gt 0 -and $region.height -gt 0) "the '$($region.name)' part has no size: $($region | ConvertTo-Json -Compress)." }
          $expectedControls = @('Quit', 'Check again', 'Done')
        }
        Assert-That (-not [bool]$setup.checking) 'the setup page is still checking.'
        $uia = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'test-windows-app-uia.ps1') -ProcessId $process.Id -Controls) | ConvertFrom-Json
        if ($LASTEXITCODE -ne 0) { throw "${Name}: the UI Automation read of the setup page failed." }
        $byName = @{}; foreach ($control in @($uia)) { if (-not $byName.ContainsKey($control.name)) { $byName[$control.name] = $control } }
        foreach ($expected in $expectedControls) { Assert-That ($byName.ContainsKey($expected) -and [bool]$byName[$expected].enabled) "UI Automation has no usable button named '$expected': $(@($uia | ForEach-Object { $_.name }) -join ', ')." }
        if ($Prove -like '*-proof') {
          $proof = $result.setupProof
          Assert-That ($null -ne $proof) 'the setup page proof did not run.'
          $checks = if ($proof.PSObject.Properties['Checks']) { @($proof.Checks.PSObject.Properties) } else { @() }
          if ($proof.PSObject.Properties['Error'] -and $proof.Error) {
            $passed = @($checks | Where-Object { [bool]$_.Value } | ForEach-Object { $_.Name }) -join '; '
            $seenText = if ($proof.PSObject.Properties['Seen']) { $proof.Seen | ConvertTo-Json -Compress } else { '' }
            throw "${Name}: the setup page proof stopped after $($checks.Count) checks: $($proof.Error)`n$passed`n$seenText"
          }
          Assert-That ($checks.Count -ge 22) "the setup page proof ran $($checks.Count) checks, expected at least 22."
          $failed = @($checks | Where-Object { -not [bool]$_.Value } | ForEach-Object { $_.Name })
          if ($failed.Count -gt 0) { throw "${Name}: the setup page failed these checks: $($failed -join '; ')`n$($proof.Seen | ConvertTo-Json -Compress)`n$($result.setup | ConvertTo-Json -Compress)" }
        }
      }
    }
    if ($Prove -eq 'permissions-live') {
      # Windows' own answer, read by the app on this machine: whatever it says, the row is not left at Checking… and claims one of the words Windows can give.
      $permissions = $result.permissions
      Assert-That ($null -ne $permissions) 'the Permissions page reported nothing.'
      Assert-That ($permissions.notificationsWord -in 'Available', 'Turned off', 'Turned off by policy', 'Not available', 'Unknown') "the notifications row says '$($permissions.notificationsWord)' about Windows' own answer."
      Write-Host "$Name notifications on this machine: $($permissions.notificationsWord): $($permissions.notificationsSentence)"
    }
    if ($Prove -eq 'login') {
      # A recorded registry state, read from outside the process: the switch with its toggle state and whether it can be used, and Startup apps.
      $uia = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'test-windows-app-uia.ps1') -ProcessId $process.Id -Controls) | ConvertFrom-Json
      if ($LASTEXITCODE -ne 0) { throw "${Name}: the UI Automation read of the General page failed." }
      $byName = @{}; foreach ($control in @($uia)) { if (-not $byName.ContainsKey($control.name)) { $byName[$control.name] = $control } }
      $switch = 'Open Agent Queue at sign-in'
      Assert-That ($byName.ContainsKey($switch)) "UI Automation has no control named '$switch': $(@($uia | ForEach-Object { $_.name }) -join ', ')."
      $general = $result.general
      Assert-That ($general.toggle -eq $Login.toggle -and $general.enabled -eq $Login.enabled -and $general.startupApps -eq $Login.button) "the General page shows $($general | ConvertTo-Json -Compress), expected switch $($Login.toggle), enabled $($Login.enabled), Startup apps $($Login.button)."
      Assert-That ($byName[$switch].toggle -eq $(if ($Login.toggle -eq 'on') { 'On' } else { 'Off' }) -and [bool]$byName[$switch].enabled -eq ($Login.enabled -eq 'yes')) "the switch reads toggle '$($byName[$switch].toggle)', enabled '$($byName[$switch].enabled)' to UI Automation."
      Assert-That ($byName.ContainsKey('Open Startup apps') -eq ($Login.button -eq 'shown')) "UI Automation's Open Startup apps button is $($byName.ContainsKey('Open Startup apps')), expected $($Login.button)."
      Assert-That ($general.state -eq $Login.state) "the General page says '$($general.state)'."
    }
    if ($Prove -eq 'hint') {
      $hint = $result.queueHint
      Assert-That ($null -ne $hint -and [bool]$hint.Shown -and $hint.Text -eq 'Advice: lower to 1') "the Queue page's advice hint says $($hint | ConvertTo-Json -Compress)."
      Assert-That ($hint.Name -eq 'Advice: lower to 1. Lower the limit to 1: queue jobs put memory under pressure for 20% of the time at the limit.') "the hint is named '$($hint.Name)'."
      # The reason is also the limit menu's tooltip (shown on keyboard focus) and help text, so it is reached without hovering the hint.
      $reason = 'Lower the limit to 1: queue jobs put memory under pressure for 20% of the time at the limit.'
      Assert-That ($hint.Help.EndsWith($reason) -and $hint.Tip -eq $hint.Help) "the limit menu's help is '$($hint.Help)' and its tooltip '$($hint.Tip)', expected them to end with the advice's reason."
    }
    if ($Prove -eq 'meters') {
      Assert-That ($null -ne $result.queueHint -and -not [bool]$result.queueHint.Shown -and -not $result.queueHint.Help.Contains('Lower the limit to 1')) 'the advice hint or its reason shows although no advice is about the limit.'
      $notes = $result.queueNotes
      Assert-That ($null -ne $notes -and [bool]$notes.Shown -and $notes.Text -eq 'Over headroom · Swap brake' -and $notes.Name -eq 'Over headroom · Swap brake') "the Queue page's notes button says '$($notes.Text)'."
      $meters = $result.queueMeters
      Assert-That ($null -ne $meters) 'the Queue page shows no host meters.'
      Assert-That ($meters.Memory -eq '1.2 GiB free' -and $meters.Pressure -eq ' · pressure high' -and $meters.Cpu -eq '2.5/8 cores' -and $meters.TopApp -eq 'Using the most: Containers and VMs 4 GiB') "the Queue page's meters say $($meters | ConvertTo-Json -Compress)."
      Assert-That ($meters.Name -eq 'Pressure high · 1.2 GiB available · CPU 2.5/8 cores · Collecting rates. Using the most: Containers and VMs 4 GiB. Fixture resource controller') "the meters are named '$($meters.Name)'."
    }
    if ($TrayMenu) {
      # The quick panel or the icon menu is open (a WinUI flyout, drawn in the theme the window has): capture the whole screen, where it stands over the taskbar. The app says it
      # is open and drawn in <report>.flyout, which this waits on.
      $flyoutFile = New-Object FileWaiter "$report.flyout"
      try {
        $flyoutFile.Watch($process)
        $said = $flyoutFile.WaitForLines(1, 30, "${Name}: the flyout never reported itself open")
      } finally { $flyoutFile.Dispose() }
      $flyout = ($said -join "`n") | ConvertFrom-Json
      Assert-That ([bool]$flyout.open) "the $($flyout.kind) is not open."
      if ($flyout.kind -eq 'panel') {
        if ($StartupBar) { Assert-That ($flyout.startup -eq $StartupBar) "the quick panel's startup line says '$($flyout.startup)', expected '$StartupBar'." }
        if ($StartupBar -eq $finishingLine) { Assert-That ($flyout.startupAction -eq 'Stop waiting') "the quick panel's startup button is '$($flyout.startupAction)'." }
        Assert-That ($null -ne $flyout.frame -and $flyout.frame.Width -gt 0 -and $flyout.frame.Height -gt 0) 'the quick panel has no window frame.'
        # Nothing scrolls while everything fits: the body can scroll only when the window had to be cut to the work area, or the body reached its 400.
        Assert-That ($flyout.scrolls -or $flyout.extent -ge 400 -or $flyout.scrollable -lt 0.5) "the quick panel can scroll $($flyout.scrollable) of a body $($flyout.extent) tall although everything fits."
        $work = [System.Windows.Forms.Screen]::PrimaryScreen.WorkingArea
        Assert-That ($flyout.frame.X -ge $work.X -and $flyout.frame.Y -ge $work.Y -and ($flyout.frame.X + $flyout.frame.Width) -le ($work.X + $work.Width) -and ($flyout.frame.Y + $flyout.frame.Height) -le ($work.Y + $work.Height)) "the quick panel $($flyout.frame | ConvertTo-Json -Compress) is not inside the work area $work."
      } else {
        $expected = @('Open Agent Queue|enabled', 'Settings…|enabled', 'Report a Problem…|enabled', '-', 'Quitting stops the queue. Running jobs continue; the queue reopens paused if any were active.|disabled', 'Quit Agent Queue|enabled')
        $got = @($flyout.rows | ForEach-Object { if ($_ -eq '-') { '-' } else { $parts = $_ -split '\|'; "$($parts[0])|$($parts[2])" } })
        # While a quit waits for the helpers only Stop waiting and the quit note remain.
        if ($StartupBar -eq $finishingLine) { $expected = @("$StartupBar|disabled", 'Stop waiting|enabled', '-', $expected[4]) }
        Assert-That ((@($got | Select-Object -Last $expected.Count) -join "`n") -eq ($expected -join "`n")) "the menu's rows are $($flyout.rows -join ' / ')."
        # While the helpers start or could not, their line is above the items, disabled, with Retry for a failure.
        if ($StartupBar -and $StartupBar -ne $finishingLine) { Assert-That ($got.Count -eq ($expected.Count + 3) -and $got[0] -eq "$StartupBar|disabled" -and $got[1] -eq 'Retry|enabled' -and $got[2] -eq '-') "the menu's startup rows are $($got[0..2] -join ' / ')." }
      }
      Save-SettledScreen $Name
      return
    }
    $process.Refresh()
    if ($process.HasExited) { throw "${Name}: the app exited." }
    if ($process.MainWindowHandle -eq 0) { throw "${Name}: the app has no main window." }
    [void][Native]::SetForegroundWindow($process.MainWindowHandle)
    # A page that is mostly one colour by design proves it is drawn by its parts. Which page that is, is read from the report (the setup page, with all well), never from
    # the name of a case, so a case added later, in either theme, is judged the same way.
    $parts = if ($result.setup.pageShown -and $result.setup.kind -eq 'Ready') { @($result.setup.regions) } else { @() }
    # The page in the state a proof ends in is the page of the case that has no proof, pixel for pixel; the guard against a copy of another case's frame would, rightly, refuse it.
    if ($Prove -like 'setup-*-proof') {
      Write-Host "${Name}: proved; the page in this state is captured by the case without the proof."
      return
    }
    Save-SettledWindow $Name $process $parts $CapturedBy
  } catch {
    Save-Screen $Name
    throw
  } finally {
    if (-not $process.HasExited) { Stop-Process -Id $process.Id -Force; $process.WaitForExit() }
  }
}

# ---- Single instance and reopen, keyboard shortcuts and app commands (WP10) --------------------------------------------------------------------
# The waits below are on events: a file's change (the report, the command log), a process's exit (a second launch ends once the running app has
# answered, which is after it showed the window) and UI Automation's window-opened event (the launcher's message box). None is a sleep or a
# poll on a clock; the timeouts only bound how long a failure takes to be reported.
Add-Type -TypeDefinition @'
using System;
using System.Diagnostics;
using System.IO;
using System.Runtime.InteropServices;
using System.Threading;
using Microsoft.Win32.SafeHandles;

public sealed class FileWaiter : IDisposable {
  private readonly FileSystemWatcher watcher;
  private readonly AutoResetEvent changed = new AutoResetEvent(false);
  private readonly string path;
  private ManualResetEvent exited;
  private Process process;

  public FileWaiter(string path) {
    this.path = path;
    watcher = new FileSystemWatcher(Path.GetDirectoryName(path), Path.GetFileName(path));
    watcher.NotifyFilter = NotifyFilters.FileName | NotifyFilters.LastWrite | NotifyFilters.Size | NotifyFilters.CreationTime;
    FileSystemEventHandler signal = delegate(object sender, FileSystemEventArgs args) { changed.Set(); };
    watcher.Created += signal;
    watcher.Changed += signal;
    watcher.EnableRaisingEvents = true;
  }

  // Ends the wait early, with an error, if this process exits first.
  public void Watch(Process watched) {
    process = watched;
    exited = new ManualResetEvent(false);
    exited.SafeWaitHandle = new SafeWaitHandle(watched.Handle, false);
  }

  public string[] Lines() {
    try {
      using (var stream = new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite))
      using (var reader = new StreamReader(stream)) {
        return reader.ReadToEnd().Split(new char[] { '\n' }, StringSplitOptions.RemoveEmptyEntries);
      }
    } catch (IOException) { return new string[0]; }
  }

  // Waits until the file has this many lines (the report: one or more), and returns them.
  public string[] WaitForLines(int count, int seconds, string what) {
    DateTime deadline = DateTime.UtcNow.AddSeconds(seconds);
    while (true) {
      string[] lines = Lines();
      if (lines.Length >= count) return lines;
      double left = (deadline - DateTime.UtcNow).TotalMilliseconds;
      if (left <= 0) throw new TimeoutException(what + ": " + count + " line(s) never came within " + seconds + " seconds; there are " + lines.Length + ".");
      WaitHandle[] handles = exited == null ? new WaitHandle[] { changed } : new WaitHandle[] { changed, exited };
      int which = WaitHandle.WaitAny(handles, (int)Math.Min(left, int.MaxValue));
      if (which == 1) {
        // The change that was in flight when the process ended still counts.
        lines = Lines();
        if (lines.Length >= count) return lines;
        throw new InvalidOperationException(what + ": the app exited with code " + process.ExitCode + " before " + count + " line(s) came.");
      }
    }
  }

  public bool Exists { get { return File.Exists(path); } }

  public void Dispose() { watcher.Dispose(); changed.Dispose(); if (exited != null) exited.Dispose(); }
}

public static class Chords {
  [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
  [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr hwnd);
  [DllImport("user32.dll")] public static extern bool IsIconic(IntPtr hwnd);
  [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr hwnd, int command);
  [DllImport("user32.dll")] public static extern void keybd_event(byte key, byte scan, uint flags, UIntPtr extra);

  // Real key input to whichever window is in the foreground: the keys go down in order and come up in reverse, as a person's chord does.
  public static void Chord(params byte[] keys) {
    for (int i = 0; i < keys.Length; i++) keybd_event(keys[i], 0, 0, UIntPtr.Zero);
    for (int i = keys.Length - 1; i >= 0; i--) keybd_event(keys[i], 0, 2, UIntPtr.Zero);
  }
}
'@
$VK = @{ Ctrl = 0x11; Alt = 0x12; W = 0x57; R = 0x52; F4 = 0x73; F5 = 0x74; Comma = 0xBC; Escape = 0x1B }
$uiaScript = Join-Path $PSScriptRoot 'test-windows-app-uia.ps1'
$VK.Down = 0x28; $VK.Up = 0x26; $VK.Tab = 0x09; $VK.Shift = 0x10; $VK.Enter = 0x0D
# Real mouse input, and the contrast theme: the quick panel and the icon menu are captured in High Contrast too, which the script turns on for those cases and puts back.
Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class Flyouts {
  [DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y);
  [DllImport("user32.dll")] public static extern void mouse_event(uint flags, int dx, int dy, uint data, UIntPtr extra);
  // A click as the mouse makes it: the pointer moves there, the left button goes down and comes up.
  public static void Click(int x, int y) { SetCursorPos(x, y); mouse_event(0x2, 0, 0, 0, UIntPtr.Zero); mouse_event(0x4, 0, 0, 0, UIntPtr.Zero); }
  [DllImport("user32.dll")] public static extern void keybd_event(byte key, byte scan, uint flags, UIntPtr extra);
  // One key going down or coming up, for a key held while the mouse clicks, or held long enough to repeat.
  public static void Key(int key, bool down) { keybd_event((byte)key, 0, down ? 0u : 2u, UIntPtr.Zero); }

  [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)] public struct HIGHCONTRAST { public uint cbSize; public uint dwFlags; public string lpszDefaultScheme; }
  [DllImport("user32.dll", CharSet = CharSet.Unicode, EntryPoint = "SystemParametersInfoW")] private static extern bool SystemParametersInfo(uint action, uint param, ref HIGHCONTRAST value, uint flags);
  // HCF_AVAILABLE (0x2) with or without HCF_HIGHCONTRASTON (0x1); SPIF_SENDCHANGE (0x2) tells every app, and nothing is written to the profile.
  public static bool HighContrast(bool on) {
    HIGHCONTRAST value = new HIGHCONTRAST();
    value.cbSize = (uint)Marshal.SizeOf(typeof(HIGHCONTRAST));
    value.dwFlags = on ? 0x3u : 0x2u;
    value.lpszDefaultScheme = "High Contrast Black";
    return SystemParametersInfo(0x43, value.cbSize, ref value, 0x2);
  }
}
'@

function Read-Uia([int]$ProcessId, [string]$Mode) {
  # "Invoke:<name>" invokes the control of that name in a flyout; every other mode is a switch of the read.
  $json = if ($Mode -like 'Invoke:*') { & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $uiaScript -ProcessId $ProcessId -Invoke $Mode.Substring(7) } else { & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $uiaScript -ProcessId $ProcessId "-$Mode" }
  if ($LASTEXITCODE -ne 0) { throw "the UI Automation read ($Mode) of process $ProcessId failed." }
  return ($json | ConvertFrom-Json)
}

# A second launch: it ends once the running app has answered (served the request, or refused it), which is after the window was shown.
function Start-Launch([string[]]$Arguments) {
  # Start-Process refuses an empty argument list.
  if ($Arguments.Count -eq 0) { return Start-Process -FilePath $exe -PassThru }
  return Start-Process -FilePath $exe -ArgumentList $Arguments -PassThru
}

function Wait-Exit($Launch, [string]$What) {
  if (-not $Launch.WaitForExit(20000)) {
    # A launch that cannot finish says why in a message box and waits for it to be closed: name the message in the failure.
    $why = try { (Read-Uia $Launch.Id 'Dialog').text } catch { "no message box ($($_.Exception.Message))" }
    $crash = Join-Path $env:LOCALAPPDATA 'AgentQueue\app\crash.log'
    if (Test-Path $crash) { $why += "; crash.log: $(Get-Content -Raw $crash)" }
    if (-not $Launch.HasExited) { Stop-Process -Id $Launch.Id -Force }
    throw "$What did not end within 20 seconds: $why"
  }
  return $Launch.ExitCode
}

# A refused launch says why in a message box and ends once it is closed: read it as the person sees it.
function Invoke-RefusedLaunch([string[]]$Arguments, [string]$Expect, [int]$Status = 2) {
  $launch = Start-Launch $Arguments
  $box = Read-Uia $launch.Id 'Dialog'
  Write-Host "refused launch ($($Arguments -join ' ')): $($box | ConvertTo-Json -Compress)"
  if ($box.text -notlike "*$Expect*") { throw "the launcher's message box says '$($box.text)', expected it to contain '$Expect'." }
  $code = Wait-Exit $launch "the refused launch ($($Arguments -join ' '))"
  if ($code -ne $Status) { throw "the refused launch ($($Arguments -join ' ')) ended with $code, expected $Status." }
}

function Open-LaunchPipe {
  $sid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
  $pipe = New-Object System.IO.Pipes.NamedPipeClientStream('.', "AgentQueue.Launch.$sid", [System.IO.Pipes.PipeDirection]::InOut, [System.IO.Pipes.PipeOptions]::CurrentUserOnly)
  $pipe.Connect(10000)
  return $pipe
}

# The request the launcher sends, sent by hand over the user's own pipe: what a hostile or mistaken client could send the running app.
function Send-Request([string]$Wire) {
  $pipe = Open-LaunchPipe
  try {
    # A request ends at a blank line; the app ends its answer by closing the pipe.
    $bytes = [System.Text.Encoding]::UTF8.GetBytes($Wire + "`n`n")
    # Bounded: a request the app does not take or answer fails here instead of holding the job (the app closes the pipe itself after 5 seconds).
    if (-not $pipe.WriteAsync($bytes, 0, $bytes.Length).Wait(20000)) { throw 'the running app did not take the request within 20 seconds.' }
    $answer = New-Object System.IO.MemoryStream
    if (-not $pipe.CopyToAsync($answer).Wait(20000)) { throw 'the running app did not answer the request within 20 seconds.' }
    return [System.Text.Encoding]::UTF8.GetString($answer.ToArray())
  } finally { $pipe.Dispose() }
}

# A launch that sees a running app sends its request and the app shows the window in front. Each state the window can be in is tried: not shown yet
# (the app started with --background), hidden in the notification area by Ctrl+W and by Alt+F4, minimized, and open on another page. The keys are real
# key input into the foreground window; every command the app runs is written to --command-log, and the wait is on that file.
function Invoke-InstanceCase {
  $name = 'single-instance'
  $report = Join-Path $Output "$name.json"
  $log = Join-Path $Output "$name-commands.log"
  $probe = Join-Path $Output "$name-probe.txt"
  Remove-Item -ErrorAction SilentlyContinue $report, $log, $probe
  $process = $null
  $reports = New-Object FileWaiter $report
  $commands = New-Object FileWaiter $log
  $state = @{ Logged = 0 }
  # Waits for the next command the app records and checks that it is this one.
  function Wait-Command([string]$Id) {
    $state.Logged++
    $lines = $commands.WaitForLines($state.Logged, 30, "${name}: the command '$Id'")
    if ($lines[$state.Logged - 1].Trim() -ne $Id) { throw "${name}: the app ran '$($lines[$state.Logged - 1].Trim())', expected '$Id' (log: $($lines -join ', '))." }
  }
  function Assert-InFront([string]$Step) {
    $process.Refresh()
    $window = $process.MainWindowHandle
    if ($window -eq 0 -or -not [Chords]::IsWindowVisible($window)) { throw "${name}: $Step - the window is not on screen." }
    if ([Chords]::IsIconic($window)) { throw "${name}: $Step - the window is minimized." }
    if ([Chords]::GetForegroundWindow() -ne $window) { throw "${name}: $Step - the window is on screen but not in the foreground." }
  }
  function Assert-Page([string]$Page, [string]$Step) {
    # The Queue item's name carries its counts after a comma.
    $selected = @(Read-Uia $process.Id 'Selected' | ForEach-Object { $_ -replace ',.*$', '' })
    if ($selected -notcontains $Page) { throw "${name}: $Step - the window is on '$($selected -join ', ')', expected '$Page'." }
  }
  try {
    # The app starts as a sign-in launch does: no window, only the notification-area icon.
    $process = Start-Process -FilePath $exe -ArgumentList @('--background', '--status-fixture', $windowsShifted, '--smoke-report', $report, '--fixed-now', $windowsNow, '--culture', 'en-US', '--command-log', $log) -PassThru
    $reports.Watch($process)
    [void]$reports.WaitForLines(1, 90, "${name}: the app's report")
    $result = (Get-Content -Raw $report) | ConvertFrom-Json
    Write-Host "$name report: $(Get-Content -Raw $report)"
    if (-not [bool]$result.trayIconAdded) { throw "${name}: the notification-area icon is not there." }
    if ([bool]$result.windowShown) { throw "${name}: a sign-in launch showed the window." }
    if ([bool]$result.overflowHintShown) { throw "${name}: a sign-in launch showed the first-run hint." }
    $process.Refresh()
    if ($process.MainWindowHandle -ne 0) { throw "${name}: the app has a visible window after a sign-in launch." }

    # A second sign-in launch asks for nothing: it ends at once and wakes nothing.
    $second = Start-Launch @('--background')
    $code = Wait-Exit $second 'a second sign-in launch'
    if ($code -ne 0) { throw "${name}: a second sign-in launch ended with $code; it must ask for nothing." }
    $process.Refresh()
    if ($process.MainWindowHandle -ne 0) { throw "${name}: a second sign-in launch woke the window." }

    # A plain second launch shows the window, in front, with no window open yet.
    $code = Wait-Exit (Start-Launch @()) 'a plain second launch'
    if ($code -ne 0) { throw "${name}: a plain second launch ended with $code." }
    Assert-InFront 'after a plain second launch (nothing shown yet)'
    $window = $process.MainWindowHandle
    Assert-Page 'Queue' 'after a plain second launch'

    # A page asked for by a launch, with the window open: the window goes to it and stays in front.
    $code = Wait-Exit (Start-Launch @('--page', 'Scheduling')) 'a launch for the Scheduling page'
    if ($code -ne 0) { throw "${name}: a launch for a page ended with $code." }
    Assert-InFront 'after --page Scheduling'
    Assert-Page 'Scheduling' 'after --page Scheduling'

    # A client that connects and says nothing keeps a pipe instance for itself: the launches that follow are served by another one, at once, and the
    # app is not stopped by the one that is held.
    $idle = Open-LaunchPipe
    try {
      $code = Wait-Exit (Start-Launch @('--open-window')) 'a launch while another client holds a pipe instance open'
      if ($code -ne 0) { throw "${name}: a launch while another client holds a pipe instance open ended with $code." }
      Assert-InFront 'after a launch while another client held a pipe instance open'
      if ((Send-Request "v1`n--page`nScheduling") -notlike 'Served*') { throw "${name}: a request was not served while another client held a pipe instance open." }
    } finally { $idle.Dispose() }
    if ($process.HasExited) { throw "${name}: the app ended while a client held a pipe instance." }

    # Settings (Ctrl+,) keeps the Settings page the window is on; from any other page it opens General.
    [Chords]::Chord($VK.Ctrl, $VK.Comma); Wait-Command 'settings'
    Assert-Page 'Scheduling' 'after Ctrl+, on a Settings page'
    $code = Wait-Exit (Start-Launch @('--page', 'Queue')) 'a launch for the Queue page'
    if ($code -ne 0) { throw "${name}: a launch for the Queue page ended with $code." }
    Assert-InFront 'after --page Queue'
    Assert-Page 'Queue' 'after --page Queue'
    # Refresh: Ctrl+R and F5, and what a screen reader is told about its key.
    [Chords]::Chord($VK.Ctrl, $VK.R); Wait-Command 'refresh'
    [Chords]::Chord($VK.F5); Wait-Command 'refresh'
    $buttons = @(Read-Uia $process.Id 'Accelerators')
    $refresh = @($buttons | Where-Object { $_.name -eq 'Refresh the queue' })
    if ($refresh.Count -ne 1 -or $refresh[0].acceleratorKey -ne 'Control+R') { throw "${name}: the Queue page's Refresh button reports accelerator key '$(@($refresh | ForEach-Object { $_.acceleratorKey }) -join ', ')', expected Control+R. Buttons: $($buttons | ConvertTo-Json -Compress)" }
    [Chords]::Chord($VK.Ctrl, $VK.Comma); Wait-Command 'settings'
    Assert-Page 'General' 'after Ctrl+, on the Queue page'

    # Ctrl+W hides the window and stops nothing; a launch shows it again, in front.
    [Chords]::Chord($VK.Ctrl, $VK.W); Wait-Command 'close'
    $process.Refresh()
    if ($process.HasExited) { throw "${name}: Ctrl+W stopped the app." }
    if ([Chords]::IsWindowVisible($window)) { throw "${name}: Ctrl+W left the window on screen." }
    $code = Wait-Exit (Start-Launch @()) 'a launch while the window is hidden'
    if ($code -ne 0) { throw "${name}: a launch while the window is hidden ended with $code." }
    Assert-InFront 'after a launch while the window was hidden by Ctrl+W'
    Assert-Page 'General' 'after the window came back'

    # Alt+F4 is the same: the window goes to the notification area, and --open-window brings it back.
    [Chords]::Chord($VK.Alt, $VK.F4); Wait-Command 'close'
    $process.Refresh()
    if ($process.HasExited) { throw "${name}: Alt+F4 stopped the app." }
    if ([Chords]::IsWindowVisible($window)) { throw "${name}: Alt+F4 left the window on screen." }
    $code = Wait-Exit (Start-Launch @('--open-window')) 'a launch with --open-window while the window is hidden'
    if ($code -ne 0) { throw "${name}: --open-window ended with $code." }
    Assert-InFront 'after --open-window while the window was hidden by Alt+F4'

    # A minimized window comes back restored and in front.
    [void][Chords]::ShowWindow($window, 6)
    if (-not [Chords]::IsIconic($window)) { throw "${name}: the window did not minimize." }
    $code = Wait-Exit (Start-Launch @()) 'a launch while the window is minimized'
    if ($code -ne 0) { throw "${name}: a launch while the window is minimized ended with $code." }
    Assert-InFront 'after a launch while the window was minimized'

    # A sign-in launch that names a page is served, with the window hidden or not.
    [Chords]::Chord($VK.Ctrl, $VK.W); Wait-Command 'close'
    $code = Wait-Exit (Start-Launch @('--background', '--page', 'System')) 'a sign-in launch that names a page'
    if ($code -ne 0) { throw "${name}: a sign-in launch that names a page ended with $code." }
    Assert-InFront 'after --background --page System'
    Assert-Page 'System' 'after --background --page System'

    # What a launch cannot ask for: a fixture, a capture, a proof or an unknown page is refused with a message the launcher shows, and the running
    # app reads and writes nothing for it.
    Invoke-RefusedLaunch @('--status-fixture', $windowsShifted, '--smoke-report', $probe) '--status-fixture is not an option'
    Invoke-RefusedLaunch @('--page', 'Queue', '--smoke-report', $probe) '--smoke-report is not an option'
    Invoke-RefusedLaunch @('--page', 'nowhere') 'is not a page: Queue, Learning, System'
    Invoke-RefusedLaunch @('--setup', '--page', 'Queue') 'different windows'
    if (Test-Path $probe) { throw "${name}: a refused launch made the running app write $probe." }
    # And what the launcher would have stopped, sent straight to the app: it refuses it in its own words and does nothing.
    foreach ($hostile in @("--smoke-report`n$probe", "v1`n--smoke-report`n$probe", "v1`n--status-fixture`n$windowsShifted", "v1`n--page`nQueue`n--smoke-report`n$probe", "v1`n--command-log`n$probe", ('v1' + "`n--page`n" + ('x' * 600)))) {
      $reply = Send-Request $hostile
      Write-Host "forwarded '$($hostile -replace "`n", ' ')': $reply"
      if ($reply -notlike 'Refused*The running app refused this launch: *') { throw "${name}: the running app answered '$reply' to a forwarded '$($hostile.Substring(0, [Math]::Min(40, $hostile.Length)))', expected a refusal." }
    }
    if (Test-Path $probe) { throw "${name}: a forwarded request made the running app write $probe." }
    if ((Send-Request "v1`n--page`nLearning") -notlike 'Served*') { throw "${name}: a forwarded --page Learning was not served." }
    Assert-InFront 'after a forwarded --page Learning'
    Assert-Page 'Learning' 'after a forwarded --page Learning'
    if ($process.HasExited) { throw "${name}: the app ended during the launches." }
    Write-Host 'Single instance: every state forwards its request and shows the window in front; Ctrl+W, Alt+F4, Ctrl+, Ctrl+R and F5 each did what they name; refused launches and forwarded options did nothing.'
  } catch {
    Save-Screen $name
    throw
  } finally {
    $reports.Dispose()
    $commands.Dispose()
    if ($null -ne $process -and -not $process.HasExited) { Stop-Process -Id $process.Id -Force; $process.WaitForExit() }
  }
}
Invoke-InstanceCase

# Escape closes a job's detail, as Done does: the key is real input into the window.
function Invoke-DoneKeyCase {
  $name = 'detail-escape'
  $report = Join-Path $Output "$name.json"
  $log = Join-Path $Output "$name-commands.log"
  Remove-Item -ErrorAction SilentlyContinue $report, $log
  $reports = New-Object FileWaiter $report
  $commands = New-Object FileWaiter $log
  $process = $null
  try {
    $process = Start-Process -FilePath $exe -ArgumentList @('--status-fixture', $fixture, '--smoke-report', $report, '--fixed-now', $fixedNow, '--culture', 'en-US', '--command-log', $log, '--open-job', '101') -PassThru
    $reports.Watch($process)
    [void]$reports.WaitForLines(1, 90, "${name}: the app's report")
    $process.Refresh()
    if ($process.MainWindowHandle -eq 0) { throw "${name}: the app has no main window." }
    [void][Native]::SetForegroundWindow($process.MainWindowHandle)
    if ([Chords]::GetForegroundWindow() -ne $process.MainWindowHandle) { throw "${name}: the window is not in the foreground, so a key would not reach it." }
    [Chords]::Chord($VK.Escape)
    $lines = $commands.WaitForLines(1, 30, "${name}: Done")
    if ($lines[0].Trim() -ne 'done') { throw "${name}: Escape ran '$($lines[0].Trim())', expected 'done'." }
    Write-Host 'Escape closed the open detail.'
  } catch {
    Save-Screen $name
    throw
  } finally {
    $reports.Dispose()
    $commands.Dispose()
    if ($null -ne $process -and -not $process.HasExited) { Stop-Process -Id $process.Id -Force; $process.WaitForExit() }
  }
}
Invoke-DoneKeyCase

# ---- The quick panel and the icon menu (WP10) ------------------------------------------------------------------------------------------------
# Both are WinUI flyout windows. What the process can prove of itself it proves in its report (--prove-panel, above); what only the outside can see is done here with real
# input: the keyboard reaching a real window and moving through it, Escape, and a real click on a menu item (the first click must choose it). The waits are on files and
# the process; the bounded polls only read what UI Automation says once the app has said it is there.
function Get-FlyoutWindow($Ui, [string]$Title) { return @($Ui.windows | Where-Object { $_.window -eq $Title }) | Select-Object -First 1 }

# When the app died under a case, what Windows recorded about it (the fault module and code), so a crash names itself in the log.
function Write-CrashEvents {
  try {
    Get-WinEvent -FilterHashtable @{ LogName = 'Application'; ProviderName = 'Application Error', '.NET Runtime'; StartTime = (Get-Date).AddMinutes(-10) } -MaxEvents 3 -ErrorAction Stop | ForEach-Object { Write-Host ($_.Message -replace '\s+', ' ') }
  } catch { Write-Host "no crash event: $($_.Exception.Message)" }
  $log = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'AgentQueue/app/crash.log'
  if (Test-Path $log) { Get-Content -Tail 20 $log | ForEach-Object { Write-Host $_ } }
}

function Wait-Focus([int]$ProcessId, [string]$Name, [string]$What) {
  Wait-Until { (Read-Uia $ProcessId 'Flyout').focused.name -eq $Name } 20 "$What (the keyboard never reached '$Name')"
}

function Invoke-PanelKeysCase {
  $name = 'panel-keys'
  $report = Join-Path $Output "$name.json"
  Remove-Item -ErrorAction SilentlyContinue $report, "$report.panel", "$report.flyout"
  $waiters = @((New-Object FileWaiter $report), (New-Object FileWaiter "$report.panel"), (New-Object FileWaiter "$report.flyout"))
  $reports, $journal, $described = $waiters
  $process = $null
  try {
    $process = Start-Process -FilePath $exe -ArgumentList @('--status-fixture', $windowsShifted, '--smoke-report', $report, '--fixed-now', $windowsNow, '--culture', 'en-US', '--open-panel') -PassThru
    foreach ($waiter in $waiters) { $waiter.Watch($process) }
    [void]$reports.WaitForLines(1, 90, "${name}: the app's report")
    $lines = $journal.WaitForLines(1, 30, "${name}: the panel opening")
    if ($lines[0].Trim() -ne 'panel opened mouse') { throw "${name}: the first thing the panel did was '$($lines[0].Trim())'." }
    $flyout = ($described.WaitForLines(1, 30, "${name}: the panel's description") -join "`n") | ConvertFrom-Json
    $ui = Read-Uia $process.Id 'Flyout'
    $panel = Get-FlyoutWindow $ui 'Agent Queue quick panel'
    if ($null -eq $panel) { throw "${name}: UI Automation has no window named 'Agent Queue quick panel'; it sees: $(@($ui.windows | ForEach-Object { $_.window }) -join ', ')" }
    if ([bool]$panel.offscreen) { throw "${name}: UI Automation says the open panel is off screen." }
    # What a screen reader meets: the gear and Open by name, the running jobs and the counts as two lists of named items.
    $controls = @($panel.items | ForEach-Object { "$($_.type)|$($_.name)" })
    foreach ($expected in 'ControlType.Button|Settings', 'ControlType.Button|Open Agent Queue', 'ControlType.List|Running jobs', 'ControlType.List|Waiting and failed jobs') {
      if ($controls -notcontains $expected) { throw "${name}: UI Automation does not see $expected in the panel; it sees: $($controls -join '; ')" }
    }
    $items = @($panel.items | Where-Object { $_.type -eq 'ControlType.ListItem' })
    if ($items.Count -ne 3 -or $items[0].name -notlike 'Fixture validation*' -or $items[1].name -notlike 'QA session*' -or $items[2].name -ne '1 job waiting') { throw "${name}: the list items are '$(@($items | ForEach-Object { $_.name }) -join "' '")'." }
    # The keyboard: the panel holds it from the moment it opens, on the first job, and arrows, Tab and Shift+Tab move it through the panel in the order it is drawn.
    $handle = [IntPtr][int64]$panel.handle
    if ([Chords]::GetForegroundWindow() -ne $handle) { throw "${name}: the panel is not the foreground window, so a key would not reach it." }
    if ($ui.focused.name -ne $items[0].name) { throw "${name}: the keyboard is on '$($ui.focused.name)' when the panel opens, not on '$($items[0].name)'." }
    [Chords]::Chord($VK.Down)
    Wait-Focus $process.Id $items[1].name 'Down did not move to the second job'
    [Chords]::Chord($VK.Tab)
    Wait-Focus $process.Id '1 job waiting' 'Tab did not move from the jobs to the counts'
    [Chords]::Chord($VK.Tab)
    Wait-Focus $process.Id 'Open Agent Queue' 'Tab did not move from the counts to Open Agent Queue'
    [Chords]::Chord($VK.Shift, $VK.Tab)
    Wait-Focus $process.Id '1 job waiting' 'Shift+Tab did not move back to the counts'
    # Escape closes it and gives the keyboard back to the window that had it.
    [Chords]::Chord($VK.Escape)
    $lines = $journal.WaitForLines(2, 30, "${name}: Escape closing the panel")
    if ($lines[1].Trim() -ne 'panel closed Escape') { throw "${name}: after Escape the panel says '$($lines[1].Trim())'." }
    if ($flyout.previous -ne 0 -and [Chords]::GetForegroundWindow() -ne [IntPtr][int64]$flyout.previous) { throw "${name}: the keyboard did not go back to the window that had it ($($flyout.previous)); it is in $([Chords]::GetForegroundWindow())." }
    $after = Get-FlyoutWindow (Read-Uia $process.Id 'Flyout') 'Agent Queue quick panel'
    if ($null -ne $after -and -not [bool]$after.offscreen) { throw "${name}: the panel is still on screen after Escape." }
    Write-Host 'The panel took the keyboard, arrows and Tab moved through it, and Escape closed it and gave the keyboard back.'
  } catch {
    Write-CrashEvents
    Save-Screen $name
    throw
  } finally {
    foreach ($waiter in $waiters) { $waiter.Dispose() }
    if ($null -ne $process -and -not $process.HasExited) { Stop-Process -Id $process.Id -Force; $process.WaitForExit() }
  }
}
Invoke-PanelKeysCase

# Each part of the panel that opens something, activated as a person does: a real click, a real Enter on the focused row, and UI Automation's Invoke. The panel says what it opened
# (and that it closed) in its journal, and the proof in the process checks the window's page and the open job.
function Invoke-PanelActionCase([string]$Kind, [string]$How) {
  $name = "panel-action-$Kind-$How"
  $report = Join-Path $Output "$name.json"
  Remove-Item -ErrorAction SilentlyContinue $report, "$report.panel", "$report.flyout"
  $waiters = @((New-Object FileWaiter $report), (New-Object FileWaiter "$report.panel"), (New-Object FileWaiter "$report.flyout"))
  $reports, $journal, $described = $waiters
  $process = $null
  try {
    $fixtureFile = if ($Kind -eq 'failed') { $windowsFailures } else { $windowsShifted }
    $process = Start-Process -FilePath $exe -ArgumentList @('--status-fixture', $fixtureFile, '--smoke-report', $report, '--fixed-now', $windowsNow, '--culture', 'en-US', '--open-panel') -PassThru
    foreach ($waiter in $waiters) { $waiter.Watch($process) }
    [void]$reports.WaitForLines(1, 90, "${name}: the app's report")
    [void]$journal.WaitForLines(1, 30, "${name}: the panel opening")
    [void]$described.WaitForLines(1, 30, "${name}: the panel's description")
    $panel = Get-FlyoutWindow (Read-Uia $process.Id 'Flyout') 'Agent Queue quick panel'
    if ($null -eq $panel) { throw "${name}: UI Automation has no quick panel." }
    $items = @($panel.items | Where-Object { $_.type -eq 'ControlType.ListItem' })
    $target = switch ($Kind) { 'job' { $items[0] } 'waiting' { $items | Where-Object { $_.name -eq '1 job waiting' } } default { $items | Where-Object { $_.name -eq '2 failed recently' } } }
    if ($null -eq $target) { throw "${name}: the panel has no '$Kind' row; its items are '$(@($items | ForEach-Object { $_.name }) -join "' '")'." }
    $expected = switch ($Kind) { 'job' { 'panel action job 1' } 'waiting' { 'panel action window' } default { 'panel action queue' } }
    switch ($How) {
      'click' { [Flyouts]::Click([int]($target.x + ($target.width / 2)), [int]($target.y + ($target.height / 2))) }
      'uia' { [void](Read-Uia $process.Id "Invoke:$($target.name)") }
      default {
        # Enter on the row that holds the keyboard: the first job has it from the start; the counts are one Tab on, the failed one a Down further.
        if ($Kind -ne 'job') {
          [Chords]::Chord($VK.Tab)
          Wait-Focus $process.Id '1 job waiting' 'Tab did not reach the counts'
          if ($Kind -eq 'failed') { [Chords]::Chord($VK.Down); Wait-Focus $process.Id '2 failed recently' 'Down did not reach the failed count' }
        }
        [Chords]::Chord($VK.Enter)
      }
    }
    $lines = $journal.WaitForLines(3, 30, "${name}: the row acting")
    if ($lines[1].Trim() -ne $expected -or $lines[2].Trim() -ne 'panel closed MainWindow') { throw "${name}: the panel did '$($lines[1].Trim())' then '$($lines[2].Trim())', expected '$expected' then 'panel closed MainWindow'." }
    Write-Host "A $How on the $Kind row did: $expected."
  } catch {
    Write-CrashEvents
    Save-Screen $name
    throw
  } finally {
    foreach ($waiter in $waiters) { $waiter.Dispose() }
    if ($null -ne $process -and -not $process.HasExited) { Stop-Process -Id $process.Id -Force; $process.WaitForExit() }
  }
}
foreach ($kind in 'job', 'waiting', 'failed') {
  foreach ($how in 'click', 'enter', 'uia') { Invoke-PanelActionCase $kind $how }
}

function Invoke-MenuKeysCase([string]$How) {
  $name = "menu-$How"
  $report = Join-Path $Output "$name.json"
  $log = Join-Path $Output "$name-commands.log"
  Remove-Item -ErrorAction SilentlyContinue $report, "$report.panel", "$report.flyout", $log
  $waiters = @((New-Object FileWaiter $report), (New-Object FileWaiter "$report.panel"), (New-Object FileWaiter "$report.flyout"), (New-Object FileWaiter $log))
  $reports, $journal, $described, $commands = $waiters
  $process = $null
  try {
    $process = Start-Process -FilePath $exe -ArgumentList @('--status-fixture', $windowsShifted, '--smoke-report', $report, '--fixed-now', $windowsNow, '--culture', 'en-US', '--command-log', $log, '--open-tray-menu') -PassThru
    foreach ($waiter in $waiters) { $waiter.Watch($process) }
    [void]$reports.WaitForLines(1, 90, "${name}: the app's report")
    $lines = $journal.WaitForLines(1, 30, "${name}: the menu opening")
    if ($lines[0].Trim() -ne 'menu opened') { throw "${name}: the first thing the menu did was '$($lines[0].Trim())'." }
    [void]$described.WaitForLines(1, 30, "${name}: the menu's description")
    $ui = Read-Uia $process.Id 'Flyout'
    $rows = @($ui.windows | ForEach-Object { $_.items } | Where-Object { $_.type -eq 'ControlType.MenuItem' })
    $quit = 'Quitting stops the queue. Running jobs continue; the queue reopens paused if any were active.'
    $want = @('Open Agent Queue|True', 'Settings…|True', 'Report a Problem…|True', "$quit|False", 'Quit Agent Queue|True')
    $got = @($rows | ForEach-Object { "$($_.name)|$($_.enabled)" })
    if (($got -join "`n") -ne ($want -join "`n")) { throw "${name}: UI Automation reads the menu as '$($got -join "' '")', expected '$($want -join "' '")'." }
    if ($How -eq 'escape') {
      # A real Escape closes it, as it closes a native menu, and leaves nothing chosen.
      [Chords]::Chord($VK.Escape)
      $lines = $journal.WaitForLines(2, 30, "${name}: Escape closing the menu")
      if ($lines[1].Trim() -ne 'menu closed dismissed') { throw "${name}: after Escape the menu says '$($lines[1].Trim())'." }
      if ($commands.Exists -and @($commands.Lines()).Count -gt 0) { throw "${name}: Escape ran a command: $(@($commands.Lines()) -join ', ')." }
      Write-Host 'Escape closed the menu and chose nothing.'
    } else {
      # A real click on Settings… with the pointer, the first click the menu gets: it must choose, as a native menu's first click does.
      $settings = $rows | Where-Object { $_.name -eq 'Settings…' } | Select-Object -First 1
      [Flyouts]::Click([int]($settings.x + ($settings.width / 2)), [int]($settings.y + ($settings.height / 2)))
      $lines = $journal.WaitForLines(2, 30, "${name}: the click choosing Settings")
      if ($lines[1].Trim() -ne 'menu closed chose Settings') { throw "${name}: after the click the menu says '$($lines[1].Trim())'." }
      $ran = $commands.WaitForLines(1, 30, "${name}: Settings running")
      if ($ran[0].Trim() -ne 'settings') { throw "${name}: the click ran '$($ran[0].Trim())', expected 'settings'." }
      Write-Host 'The first click on Settings… chose it.'
    }
  } catch {
    Write-CrashEvents
    Save-Screen $name
    throw
  } finally {
    foreach ($waiter in $waiters) { $waiter.Dispose() }
    if ($null -ne $process -and -not $process.HasExited) { Stop-Process -Id $process.Id -Force; $process.WaitForExit() }
  }
}
Invoke-MenuKeysCase 'escape'
Invoke-MenuKeysCase 'click'

# Quit from the menu by the keyboard (Down to Quit, Enter), as a person does after Win+B and the menu key: the app must end on its own, whatever the window shows, and the next launch
# must be the only app (a half quit once left the process alive without its lock, and the next launch ran beside it). plain: the window behind the menu; setup: the setup page is up;
# dialog: the Ask agent dialog is open; panelmenu: the quick panel was opened first and the menu after it, the order of that run on a real PC; panel: the panel is open when the
# installer's `--quit` arrives; stopwait and waited: a helper is slow to stop (--slow-helpers), the panel opens from the icon during the wait, and Stop waiting is pressed in it, or
# not, so the app ends the helpers at their grace. A quit that only its fallback ended fails: the fallback says so in crash.log ("Quit: ..."). The first five have no helpers (a fixture has none); the
# quit with real helpers, held while a second quit arrives, is in test-windows-app-supervise.ps1.
function Invoke-MenuQuitCase([string]$Variant) {
  $name = "menu-quit-$Variant"
  $report = Join-Path $Output "$name.json"
  $nextReport = Join-Path $Output "$name-next.json"
  $crashLog = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'AgentQueue/app/crash.log'
  Remove-Item -ErrorAction SilentlyContinue $report, "$report.panel", "$report.flyout", "$report.quit", $nextReport, $crashLog
  $waiters = @((New-Object FileWaiter $report), (New-Object FileWaiter "$report.panel"), (New-Object FileWaiter "$report.flyout"), (New-Object FileWaiter $nextReport))
  $reports, $journal, $described, $nextReports = $waiters
  $process = $null
  $next = $null
  function Journal-Has([string]$Line) { return (@($journal.Lines() | ForEach-Object { $_.Trim() }) -contains $Line) }
  try {
    $arguments = @('--status-fixture', $windowsShifted, '--smoke-report', $report, '--fixed-now', $windowsNow, '--culture', 'en-US')
    $fixtures = Join-Path $root 'native/tests/fixtures'
    $arguments += switch ($Variant) {
      'setup' { @('--open-tray-menu', '--setup-fixture', (Join-Path $fixtures 'setup-next-windows-ask.json')) }
      'dialog' { @('--open-tray-menu', '--page', 'System', '--advice-fixture', $advice, '--assist-fixture', (Join-Path $fixtures 'assist-prepared.json'), '--assist-open') }
      'panelmenu' { @('--open-panel', '--open-tray-menu') }
      'panel' { @('--open-panel') }
      'stopwait' { @('--slow-helpers') }
      'waited' { @('--slow-helpers') }
      default { @('--open-tray-menu') }
    }
    $process = Start-Process -FilePath $exe -ArgumentList $arguments -PassThru
    foreach ($waiter in $waiters) { $waiter.Watch($process) }
    [void]$reports.WaitForLines(1, 90, "${name}: the app's report")
    if ($Variant -eq 'panel') {
      Wait-Until { Journal-Has 'panel opened mouse' } 30 "${name}: the panel did not open"
      # The installer's own quit, with the panel open.
      $asking = Start-Process -FilePath $exe -ArgumentList @('--quit', '--wait-seconds', '60') -PassThru
      if (-not $asking.WaitForExit(90000)) { Stop-Process -Id $asking.Id -Force; throw "${name}: the quit command did not end within 90 seconds." }
      if ($asking.ExitCode -ne 0) { throw "${name}: the quit command ended with $($asking.ExitCode), expected 0 (gone)." }
    } elseif (@('stopwait', 'waited') -contains $Variant) {
      $asking = Start-Process -FilePath $exe -ArgumentList @('--quit', '--wait-seconds', '60') -PassThru
      # The panel opening is the proof that the app still follows the helpers once it quits: its icon answers only while Stop waiting is offered.
      Wait-Until { Journal-Has 'panel opened mouse' } 30 "${name}: the panel did not open while the quit waited for the helpers"
      if ($Variant -eq 'stopwait') {
        & powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'test-windows-app-uia.ps1') -ProcessId $process.Id -Invoke 'Stop waiting' | Write-Host
        if ($LASTEXITCODE -ne 0) { throw "${name}: Stop waiting could not be pressed in the panel." }
      }
      if (-not $asking.WaitForExit(90000)) { Stop-Process -Id $asking.Id -Force; throw "${name}: the quit command did not end within 90 seconds." }
      if ($asking.ExitCode -ne 0) { throw "${name}: the quit command ended with $($asking.ExitCode), expected 0 (gone)." }
    } else {
      Wait-Until { Journal-Has 'menu opened' } 30 "${name}: the menu did not open"
      [void]$described.WaitForLines(1, 30, "${name}: the flyout's description")
      # Down until Quit holds the keyboard (the disabled explanation takes none, as in a native menu); each press is waited for on the focus it moves.
      for ($press = 0; $press -lt 5; $press++) {
        $held = (Read-Uia $process.Id 'Flyout').focused.name
        if ($held -eq 'Quit Agent Queue') { break }
        [Chords]::Chord($VK.Down)
        Wait-Until { (Read-Uia $process.Id 'Flyout').focused.name -ne $held } 20 "${name}: Down did not move the keyboard off '$held'"
      }
      $held = (Read-Uia $process.Id 'Flyout').focused.name
      if ($held -ne 'Quit Agent Queue') { throw "${name}: the keyboard is on '$held' after the arrows, expected Quit Agent Queue." }
      [Chords]::Chord($VK.Enter)
    }
    # The app ends on its own: the process is gone, not merely its window or its icon.
    if (-not $process.WaitForExit(90000)) { throw "${name}: the app was still running 90 seconds after Quit ($(if ($process.Responding) { 'its window answers' } else { 'its window does not answer' }))." }
    if ($process.ExitCode -ne 0) { throw "${name}: the app ended with exit code $($process.ExitCode), expected 0." }
    if (@('stopwait', 'waited') -contains $Variant) {
      $ended = (Get-Content -Raw "$report.quit" | ConvertFrom-Json).Path
      $expected = if ($Variant -eq 'stopwait') { 'graceful' } else { 'forced' }
      if ($ended -ne $expected) { throw "${name}: the helpers' stop was '$ended', expected '$expected'." }
      $sent = @(Get-Content "$report.panel" | Where-Object { $_ -eq 'supervise {"command":"stop-waiting"}' }).Count
      if ($sent -ne $(if ($Variant -eq 'stopwait') { 1 } else { 0 })) { throw "${name}: supervise got stop-waiting $sent times." }
    }
    $fallback = @(if (Test-Path $crashLog) { Get-Content $crashLog | Where-Object { $_ -match 'Quit:' } })
    if ($fallback.Count -ne 0) { throw "${name}: the quit needed its fallback: $($fallback -join ' | ')" }
    $left = @(Get-Process -Name AgentQueue -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $exe })
    if ($left.Count -ne 0) { throw "${name}: $($left.Count) AgentQueue process(es) remain after Quit: $(($left | ForEach-Object { $_.Id }) -join ', ')." }
    # The next launch becomes the app, and is the only one.
    $next = Start-Process -FilePath $exe -ArgumentList @('--status-fixture', $windowsShifted, '--smoke-report', $nextReport, '--fixed-now', $windowsNow, '--culture', 'en-US') -PassThru
    $nextReports.Watch($next)
    [void]$nextReports.WaitForLines(1, 90, "${name}: the next launch's report")
    $running = @(Get-Process -Name AgentQueue -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $exe })
    if ($running.Count -ne 1 -or $running[0].Id -ne $next.Id) { throw "${name}: after the next launch these AgentQueue processes run: $(($running | ForEach-Object { $_.Id }) -join ', '), expected only $($next.Id)." }
    Write-Host "Quit ended the app ($Variant), and the next launch is the only one."
  } catch {
    Write-CrashEvents
    Save-Screen $name
    throw
  } finally {
    foreach ($waiter in $waiters) { $waiter.Dispose() }
    foreach ($left in @($process, $next)) { if ($null -ne $left -and -not $left.HasExited) { Stop-Process -Id $left.Id -Force; $left.WaitForExit() } }
  }
}
foreach ($variant in 'plain', 'setup', 'dialog', 'panelmenu', 'panel', 'stopwait', 'waited') { Invoke-MenuQuitCase $variant }
# The proof in the process: a hidden panel does no work, how it is placed, what it shows, the keyboard's way through it, the menu's rows and when it closes.
# The proof closes the window many times, which keeps its place in the state file it was given.
$keptPlace = Join-Path $Output 'window-place-kept.txt'
Remove-Item -ErrorAction SilentlyContinue $keptPlace
Invoke-Case 'panel-proof' @('--prove-panel', '--window-state', $keptPlace) $false $false '' $false $false 'panel' $windowsShifted $windowsNow 4 4
$kept = (Get-Content -Raw (Join-Path $Output 'panel-proof.json') | ConvertFrom-Json).frame
if (-not (Test-Path $keptPlace) -or (Get-Content -Raw $keptPlace) -ne $kept) { throw "closing the window kept '$(Get-Content -Raw -ErrorAction SilentlyContinue $keptPlace)', not its size and place '$kept'." }
if (-not (Test-Path $keptPlace) -or (Get-Content -Raw $keptPlace) -notmatch '^-?\d+ -?\d+ \d+ \d+$') { throw 'closing the window did not keep its size and place.' }
# The crash prompt: offered when the window opens after a crash, once. Only the app's structured record is read; the lines here carry a made-up user,
# computer, path, token and job text where an edited record could, and none of them may reach what the prompt shows, what is copied or the link that opens.
$crashLog = Join-Path $Output 'crash-report.jsonl'
$planted = @('jdoe', 'JDOE-PC', 'Users', 'ghp_plantedtoken123', 'secretjob')
$stamp = [DateTimeOffset]::Parse($windowsNow).AddMinutes(-5).ToString('o')
@{
  At = $stamp; Version = '9.9.9'; Build = '7'; Message = "job 'npm run secretjob' of jdoe on JDOE-PC failed with token ghp_plantedtoken123"
  Types = @('System.InvalidOperationException (0x80131509)')
  Frames = @('AgentQueue.Pages.QueuePage.<Apply>d__9.MoveNext', 'C:\Users\jdoe\src\QueuePage.cs')
} | ConvertTo-Json -Compress | Set-Content -Path $crashLog
$version = (Get-Content -Raw (Join-Path $root 'VERSION')).Trim()
function Get-Report([string]$Name) { Get-Content -Raw (Join-Path $Output "$Name.json") | ConvertFrom-Json }
foreach ($run in @(@{ name = 'crash-report'; more = @(); copies = 1 }, @{ name = 'crash-report-not-copied'; more = @('--refuse-copy'); copies = 0 })) {
  Remove-Item -ErrorAction SilentlyContinue "$crashLog.seen"
  Invoke-Case $run.name (@('--crash-log', $crashLog, '--press-report') + $run.more) $false -CapturedBy 'queue-light'
  $result = Get-Report $run.name
  if (-not $result.crashReported) { throw "$($run.name): Report did not run to its end: $($result.crashTrace -join ' / ')" }
  $copied = @($result.desktopRequests | Where-Object { $_.Kind -eq 'copy' })
  $opened = @($result.desktopRequests | Where-Object { $_.Kind -eq 'issue' })
  if ($copied.Count -ne $run.copies -or $opened.Count -ne 1) { throw "$($run.name): $($copied.Count) copies and $($opened.Count) forms, expected $($run.copies) and one." }
  if ([bool]$result.copyFailureSaid -ne ($run.copies -eq 0)) { throw "$($run.name): the failed copy was said: $($result.copyFailureSaid)." }
  $link = [Uri]::UnescapeDataString($opened[0].Value)
  if (($link -like '*on my clipboard*') -ne ($run.copies -eq 1)) { throw "$($run.name): the form says the wrong thing about the clipboard: $link" }
  $all = @($result.crashSummary, ($copied | ForEach-Object { $_.Value }), $link) -join "`n"
  foreach ($secret in $planted) { if ($all -like "*$secret*") { throw "$($run.name): '$secret' from the record reached the report: $all" } }
  if ($all -notlike '*AgentQueue.Pages.QueuePage.<Apply>d__9.MoveNext*' -or $opened[0].Value -notlike 'https://github.com/Dunky13/agent-job-queue/issues/new?template=problem.yml&*' -or $opened[0].Value.Length -ge 2000) { throw "$($run.name): the report is not the crash's: $all" }
}
Invoke-Case 'crash-report-seen' @('--crash-log', $crashLog) $false -CapturedBy 'queue-light'
if ((Get-Report 'crash-report-seen').crashSummary) { throw 'a crash already offered was offered again.' }
# The prompt waits for the setup page and for another question, and the crash stays unseen.
Remove-Item -ErrorAction SilentlyContinue "$crashLog.seen"
Invoke-Case 'crash-behind-setup' @('--crash-log', $crashLog, '--setup-fixture', (Join-Path $root 'native/tests/fixtures/setup-next-windows-ask.json'), '--status-fixture', $fixture) $false $false '' $true $false 'setup-issue' $windowsShifted $windowsNow 4 0 -CapturedBy 'setup-issue-light'
Invoke-Case 'crash-behind-question' @('--crash-log', $crashLog, '--crash-behind-question') $true
foreach ($name in 'crash-behind-setup', 'crash-behind-question') {
  if ((Get-Report $name).crashSummary) { throw "${name}: the crash prompt opened over what was there." }
}
if (Test-Path "$crashLog.seen") { throw 'a crash that was never asked about was marked as seen.' }
# A start that shows no window asks nothing.
$hidden = Join-Path $Output 'crash-background.json'
$process = Start-Process -FilePath $exe -ArgumentList @('--background', '--status-fixture', $fixture, '--crash-log', $crashLog, '--smoke-report', $hidden) -PassThru
try {
  Wait-Until { Test-Path $hidden } 90 'crash-background: the app wrote no report'
  $result = Get-Content -Raw $hidden | ConvertFrom-Json
  if ($result.crashSummary -or (Test-Path "$crashLog.seen")) { throw 'a background start asked about the crash.' }
} finally {
  if (-not $process.HasExited) { Stop-Process -Id $process.Id -Force; $process.WaitForExit() }
}
# Report a Problem on About and updates opens the form with this build's version.
Invoke-Case 'report-problem' @('--page', '"About and updates"', '--press-report-problem') $false $false '' $false $false '' $windowsShifted $windowsNow 4 0 -CapturedBy 'updates-light'
$opened = @((Get-Report 'report-problem').desktopRequests | Where-Object { $_.Kind -eq 'issue' })
$named = [Uri]::EscapeDataString($version + ' (build')
if ($opened.Count -ne 1 -or $opened[0].Value -notlike ('*app_version=' + $named + '*')) { throw "report-problem: the button opened $($opened | ConvertTo-Json -Compress), expected the form with version $version." }
# The prompt on screen, for the captures.
foreach ($theme in 'light', 'dark') {
  Remove-Item -ErrorAction SilentlyContinue "$crashLog.seen"
  Invoke-Case "crash-prompt-$theme" @('--theme', $theme, '--crash-log', $crashLog) $true
  Invoke-Case "updates-$theme" @('--theme', $theme, '--page', '"About and updates"') $false $false '' $false $false '' $windowsShifted $windowsNow 4 0
}

# The kept place is put back where a monitor is, one no monitor has is not, and a maximized window comes back maximized over its place.
foreach ($case in @(@{ name = 'window-place-restored'; place = '24 16 940 620'; restored = $true; maximized = $false }, @{ name = 'window-place-off-screen'; place = '-30000 -30000 940 620'; restored = $false; maximized = $false; capturedBy = 'queue-light' }, @{ name = 'window-place-maximized'; place = '24 16 940 620 maximized'; restored = $false; maximized = $true })) {
  $state = Join-Path $Output "$($case.name).txt"
  Set-Content -NoNewline -Path $state -Value $case.place
  # A window that is not put back is the queue page as every launch shows it.
  Invoke-Case $case.name @('--window-state', $state) $false -CapturedBy "$($case['capturedBy'])"
  $report = Get-Content -Raw (Join-Path $Output "$($case.name).json") | ConvertFrom-Json
  if (($report.frame -eq $case.place) -ne $case.restored -or $report.frame -like '-30000 *' -or [bool]$report.maximized -ne $case.maximized) { throw "$($case.name): the window is at '$($report.frame)', maximized $($report.maximized), for the kept place '$($case.place)'." }
}
# A window as small as 360 by 480 still shows its rows (the controls scroll with them).
$small = Join-Path $Output 'window-small.txt'
Set-Content -NoNewline -Path $small -Value '0 0 360 480'
Invoke-Case 'queue-small' @('--window-state', $small) $false

foreach ($theme in 'light', 'dark') {
  # The quick panel as a click on the icon opens it, the icon's menu as a right click does, and the panel while the helpers could not start (the menu's startup line, with Retry).
  Invoke-Case "panel-$theme" @('--theme', $theme, '--open-panel') $false $false '' $false $true '' $windowsShifted $windowsNow 4 4
  Invoke-Case "panel-menu-$theme" @('--theme', $theme, '--open-tray-menu') $false $false '' $false $true '' $windowsShifted $windowsNow 4 4
  Invoke-Case "panel-startup-failed-$theme" @('--theme', $theme, '--startup-fixture', 'failed', '--open-panel') $false $false 'The helpers on disk are build 8 but this app is build 7. Quit and reopen Agent Queue so the update can finish.' $true $true
  Invoke-Case "queue-$theme" @('--theme', $theme, '--revisit') $false $true
  # Both waiting jobs picked: the checkboxes and the bar below the lists, also in a narrow window.
  Invoke-Case "queue-selection-$theme" @('--theme', $theme, '--pick-waiting') $false
  if ($theme -eq 'light') { Invoke-Case 'queue-input' @('--page', 'Queue', '--journal') $false $false '' $false $false 'queue-input' }
  Invoke-Case "queue-selection-narrow-$theme" @('--theme', $theme, '--pick-waiting', '--window-width', '700') $false
  Invoke-Case "start-now-$theme" @('--theme', $theme, '--confirm', 'start') $true
  # The running job's detail beside the page, with its output: the Mac's inspector.
  Invoke-Case "job-detail-$theme" @('--theme', $theme, '--open-job', '101') $false
  # In a page too narrow for both, the detail is the page: Done goes back.
  Invoke-Case "job-detail-narrow-$theme" @('--theme', $theme, '--open-job', '101', '--window-width', '700') $false
  # The System page over the status Go writes for a Windows host, with the page's proof; narrow, where the cards keep the window's width; and the
  # Queue page with the host meters and the scheduler's notes beside the status.
  Invoke-Case "system-$theme" @('--theme', $theme, '--page', 'System', '--advice-fixture', $advice, '--prove-system') $false $false '' $false $false 'system' $windowsShifted $windowsNow 4 0
  Invoke-Case "system-narrow-$theme" @('--theme', $theme, '--page', 'System', '--advice-fixture', $advice, '--window-width', '700') $false $false '' $false $false '' $windowsShifted $windowsNow 4 0
  Invoke-Case "queue-meters-$theme" @('--theme', $theme) $false $false '' $false $false 'meters' $windowsShifted $windowsNow 4 4
  # Settings > Scheduling over the status Go writes for a Windows host and the headroom Go writes: as it opens, with its proof (which leaves a refused value on
  # the page), and narrow. Settings > General in each state the registry can be in (the notice and the switch differ in each).
  Invoke-Case "scheduling-$theme" @('--theme', $theme, '--page', 'Scheduling', '--settings-fixture', $settings) $false $false '' $false $false '' $windowsShifted $windowsNow 4 0
  Invoke-Case "scheduling-refused-$theme" @('--theme', $theme, '--page', 'Scheduling', '--settings-fixture', $settings, '--prove-scheduling') $false $false '' $false $false 'scheduling' $windowsShifted $windowsNow 4 0
  Invoke-Case "scheduling-narrow-$theme" @('--theme', $theme, '--page', 'Scheduling', '--settings-fixture', $settings, '--window-width', '700') $false $false '' $false $false '' $windowsShifted $windowsNow 4 0
  Invoke-Case "general-$theme" @('--theme', $theme, '--page', 'General', '--login-fixture', 'notRegistered', '--prove-general') $false $false '' $false $false 'general' $windowsShifted $windowsNow 4 0
  Invoke-Case "general-on-$theme" @('--theme', $theme, '--page', 'General', '--login-fixture', 'enabled') $false $false '' $false $false 'login' $windowsShifted $windowsNow 4 0 @{ toggle = 'on'; enabled = 'yes'; button = 'hidden'; state = 'Agent Queue opens when you sign in.' }
  Invoke-Case "general-turned-off-$theme" @('--theme', $theme, '--page', 'General', '--login-fixture', 'turnedOff') $false $false '' $false $false 'login' $windowsShifted $windowsNow 4 0 @{ toggle = 'off'; enabled = 'no'; button = 'shown'; state = 'Agent Queue is turned off in Startup apps, so it does not open when you sign in. Turn it on there; this switch does not undo that choice.' }
  Invoke-Case "general-not-installed-$theme" @('--theme', $theme, '--page', 'General', '--login-fixture', 'notInstalled') $false $false '' $false $false 'login' $windowsShifted $windowsNow 4 0 @{ toggle = 'off'; enabled = 'no'; button = 'hidden'; state = 'This copy of Agent Queue cannot be a sign-in item. Open the installed app to change it.' }
  # Settings > Agents over the answers Go writes: as it opens (every agent, its state word, its file and Go's reason), with a runner registry Go cannot load, narrow,
  # with the page's proof (which leaves a refused change on the page), and driven by real key presses.
  Invoke-Case "agents-before-$theme" @('--theme', $theme, '--page', 'Agents', '--debug-placeholder') $false $false '' $false $false '' $windowsShifted $windowsNow 4 0
  Invoke-Case "agents-before-narrow-$theme" @('--theme', $theme, '--page', 'Agents', '--debug-placeholder', '--window-width', '700') $false $false '' $false $false '' $windowsShifted $windowsNow 4 0
  Invoke-Case "agents-$theme" @('--theme', $theme, '--page', 'Agents', '--agents-fixture', $agents) $false $false '' $false $false 'agent-rows' $windowsShifted $windowsNow 4 0 @{} $agents
  Invoke-Case "agents-registry-error-$theme" @('--theme', $theme, '--page', 'Agents', '--agents-fixture', $agentsError) $false $false '' $false $false 'agent-rows' $windowsShifted $windowsNow 4 0 @{} $agentsError
  Invoke-Case "agents-narrow-$theme" @('--theme', $theme, '--page', 'Agents', '--agents-fixture', $agents, '--window-width', '700') $false $false '' $false $false 'agent-rows' $windowsShifted $windowsNow 4 0 @{} $agents
  # (Start-Process joins its arguments with spaces, so a sentence is passed in quotes.)
  # The first read fails with an injected sentence.
  Invoke-Case "agents-unavailable-$theme" @('--theme', $theme, '--page', 'Agents', '--agents-unavailable', "`"$agentsFailure`"") $false $false '' $false $false 'agents-unavailable' $windowsShifted $windowsNow 4 0 @{} $agentsFailure
  Invoke-Case "agents-refused-$theme" @('--theme', $theme, '--page', 'Agents', '--agents-fixture', $agents, '--prove-agents') $false $false '' $false $false 'agents' $windowsShifted $windowsNow 4 0
  Invoke-Case "agents-input-$theme" @('--theme', $theme, '--page', 'Agents', '--agents-fixture', $agents, '--agents-journal', '--agents-hold') $false $false '' $false $false 'agents-input' $windowsShifted $windowsNow 4 0 @{} $agents
  Invoke-Case "agents-input-refused-$theme" @('--theme', $theme, '--page', 'Agents', '--agents-fixture', $agents, '--agents-journal', '--agents-refuse', '"The controller refused the change."') $false $false '' $false $false 'agents-input-refused' $windowsShifted $windowsNow 4 0 @{} $agents
  # Settings > Phone access over the answers Go writes on Windows (remote-status-*-windows.json, pinned by TestStatusContractGoldenWindows): the placeholder it replaced,
  # each state (no password yet, saved and off, available, the service not up, a firewall that defeats the rule), narrow, and the walkthrough in the Mac's order
  # (which ends with access available). Settings > Permissions: Windows Firewall as Go found it and Windows' own answer about notifications, in each state.
  $phoneFixtures = Join-Path $root 'native/tests/fixtures'
  $off = Join-Path $phoneFixtures 'remote-status-off-windows.json'
  $saved = Join-Path $phoneFixtures 'remote-status-saved-windows.json'
  $ready = Join-Path $phoneFixtures 'remote-status-ready-windows.json'
  $attention = Join-Path $phoneFixtures 'remote-status-attention-windows.json'
  $blocked = Join-Path $phoneFixtures 'remote-status-blocked-windows.json'
  $public = Join-Path $phoneFixtures 'remote-status-public-windows.json'
  $unchecked = Join-Path $phoneFixtures 'remote-status-unchecked-windows.json'
  $changed = Join-Path $phoneFixtures 'remote-status-changed-windows.json'
  Invoke-Case "phone-before-$theme" @('--theme', $theme, '--page', '"Phone access"', '--debug-placeholder') $false $false '' $false $false '' $windowsShifted $windowsNow 4 0
  Invoke-Case "phone-off-$theme" @('--theme', $theme, '--page', '"Phone access"', '--phone-fixture', $off) $false $false '' $false $false 'phone-state' $windowsShifted $windowsNow 4 0 @{ word = 'Off'; switch = 'off'; switchEnabled = 'no'; failure = ''; firewall = ''; good = ''; button = 'Save password and enable'; address = ''; setPassword = 'yes'; adminNote = 'yes'; reveal = 'no' }
  Invoke-Case "phone-saved-$theme" @('--theme', $theme, '--page', '"Phone access"', '--phone-fixture', $saved) $false $false '' $false $false 'phone-state' $windowsShifted $windowsNow 4 0 @{ word = 'Off'; switch = 'off'; switchEnabled = 'yes'; failure = ''; firewall = ''; button = 'Save password and enable'; address = 'https://192.168.1.20:8443/'; openEnabled = 'no'; setPassword = 'no'; adminNote = 'yes'; reveal = 'yes' }
  Invoke-Case "phone-ready-$theme" @('--theme', $theme, '--page', '"Phone access"', '--phone-fixture', $ready) $false $false '' $false $false 'phone-state' $windowsShifted $windowsNow 4 0 @{ word = 'Available over HTTPS on your home LAN'; switch = 'on'; switchEnabled = 'yes'; failure = ''; firewall = ''; button = 'Update password'; address = 'https://192.168.1.20:8443/'; openEnabled = 'yes'; adminNote = 'no'; reveal = 'yes' }
  Invoke-Case "phone-attention-$theme" @('--theme', $theme, '--page', '"Phone access"', '--phone-fixture', $attention) $false $false '' $false $false 'phone-state' $windowsShifted $windowsNow 4 0 @{ word = 'Needs attention'; switch = 'on'; switchEnabled = 'yes'; failure = 'Remote service is not running'; firewall = ''; button = 'Update password'; openEnabled = 'no' }
  Invoke-Case "phone-public-network-$theme" @('--theme', $theme, '--page', '"Phone access"', '--phone-fixture', $public) $false $false '' $false $false 'phone-state' $windowsShifted $windowsNow 4 0 @{ word = 'Needs attention'; switch = 'on'; switchEnabled = 'yes'; firewall = ''; button = 'Update password'; openEnabled = 'yes' }
  Invoke-Case "phone-firewall-blocked-$theme" @('--theme', $theme, '--page', '"Phone access"', '--phone-fixture', $blocked) $false $false '' $false $false 'phone-state' $windowsShifted $windowsNow 4 0 @{ word = 'Available over HTTPS on your home LAN'; switch = 'on'; failure = ''; firewall = 'A Windows Firewall Block rule overrides the rule for phone access. Remove it in Windows Defender Firewall with Advanced Security (Inbound Rules).'; button = 'Update password' }
  Invoke-Case "phone-firewall-changed-$theme" @('--theme', $theme, '--page', '"Phone access"', '--phone-fixture', $changed) $false $false '' $false $false 'phone-state' $windowsShifted $windowsNow 4 0 @{ word = 'Available over HTTPS on your home LAN'; switch = 'on'; failure = ''; firewall = 'Windows Firewall has a rule for phone access that is not as Agent Queue made it, so phones may be let in from more places than intended, or not at all. Turn phone access off and on again to put it right.'; button = 'Update password' }
  Invoke-Case "phone-narrow-$theme" @('--theme', $theme, '--page', '"Phone access"', '--phone-fixture', $ready, '--window-width', '700') $false $false '' $false $false 'phone-state' $windowsShifted $windowsNow 4 0 @{ word = 'Available over HTTPS on your home LAN'; switch = 'on'; button = 'Update password' }
  Invoke-Case "phone-walkthrough-$theme" @('--theme', $theme, '--page', '"Phone access"', '--phone-fixture', $off, '--prove-phone') $false $false '' $false $false 'phone' $windowsShifted $windowsNow 4 0
  Invoke-Case "permissions-before-$theme" @('--theme', $theme, '--page', 'Permissions', '--debug-placeholder') $false $false '' $false $false '' $windowsShifted $windowsNow 4 0
  # Ask agent over the report and the answer Go writes (assist-prepared.json and assist-result.json, pinned by TestAssistContractGolden): the System page's dialog as it
  # opens before anything is sent, with the answer after Send, narrow, and its walkthrough (which ends on an answer), each read from outside the process too.
  $assistPrepared = Join-Path $root 'native/tests/fixtures/assist-prepared.json'
  $assistAnswer = Join-Path $root 'native/tests/fixtures/assist-result.json'
  Invoke-Case "assist-consent-$theme" @('--theme', $theme, '--page', 'System', '--advice-fixture', $advice, '--assist-fixture', $assistPrepared, '--assist-open') $true $false '' $false $false 'assist-consent' $windowsShifted $windowsNow 4 0
  Invoke-Case "assist-answer-$theme" @('--theme', $theme, '--page', 'System', '--advice-fixture', $advice, '--assist-fixture', $assistPrepared, '--assist-answer', $assistAnswer, '--assist-open', '--assist-send') $true $false '' $false $false 'assist-answer' $windowsShifted $windowsNow 4 0
  Invoke-Case "assist-narrow-$theme" @('--theme', $theme, '--page', 'System', '--advice-fixture', $advice, '--assist-fixture', $assistPrepared, '--assist-answer', $assistAnswer, '--assist-open', '--assist-send', '--window-width', '700') $true $false '' $false $false 'assist-answer' $windowsShifted $windowsNow 4 0
  Invoke-Case "assist-walkthrough-$theme" @('--theme', $theme, '--page', 'System', '--advice-fixture', $advice, '--assist-fixture', $assistPrepared, '--assist-answer', $assistAnswer, '--assist-open', '--prove-assist') $true $false '' $false $false 'assist' $windowsShifted $windowsNow 4 0
  # Learning over the groups and the group Go writes: the first group beside the list, a group with parameters and workloads to search, the list alone in a narrow window and the
  # group as the page there, nothing learned yet, and the page's proof.
  $learningArguments = @('--theme', $theme, '--page', 'Learning', '--learning-catalog', $learningCatalog, '--learning-detail', $learningDetail)
  Invoke-Case "learning-$theme" $learningArguments $false $false '' $false $false 'learning' $windowsShifted $windowsNow 4 0
  Invoke-Case "learning-parameters-$theme" @('--theme', $theme, '--page', 'Learning', '--learning-catalog', $learningCatalog, '--learning-detail', $learningSignificance, '--select-group', $learningSignificantGroup) $false $false '' $false $false 'learning-parameters' $windowsShifted $windowsNow 4 0
  Invoke-Case "learning-narrow-$theme" ($learningArguments + @('--window-width', '700')) $false $false '' $false $false 'learning-narrow' $windowsShifted $windowsNow 4 0
  Invoke-Case "learning-group-narrow-$theme" @('--theme', $theme, '--page', 'Learning', '--learning-catalog', $learningCatalog, '--learning-detail', $learningSignificance, '--select-group', $learningSignificantGroup, '--window-width', '700') $false $false '' $false $false 'learning-group-narrow' $windowsShifted $windowsNow 4 0
  Invoke-Case "learning-empty-$theme" @('--theme', $theme, '--page', 'Learning', '--learning-catalog', $learningEmpty, '--learning-detail', $learningDetail) $false $false '' $false $false 'learning-empty' $windowsShifted $windowsNow 4 0
  Invoke-Case "learning-proof-$theme" ($learningArguments + @('--prove-learning')) $false $false '' $false $false 'learning-proof' $windowsShifted $windowsNow 4 0
  Invoke-Case "permissions-allowed-$theme" @('--theme', $theme, '--page', 'Permissions', '--phone-fixture', $ready, '--notifications-fixture', 'available') $false $false '' $false $false 'permissions-state' $windowsShifted $windowsNow 4 0 @{ firewallWord = 'Allowed'; notificationsWord = 'Available' }
  Invoke-Case "permissions-blocked-$theme" @('--theme', $theme, '--page', 'Permissions', '--phone-fixture', $blocked, '--notifications-fixture', 'offForApp') $false $false '' $false $false 'permissions-state' $windowsShifted $windowsNow 4 0 @{ firewallWord = 'Blocked'; notificationsWord = 'Turned off' }
  Invoke-Case "permissions-changed-$theme" @('--theme', $theme, '--page', 'Permissions', '--phone-fixture', $changed, '--notifications-fixture', 'available') $false $false '' $false $false 'permissions-state' $windowsShifted $windowsNow 4 0 @{ firewallWord = 'Changed'; notificationsWord = 'Available' }
  Invoke-Case "permissions-not-needed-$theme" @('--theme', $theme, '--page', 'Permissions', '--phone-fixture', $saved, '--notifications-fixture', 'offByPolicy') $false $false '' $false $false 'permissions-state' $windowsShifted $windowsNow 4 0 @{ firewallWord = 'Not needed'; notificationsWord = 'Turned off by policy' }
  Invoke-Case "permissions-unknown-$theme" @('--theme', $theme, '--page', 'Permissions', '--phone-fixture', $unchecked, '--notifications-fixture', 'unknown') $false $false '' $false $false 'permissions-state' $windowsShifted $windowsNow 4 0 @{ firewallWord = 'Not checked'; notificationsWord = 'Unknown' }
  Invoke-Case "permissions-narrow-$theme" @('--theme', $theme, '--page', 'Permissions', '--phone-fixture', $ready, '--notifications-fixture', 'available', '--window-width', '700') $false $false '' $false $false 'permissions-state' $windowsShifted $windowsNow 4 0 @{ firewallWord = 'Allowed'; notificationsWord = 'Available' }
  Invoke-Case "permissions-proof-$theme" @('--theme', $theme, '--page', 'Permissions', '--phone-fixture', $ready, '--notifications-fixture', 'available', '--prove-permissions') $false $false '' $false $false 'permissions' $windowsShifted $windowsNow 4 0
  Invoke-Case "permissions-live-$theme" @('--theme', $theme, '--page', 'Permissions', '--phone-fixture', $ready, '--notifications-fixture', 'live') $false $false '' $false $false 'permissions-live' $windowsShifted $windowsNow 4 0
  # Setup: Go's answers of `setup next` (written by TestWindowsSetupNextContractGolden), through the real page. A requirement, all is well (asked for with --setup), a start with a
  # sound install (nothing shown), each narrow, and the page's own proof, which presses Check again between the two answers and Done.
  $setupAsk = Join-Path $phoneFixtures 'setup-next-windows-ask.json'
  $setupNone = Join-Path $phoneFixtures 'setup-next-windows-none.json'
  $recordedQueue = @('--status-fixture', $fixture)
  Invoke-Case "setup-issue-$theme" (@('--theme', $theme, '--setup-fixture', $setupAsk) + $recordedQueue) $false $false '' $true $false 'setup-issue' $windowsShifted $windowsNow 4 0
  Invoke-Case "setup-issue-narrow-$theme" (@('--theme', $theme, '--setup-fixture', $setupAsk, '--window-width', '700') + $recordedQueue) $false $false '' $true $false 'setup-issue' $windowsShifted $windowsNow 4 0
  Invoke-Case "setup-allgood-$theme" (@('--theme', $theme, '--setup', '--setup-fixture', $setupNone) + $recordedQueue) $false $false '' $true $false 'setup-allgood' $windowsShifted $windowsNow 4 0
  Invoke-Case "setup-allgood-narrow-$theme" (@('--theme', $theme, '--setup', '--setup-fixture', $setupNone, '--window-width', '700') + $recordedQueue) $false $false '' $true $false 'setup-allgood' $windowsShifted $windowsNow 4 0
  Invoke-Case "setup-sound-$theme" (@('--theme', $theme, '--setup-fixture', $setupNone) + $recordedQueue) $false $false '' $true $false 'setup-sound' $windowsShifted $windowsNow 4 0
  Invoke-Case "setup-issue-proof-$theme" (@('--theme', $theme, '--setup-fixture', $setupAsk, '--prove-setup') + $recordedQueue) $false $false '' $true $false 'setup-issue-proof' $windowsShifted $windowsNow 4 0
  Invoke-Case "setup-allgood-proof-$theme" (@('--theme', $theme, '--setup', '--setup-fixture', $setupNone, '--prove-setup') + $recordedQueue) $false $false '' $true $false 'setup-allgood-proof' $windowsShifted $windowsNow 4 0
  # The Queue page with Go's advice hint beside the limit (the advice is about a limit of 2, so the recorded queue has that limit here).
  Invoke-Case "queue-hint-$theme" @('--theme', $theme, '--advice-fixture', $advice) $false $false '' $false $false 'hint' $windowsLimit2 $windowsNow 4 4
  # The helpers' startup, as the window shows it while they come up and when they cannot start.
  # No recorded queue behind them: the page says "Connecting to queue", which is what is on screen while the helpers start.
  Invoke-Case "startup-starting-$theme" @('--theme', $theme, '--startup-fixture', 'starting') $false $false 'Starting…' $true
  Invoke-Case "startup-failed-$theme" @('--theme', $theme, '--startup-fixture', 'failed') $false $false 'The helpers on disk are build 8 but this app is build 7. Quit and reopen Agent Queue so the update can finish.' $true
  # A quit that waits for the helpers: Stop waiting in the window's bar, the quick panel and the menu.
  Invoke-Case "startup-stopping-$theme" @('--theme', $theme, '--startup-fixture', 'stopping') $false $false $finishingLine $true
  Invoke-Case "panel-stopping-$theme" @('--theme', $theme, '--startup-fixture', 'stopping', '--open-panel') $false $false $finishingLine $true $true
  Invoke-Case "tray-menu-stopping-$theme" @('--theme', $theme, '--startup-fixture', 'stopping', '--open-tray-menu') $false $false $finishingLine $true $true
  # The notification-area menu, open: the startup line, Retry, the quit explanation and Quit.
  Invoke-Case "tray-menu-failed-$theme" @('--theme', $theme, '--startup-fixture', 'failed', '--open-tray-menu') $false $false 'The helpers on disk are build 8 but this app is build 7. Quit and reopen Agent Queue so the update can finish.' $true $true
}
# The panel and the menu in High Contrast, which is turned on for these two captures and put back whatever happens. The contrast theme draws them in the system's own colors
# (the panel is a solid window there, not Acrylic).
if (-not [Flyouts]::HighContrast($true)) { throw 'Windows refused the High Contrast theme, so the panel and the menu cannot be captured in it.' }
# On a contrast theme the desktop, the window and the panel are all black (or white): a drawn screen has one colour over more than the 90 % a page has elsewhere, while a screen that
# has not drawn is still 99.5 % of one, so the limit is raised for these two captures only.
$MaxDominantShare = 0.97
try {
  Invoke-Case 'panel-high-contrast' @('--open-panel') $false $false '' $false $true '' $windowsShifted $windowsNow 4 4
  Invoke-Case 'panel-menu-high-contrast' @('--open-tray-menu') $false $false '' $false $true '' $windowsShifted $windowsNow 4 4
} finally {
  $MaxDominantShare = 0.9
  [void][Flyouts]::HighContrast($false)
}

Write-Host "Launch checks passed; evidence in $Output."
