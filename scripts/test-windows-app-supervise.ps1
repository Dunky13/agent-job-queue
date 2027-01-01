# Acceptance of the Windows app's supervisor wiring, with the real app binary and the real Go helpers, in three scenarios:
#   kill   the app is ended with TerminateProcess (Task Manager's End task): no shutdown code runs;
#   quit   the app quits itself the way the notification-area menu's Quit does (supervise stops gracefully), once the script has
#          seen the queue job's command run;
#   forced the same Quit while supervise is suspended, so it cannot finish its graceful stop and the app ends it by force
#          (the grace is one millisecond only to keep the scenario short; the outcome does not depend on it) while a queue job runs.
# In each, a queue job is running when the app ends. supervise and every helper must be gone, and the job's command must
# still be running. The first scenario also checks the startup report, the removal of planted old images, and that setup
# accepts the real app, supervise, helper chain as the lock holder.
# On a CI runner every scenario runs a copy in the installer's own folder, the one place `setup next` calls an installation, so the real question is asked before
# every start of supervise (elsewhere the publish folder is run with --skip-setup-check, a test-hook option, because Go would call it an installation in the wrong
# place). Setup itself is three more scenarios (CI only):
#   setup-sound    a start with a sound installation shows no setup page, is asked once and costs only that question; `setup next` then answers none with the
#                  real app, supervise and daemon holding the lifetime lock; supervise is killed after the throttle and the app killed and started again at
#                  once, and the page is watched for the whole recovery;
#   setup-unsound  a missing program stops the start: the page says so (and is shown to be in the control view), supervise and the daemon never run, and once
#                  the program is back the app asks again by itself and the helpers come up;
#   setup-missing  the same with agent-heavy.exe itself gone: the page names the file, with Download current release and Show affected file, as for any missing program.
#   menu-quit      Quit from the icon's menu by the keyboard over the real helpers (the setup page asked for, the panel opened, then the menu), supervise held
#                  while the installer's --quit arrives as a second quit; the app ends on its own, the helpers are gone and the next launch is the only app (CI only).
param(
  [Parameter(Mandatory)][string]$Publish,
  [Parameter(Mandatory)][string]$Output
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$root = Resolve-Path (Join-Path $PSScriptRoot '..')
$published = (Resolve-Path $Publish).Path
# On a CI runner the app runs from a copy in the installer's own folder, the one place `setup next` calls an installation, so every scenario takes the real
# question and the helpers start only on its answer. Anywhere else that folder may be somebody's installed app, so the publish folder is run as it is and the
# question is skipped (a test-hook option).
$ci = [bool]$env:GITHUB_ACTIONS
$installed = Join-Path $env:LOCALAPPDATA 'Programs\Agent Queue'
$directory = if ($ci) { $installed } else { $published }
$skipSetup = if ($ci) { @() } else { @('--skip-setup-check') }
$exe = Join-Path $directory 'AgentQueue.exe'
$heavy = Join-Path $directory 'agent-heavy.exe'
New-Item -ItemType Directory -Force -Path $Output | Out-Null
$Output = Resolve-Path $Output
$state = Join-Path $env:LOCALAPPDATA 'agent-heavy'
$crashLog = Join-Path $env:LOCALAPPDATA 'AgentQueue\app\crash.log' # where an unhandled app failure is written

# What the running scenario can show when a wait runs out: its app and queue client, with the files their output went to.
$script:Current = $null

function Tail([string]$Path, [int]$Lines = 30) {
  if (-not (Test-Path $Path)) { return '(missing)' }
  $text = @(Get-Content -Tail $Lines -ErrorAction SilentlyContinue $Path) -join "`n"
  if ($text.Length -gt 4000) { $text = $text.Substring($text.Length - 4000) }
  if ($text) { $text } else { '(empty)' }
}

# Said once a wait has run out, before the failure is thrown, so the log explains a job that never started without the
# artifact: the queue's own answer, how the app and the client ended, the tails of the job and daemon logs, and what runs.
# Each part is bounded and guarded: a diagnostic that fails must not hide the failure it explains.
function Write-WaitDiagnostics([string]$What) {
  Write-Host "::group::diagnostics: $What"
  $parts = [ordered]@{
    'agent-heavy status --json' = { $text = (& $heavy status --json 2>&1 | Out-String); if ($text.Length -gt 4000) { $text.Substring(0, 4000) } else { $text } }
    'app' = { if ($script:Current -and $script:Current.App) { $app = $script:Current.App; "exited=$($app.HasExited) exit code=$(if ($app.HasExited) { $app.ExitCode } else { 'running' })`ncrash log: $(Tail $crashLog 10)" } else { '(no app)' } }
    'queue client' = { if ($script:Current -and $script:Current.Client) { $client = $script:Current.Client; "exited=$($client.HasExited) exit code=$(if ($client.HasExited) { $client.ExitCode } else { 'running' })`nstdout:`n$(Tail $script:Current.ClientOut 20)`nstderr:`n$(Tail $script:Current.ClientErr 20)" } else { '(no client started)' } }
    'job logs' = { (Get-ChildItem $state -Recurse -File -ErrorAction SilentlyContinue | Where-Object { $_.Name -match '^\d+\.log$' } | Select-Object -First 4 | ForEach-Object { "$($_.Name):`n$(Tail $_.FullName 20)" }) -join "`n" }
    'daemon log' = { (Get-ChildItem $state -Recurse -File -Filter 'daemon.log' -ErrorAction SilentlyContinue | Select-Object -First 2 | ForEach-Object { "$($_.FullName):`n$(Tail $_.FullName 30)" }) -join "`n" }
    'processes' = { (Get-Process -ErrorAction SilentlyContinue | Where-Object { $_.ProcessName -match '^(AgentQueue|agent-heavy|agent-remote|ping)$' } | Select-Object Id, ProcessName, StartTime | Format-Table -AutoSize | Out-String).TrimEnd() }
  }
  foreach ($name in $parts.Keys) {
    try { Write-Host "--- $name"; Write-Host (& $parts[$name]) } catch { Write-Host "(the $name diagnostic failed: $($_.Exception.Message))" }
  }
  Write-Host '::endgroup::'
}

# $Failure is the message, or a script block that builds it when the wait ends (what is still running by then).
function Wait-Until([scriptblock]$Condition, [int]$Seconds, $Failure) {
  $deadline = (Get-Date).AddSeconds($Seconds)
  while (-not (& $Condition)) {
    if ((Get-Date) -gt $deadline) {
      $message = "$(if ($Failure -is [scriptblock]) { & $Failure } else { $Failure }) (after $Seconds seconds)"
      Write-WaitDiagnostics $message
      throw $message
    }
    Start-Sleep -Milliseconds 500
  }
}
# A suspended process answers nothing and exits on nothing, which makes "supervise cannot finish its graceful stop" a state
# instead of a race against a timer whose resolution is about 16 ms on Windows.
Add-Type -Namespace Native -Name Suspend -MemberDefinition '[DllImport("ntdll.dll")] public static extern int NtSuspendProcess(IntPtr process);'
function Suspend-NativeProcess([int]$ProcessId) {
  $status = [Native.Suspend]::NtSuspendProcess((Get-Process -Id $ProcessId).Handle)
  if ($status -ne 0) { throw "NtSuspendProcess of $ProcessId failed with status 0x$('{0:X}' -f $status)." }
}
function Assert-That([bool]$Condition, [string]$Message) { if (-not $Condition) { throw $Message } }
# A process is named by its id and its creation time together: an id is reused. Win32_Process reports the parent id the system
# recorded, not a live parent, so csrss and winlogon (children of a session manager that has exited) are "children" of whichever
# process later took that number. A child counts only if it was created no earlier than its parent.
function Started([int]$ProcessId) { (Get-CimInstance Win32_Process -Filter "ProcessId=$ProcessId" -ErrorAction SilentlyContinue).CreationDate }
function Children([int]$ProcessId) {
  $created = Started $ProcessId
  if (-not $created) { return @() }
  @(Get-CimInstance Win32_Process -Filter "ParentProcessId=$ProcessId" | Where-Object { $_.CreationDate -ge $created } | ForEach-Object { [pscustomobject]@{ Id = [int]$_.ProcessId; Created = $_.CreationDate } })
}
# The processes, each an Id and a Created (or $null when only the id is known), that are still the same process now.
function Alive($Processes) {
  @($Processes | Where-Object {
    $live = Get-Process -Id $_.Id -ErrorAction SilentlyContinue
    $live -and ($null -eq $_.Created -or [math]::Abs(($live.StartTime - $_.Created).TotalSeconds) -lt 2)
  })
}

# What a failure needs to be understood from the artifact: the helpers' own logs, the state tree, the status lines
# supervise wrote and what the CLI says. Saved whether the scenario passed or not.
function Save-Diagnostics([string]$Label) {
  if (Test-Path $state) {
    Get-ChildItem $state -Recurse -Force -ErrorAction SilentlyContinue | Select-Object FullName, Length, Mode | Out-File (Join-Path $Output "$Label-state-tree.txt")
    Get-ChildItem $state -Recurse -File -Filter '*.log' -ErrorAction SilentlyContinue | ForEach-Object { Copy-Item $_.FullName (Join-Path $Output "$Label-$($_.Name)") -ErrorAction SilentlyContinue }
  }
  & $heavy status --json *> (Join-Path $Output "$Label-status.txt")
  # The scheduler helper, run alone for a few seconds: it must stay up (it once exited 125 here), and says why if it does not.
  $scheduler = Start-Process -FilePath $heavy -ArgumentList 'scheduler' -PassThru -WindowStyle Hidden -RedirectStandardOutput (Join-Path $Output "$Label-scheduler.out.txt") -RedirectStandardError (Join-Path $Output "$Label-scheduler.err.txt")
  if (-not $scheduler.WaitForExit(10000)) { Stop-Process -Id $scheduler.Id -Force -ErrorAction SilentlyContinue } else { "exit code $($scheduler.ExitCode)" | Out-File (Join-Path $Output "$Label-scheduler.exit.txt") }
  Get-Process | Where-Object { $_.ProcessName -match 'agent|ping' } | Select-Object Id, ProcessName, StartTime | Out-File (Join-Path $Output "$Label-processes.txt")
}

function Stop-Everything {
  Get-Process ping -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
  Get-Process AgentQueue, agent-heavy, agent-remote -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
  Wait-Until { -not (Get-Process AgentQueue, agent-heavy, agent-remote, ping -ErrorAction SilentlyContinue) } 30 'processes of an earlier scenario remain'
}

function Invoke-Scenario([string]$Name, [string[]]$AppArguments, [bool]$AppEndsItself, [string]$ExpectedPath = '', [bool]$SuspendSupervise = $false) {
  Write-Host "=== $Name"
  Stop-Everything
  if (Test-Path $state) { Remove-Item -Recurse -Force $state }
  $report = Join-Path $Output "supervise-$Name.json"
  Remove-Item -ErrorAction SilentlyContinue $report, "$report.quit", "$report.command-running", $crashLog
  $first = $Name -eq 'kill'
  # The installer's renamed images, which the app removes at launch once nothing runs them.
  $old = @('agent-heavy.old-ci1a.exe', 'agent-remote.old-ci2b.exe') | ForEach-Object { Join-Path $directory $_ }
  if ($first) { $old | ForEach-Object { Set-Content -Path $_ -Value 'old image' } }
  $client = $null
  $app = Start-Process -FilePath $exe -ArgumentList (@('--smoke-report', $report, '--await-startup') + $AppArguments) -PassThru
  $script:Current = @{ App = $app; Client = $null; ClientOut = (Join-Path $Output "$Name-client.out.txt"); ClientErr = (Join-Path $Output "$Name-client.err.txt") }
  try {
    Wait-Until { (Test-Path $report) -or $app.HasExited } 180 'the app wrote no startup report'
    Assert-That (Test-Path $report) "the app exited with code $($app.ExitCode) before it reported."
    Write-Host "report: $(Get-Content -Raw $report)"
    $result = Get-Content -Raw $report | ConvertFrom-Json
    Assert-That ($result.startup -eq 'Ready') "the helpers did not come up: $($result.startup) '$($result.startupMessage)'. Status lines: $($result.statusLines -join ' | ')"
    Assert-That ($result.superviseProcessId -gt 0) 'the app reports no supervise process.'
    Assert-That (-not $result.errorBarOpen) 'the Queue page shows an error once the helpers are Ready.'
    Assert-That ([bool]$result.superviseConfined) 'supervise is not in the app''s kill-on-close job, so only the lifeline guards it.'
    Assert-That ([string]::IsNullOrEmpty($result.startupBar)) "the window still shows a startup bar: '$($result.startupBar)'."
    $queue = $result.helpers.queue
    Assert-That ($null -ne $queue -and $queue.Phase -eq 'running' -and $queue.Pid -gt 0) "the queue helper is not running: $($queue | ConvertTo-Json -Compress)."
    $superviseId = [int]$result.superviseProcessId
    $supervise = [pscustomobject]@{ Id = $superviseId; Created = (Started $superviseId) }
    Assert-That ((Get-CimInstance Win32_Process -Filter "ProcessId=$superviseId").ParentProcessId -eq $app.Id) 'supervise is not a child of the app.'

    if ($first) {
      Assert-That (-not ($old | Where-Object { Test-Path $_ })) 'the app left an old image behind.'
      # Setup accepts the real chain as the lock holder (installAppOwnsHolder, Windows chain).
      $env:AGENT_QUEUE_REAL_APP_DIR = "$directory"
      $env:AGENT_QUEUE_REAL_HOLDER_PID = "$($queue.Pid)"
      Push-Location $root
      try {
        go test -p 2 -count=1 -v -run '^TestRealAppChain$' ./internal/backend
        if ($LASTEXITCODE -ne 0) { throw 'setup refused the real app, supervise, helper chain.' }
      } finally { Pop-Location }
    }

    # Before the job starts, so the app's quit (which the job triggers) finds supervise unable to stop. The daemon and the
    # helpers run on: supervise is only their supervisor, and the app's queue monitor talks to the daemon.
    if ($SuspendSupervise) {
      Suspend-NativeProcess $superviseId
      Write-Host "supervise $superviseId is suspended."
    }

    # The helpers as they stand before the job: their creation times, which a helper the app records at its quit gets by id.
    $before = @(Children $superviseId)
    # Alive compares start times. supervise is alive here by construction and its Created comes from the same CIM source as
    # every helper's, so Alive seeing it shows the two clocks agree: if they did not (a time zone difference between CIM and
    # Get-Process), "no helper survived" after the app ends would hold for any helper. The helpers are not asserted: supervise
    # starts short-lived children of its own (the build probe before each launch), which can exit between the snapshot and now.
    Assert-That (@(Alive @($supervise)).Count -eq 1) "Alive does not see supervise ($superviseId) while it runs: its start times from CIM and Get-Process disagree."

    # A queue job that must outlive the app.
    # Its output goes to files, which a wait that runs out prints the tails of: what a client says when the queue refuses it.
    $client = Start-Process -FilePath $heavy -ArgumentList @('run', '--', 'ping', '-n', '600', '127.0.0.1') -PassThru -WindowStyle Hidden -RedirectStandardOutput $script:Current.ClientOut -RedirectStandardError $script:Current.ClientErr
    # Keeps the exit code readable after the process has ended; a client that already ended has no handle to take, and the
    # wait that follows is the one that explains it.
    try { $null = $client.Handle } catch { }
    $script:Current.Client = $client
    Wait-Until { $status = & $heavy status --json 2>$null | ConvertFrom-Json -ErrorAction SilentlyContinue; $status -and @($status.jobs | Where-Object { $_.list -eq 'running' -and $_.kind -eq 'command' }).Count -ge 1 } 90 'the queue job never started'
    # The queue lists a job as running when it admits it; its command follows.
    Wait-Until { Get-Process ping -ErrorAction SilentlyContinue } 60 'the queue job has no running command'
    $ping = @(Get-Process ping -ErrorAction SilentlyContinue)
    # The app quits itself on the queue listing the job as running, which happens when the job is admitted, before its command
    # starts: a forced stop then ends the daemon the worker still needs. The app waits for this file instead, as the other
    # scenarios wait for the command before they end the app.
    if ($AppEndsItself) { Set-Content -Path "$report.command-running" -Value $ping[0].Id }

    # The helpers are supervise's children as they stand right before the app ends (a restart may have replaced one).
    if ($AppEndsItself) {
      Wait-Until { $app.HasExited } 60 'the app did not quit by itself'
      # A quit that crashed would also end the helpers (the job closes) and leave the job running, so the end is checked:
      # a clean exit, no crash log, and the way supervise ended, which the app recorded with the helpers it saw at that moment.
      Assert-That ($app.ExitCode -eq 0) "the app quit with exit code $($app.ExitCode), not 0."
      if (Test-Path $crashLog) { Assert-That $false "the app wrote a crash log: $(Get-Content -Raw $crashLog)" }
      Assert-That (Test-Path "$report.quit") 'the app recorded no quit.'
      $quit = Get-Content -Raw "$report.quit" | ConvertFrom-Json
      Assert-That ($quit.Path -eq $ExpectedPath) "supervise ended '$($quit.Path)', expected '$ExpectedPath'."
      Assert-That ([int]$quit.Supervise -eq $superviseId) 'the quit recorded another supervise.'
      $helperIds = @($quit.Helpers | ForEach-Object {
        $id = [int]$_
        [pscustomobject]@{ Id = $id; Created = ($before | Where-Object { $_.Id -eq $id } | Select-Object -First 1 -ExpandProperty Created -ErrorAction SilentlyContinue) }
      })
      Assert-That ($helperIds.Count -ge 1) 'the quit recorded no helpers alive at that moment.'
    } else {
      $helperIds = @(Children $superviseId)
      Assert-That ($helperIds.Count -ge 1) 'supervise has no helpers right before the kill.'
      Stop-Process -Id $app.Id -Force # TerminateProcess: no shutdown code runs
      $app.WaitForExit()
    }
    $everyHelper = @($supervise) + $helperIds
    Wait-Until { -not (Alive $everyHelper) } 60 { "a helper survived the app: $((Alive $everyHelper | ForEach-Object { (Get-Process -Id $_.Id -ErrorAction SilentlyContinue).ProcessName + ' ' + $_.Id }) -join ', ')" }
    Write-Host "supervise $superviseId and helpers $(($helperIds | ForEach-Object { $_.Id }) -join ', ') are gone."
    Assert-That ([bool](Get-Process -Id $ping[0].Id -ErrorAction SilentlyContinue)) 'the queue job ended with the app.'
    Write-Host "the queue job (ping $($ping[0].Id)) is still running."
  } finally {
    Save-Diagnostics $Name
    if ($client) { Stop-Process -Id $client.Id -Force -ErrorAction SilentlyContinue }
    Stop-Process -Id $app.Id -Force -ErrorAction SilentlyContinue
    $script:Current = $null # a wait of the next scenario or of the final cleanup must not describe this one
  }
}

# What a person would see of the setup page, from outside the app: its buttons are in the control view while it is up, and are not otherwise.
function Test-SetupPage([int]$ProcessId) {
  $controls = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $root 'scripts/test-windows-app-uia.ps1') -ProcessId $ProcessId -Controls) | ConvertFrom-Json
  return [bool](@($controls | Where-Object { $_.name -in 'Check again', 'Download current release', 'Show affected file' }).Count)
}

# Setup, with the real answer, from the installer's own folder (CI only: the copy is made at the start of this script).
function Invoke-SetupScenario([string]$Name, [string]$Kind) {
  Write-Host "=== $Name"
  if (-not $ci) { Write-Host "$Name runs from the installer's folder, which is only for a CI runner: skipped."; return }
  Stop-Everything
  if (Test-Path $state) { Remove-Item -Recurse -Force $state }
  $app = $null
  try {
    foreach ($leftover in @('agent-heavy.old-ci1a.exe', 'agent-remote.old-ci2b.exe')) { Remove-Item (Join-Path $directory $leftover) -Force -ErrorAction SilentlyContinue }
    $answer = (& $heavy setup next --json | Out-String).Trim()
    Assert-That ($LASTEXITCODE -eq 0) "setup next exited $LASTEXITCODE."
    Assert-That ($answer -eq '{"schemaVersion":1,"action":"none"}') "setup next answers '$answer' for a sound installation with nothing running."
    if ($Kind -eq 'unsound') { Remove-Item (Join-Path $directory 'agent-remote.exe') -Force }
    if ($Kind -eq 'missing') { Remove-Item (Join-Path $directory 'agent-heavy.exe') -Force }
    $report = Join-Path $Output "$Name.json"
    Remove-Item -ErrorAction SilentlyContinue $report, $crashLog
    $app = Start-Process -FilePath $exe -ArgumentList @('--smoke-report', $report, '--await-startup') -PassThru
    $script:Current = @{ App = $app; Client = $null; ClientOut = (Join-Path $Output "$Name-client.out.txt"); ClientErr = (Join-Path $Output "$Name-client.err.txt") }
    Wait-Until { (Test-Path $report) -or $app.HasExited } 180 'the app wrote no startup report'
    Assert-That (Test-Path $report) "the app exited with code $($app.ExitCode) before it reported."
    Write-Host "report: $(Get-Content -Raw $report)"
    $result = Get-Content -Raw $report | ConvertFrom-Json
    if ($Kind -eq 'sound') {
      Assert-That ($result.startup -eq 'Ready') "the helpers did not come up: $($result.startup) '$($result.startupMessage)'."
      Assert-That (-not [bool]$result.setup.everShown -and -not [bool]$result.setup.pageShown -and [bool]$result.setup.navigationShown) 'a start with a sound installation showed the setup page.'
      Assert-That ($result.setup.asked -eq 'Ready') "the check ended '$($result.setup.asked)'."
      # What the question cost before supervise could start; a sound installation reads three files and three locks.
      Assert-That ($null -ne $result.setup.askedMilliseconds -and [long]$result.setup.askedMilliseconds -lt 5000) "the setup question took $($result.setup.askedMilliseconds) ms."
      Write-Host "the setup question took $($result.setup.askedMilliseconds) ms."
      # The real chain holds the lifetime lock now: setup still says none, which is the Restart Manager naming the real daemon and the chain accepting it.
      $answer = (& $heavy setup next --json | Out-String).Trim()
      Assert-That ($answer -eq '{"schemaVersion":1,"action":"none"}') "setup next answers '$answer' with the app's own helpers running."

      # supervise dies after the restart throttle has run out (a crash, an end task): the app starts it again at once, while the daemon it had is still being ended with
      # its job, and the question must not call that a problem. No page, and the queue answers again.
      Wait-Until { ((Get-Date) - $app.StartTime).TotalSeconds -gt 12 } 60 'the app to run past the restart throttle'
      $superviseId = [int]$result.superviseProcessId
      # The page is watched for the whole of the recovery, not looked at once at the end: one that came up by itself would leave by itself again.
      $script:pageSeen = $false
      $sample = { if (Test-SetupPage $app.Id) { $script:pageSeen = $true } }
      Stop-Process -Id $superviseId -Force
      Wait-Until { & $sample; @(Children $app.Id | Where-Object { $_.Id -ne $superviseId -and @(Get-Process -Id $_.Id -ErrorAction SilentlyContinue | Where-Object { $_.ProcessName -eq 'agent-heavy' }).Count -gt 0 }).Count -ge 1 } 120 'supervise to come back after it was killed'
      Wait-Until { & $sample; $null -ne (& $heavy status --json 2>$null | ConvertFrom-Json -ErrorAction SilentlyContinue) } 120 'the queue to answer again after supervise was killed'
      & $sample
      Assert-That (-not $script:pageSeen) 'the setup page came up while supervise was killed and started again.'

      # The app is killed and started again at once: the old daemon may still be exiting, or still answering, and supervise adopts what answers.
      Stop-Process -Id $app.Id -Force
      $app.WaitForExit()
      $again = Join-Path $Output "$Name-restart.json"
      Remove-Item -ErrorAction SilentlyContinue $again, $crashLog
      $app = Start-Process -FilePath $exe -ArgumentList @('--smoke-report', $again, '--await-startup') -PassThru
      $script:Current.App = $app
      Wait-Until { (Test-Path $again) -or $app.HasExited } 180 'the restarted app wrote no startup report'
      Assert-That (Test-Path $again) "the restarted app exited with code $($app.ExitCode) before it reported."
      Write-Host "restart report: $(Get-Content -Raw $again)"
      $restarted = Get-Content -Raw $again | ConvertFrom-Json
      Assert-That ($restarted.startup -eq 'Ready') "the helpers did not come up after the app was killed and started again: $($restarted.startup) '$($restarted.startupMessage)'."
      Assert-That (-not [bool]$restarted.setup.everShown) 'the setup page came up when the app was started again at once.'
    } elseif ($Kind -eq 'unsound') {
      Assert-That ($result.startup -eq 'Failed') "the app started although a program is missing: $($result.startup) '$($result.startupMessage)'."
      Assert-That ($result.startupMessage -like 'Setup needs attention: Agent Queue is missing a file*') "the startup line says '$($result.startupMessage)'."
      Assert-That (@(@($result.setup.issues) -like '*agent-remote.exe is missing from the install folder*').Count -eq 1) "the page says '$(@($result.setup.issues) -join ' / ')', not that agent-remote.exe is missing."
      Assert-That ([bool]$result.setup.pageShown -and $result.setup.kind -eq 'Attention') "the setup page is not up for the requirement: $($result.setup | ConvertTo-Json -Compress)."
      Assert-That ((@($result.setup.buttons) -join '|') -eq 'Download current release|Show affected file|Quit|Check again') "the setup page's buttons are $(@($result.setup.buttons) -join '|')."
      Assert-That ($result.setup.focus -eq 'button Check again') "the keyboard is on '$($result.setup.focus)' when the page arrives ($($result.setup.focusWish))."
      # Its buttons are in the control view of a screen reader while it is up (the check that they are not, elsewhere, would pass for a page that never shows).
      Assert-That (Test-SetupPage $app.Id) 'the setup page is up and its buttons are not in the control view.'
      Assert-That (-not $result.superviseProcessId) 'supervise started although setup refused.'
      Assert-That (-not (Get-Process agent-heavy -ErrorAction SilentlyContinue)) 'a queue helper is running although setup refused.'
      # The program is put back, as a person would by running the installer: with no press of anything the app asks again at its own pace and starts the helpers.
      Copy-Item (Join-Path $published 'agent-remote.exe') (Join-Path $directory 'agent-remote.exe')
      Wait-Until { (Get-Process agent-heavy -ErrorAction SilentlyContinue) -and ($null -ne (& $heavy status --json 2>$null | ConvertFrom-Json -ErrorAction SilentlyContinue)) } 180 'the helpers did not come up by themselves after the program was put back'
      Assert-That (-not (Test-SetupPage $app.Id)) 'the setup page stayed up after the requirement was gone.'
      $answer = (& $heavy setup next --json | Out-String).Trim()
      Assert-That ($answer -eq '{"schemaVersion":1,"action":"none"}') "setup next answers '$answer' once the program is back."
    } else {
      # agent-heavy.exe itself is gone (quarantined, say): the build cannot be read, and an ordinary start says so on the page with the one way out, not only in a line that is
      # hidden behind it. The program is put back and the helpers come up by themselves.
      Assert-That ($result.startup -eq 'Failed') "the app started although agent-heavy.exe is missing: $($result.startup) '$($result.startupMessage)'."
      Assert-That ([bool]$result.setup.pageShown -and $result.setup.kind -eq 'Attention') "the setup page is not up for a missing agent-heavy.exe: $($result.setup | ConvertTo-Json -Compress)."
      Assert-That ((@($result.setup.buttons) -join '|') -eq 'Download current release|Show affected file|Quit|Check again') "the setup page's buttons are $(@($result.setup.buttons) -join '|')."
      Assert-That (@(@($result.setup.issues) -like '*agent-heavy.exe is missing from the install folder*').Count -eq 1) "the page says '$(@($result.setup.issues) -join ' / ')', not that agent-heavy.exe is missing."
      Assert-That (-not $result.superviseProcessId) 'supervise started although agent-heavy.exe is missing.'
      Copy-Item (Join-Path $published 'agent-heavy.exe') (Join-Path $directory 'agent-heavy.exe')
      Wait-Until { (Get-Process agent-heavy -ErrorAction SilentlyContinue) -and ($null -ne (& $heavy status --json 2>$null | ConvertFrom-Json -ErrorAction SilentlyContinue)) } 180 'the helpers did not come up by themselves after agent-heavy.exe was put back'
      Wait-Until { -not (Test-SetupPage $app.Id) } 60 'the setup page to leave once agent-heavy.exe was back'
    }
    if (Test-Path $crashLog) { Assert-That $false "the app wrote a crash log: $(Get-Content -Raw $crashLog)" }
  } finally {
    Save-Diagnostics $Name
    if ($app) { Stop-Process -Id $app.Id -Force -ErrorAction SilentlyContinue }
    Stop-Everything
    $script:Current = $null
  }
}

# Real key input to the foreground window (the menu holds it while it is open), and what the menu's keyboard focus is, read through UI Automation.
Add-Type -Namespace Native -Name Keys -MemberDefinition '[DllImport("user32.dll")] public static extern void keybd_event(byte key, byte scan, uint flags, UIntPtr extra);'
function Press([byte]$Key) { [Native.Keys]::keybd_event($Key, 0, 0, [UIntPtr]::Zero); [Native.Keys]::keybd_event($Key, 0, 2, [UIntPtr]::Zero) }
function Read-MenuFocus([int]$ProcessId) {
  $flyout = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $root 'scripts/test-windows-app-uia.ps1') -ProcessId $ProcessId -Flyout) | ConvertFrom-Json
  return $flyout.focused.name
}

# Quit from the icon's menu by the keyboard over the real helpers, in the order of a run on a real PC: the setup page asked for, the quick panel opened, then the menu. supervise is
# suspended, so the helpers' stop lasts its whole grace, and the installer's `--quit` arrives meanwhile as a second quit. The app must end on its own (a quit that only its fallback
# ended says so in crash.log, "Quit: ..."), no helper may remain, and the next launch must be the only app. CI only: it runs from the installer's folder.
function Invoke-MenuQuitScenario {
  $name = 'menu-quit'
  Write-Host "=== $name"
  if (-not $ci) { Write-Host "$name runs from the installer's folder, which is only for a CI runner: skipped."; return }
  Stop-Everything
  if (Test-Path $state) { Remove-Item -Recurse -Force $state }
  $report = Join-Path $Output "$name.json"
  $nextReport = Join-Path $Output "$name-next.json"
  $journal = "$report.panel"
  Remove-Item -ErrorAction SilentlyContinue $report, $journal, $nextReport, $crashLog
  $app = $null
  $next = $null
  try {
    $app = Start-Process -FilePath $exe -ArgumentList @('--smoke-report', $report, '--await-startup', '--setup', '--open-panel', '--open-tray-menu') -PassThru
    $script:Current = @{ App = $app; Client = $null; ClientOut = (Join-Path $Output "$name-client.out.txt"); ClientErr = (Join-Path $Output "$name-client.err.txt") }
    Wait-Until { (Test-Path $report) -or $app.HasExited } 180 'the app wrote no startup report'
    Assert-That (Test-Path $report) "the app exited with code $($app.ExitCode) before it reported."
    $result = Get-Content -Raw $report | ConvertFrom-Json
    Assert-That ($result.startup -eq 'Ready') "the helpers did not come up: $($result.startup) '$($result.startupMessage)'."
    $superviseId = [int]$result.superviseProcessId
    $supervise = [pscustomobject]@{ Id = $superviseId; Created = (Started $superviseId) }
    $helperIds = @(Children $superviseId)
    Assert-That ($helperIds.Count -ge 1) 'supervise has no helpers right before the quit.'
    Wait-Until { (Test-Path $journal) -and (@(Get-Content $journal -ErrorAction SilentlyContinue) -contains 'menu opened') } 60 'the menu did not open after the panel'
    for ($press = 0; $press -lt 4; $press++) {
      $held = Read-MenuFocus $app.Id
      if ($held -eq 'Quit Agent Queue') { break }
      Press 0x28 # Down
      Wait-Until { (Read-MenuFocus $app.Id) -ne $held } 20 "Down did not move the keyboard off '$held'"
    }
    Assert-That ((Read-MenuFocus $app.Id) -eq 'Quit Agent Queue') 'the keyboard did not reach Quit Agent Queue.'
    Suspend-NativeProcess $superviseId
    Press 0x0D # Enter
    $second = Start-Process -FilePath $exe -ArgumentList @('--quit', '--wait-seconds', '90') -PassThru
    Assert-That $second.WaitForExit(150000) 'the second quit did not end within 150 seconds.'
    Assert-That (@(0, 13) -contains $second.ExitCode) "the second quit ended with $($second.ExitCode), expected 0 (gone) or 13 (already quitting)."
    Assert-That $app.WaitForExit(120000) 'the app was still running two minutes after Quit.'
    Assert-That ($app.ExitCode -eq 0) "the app quit with exit code $($app.ExitCode), not 0."
    $fallback = @(if (Test-Path $crashLog) { Get-Content $crashLog | Where-Object { $_ -match 'Quit:' } })
    Assert-That ($fallback.Count -eq 0) "the quit needed its fallback: $($fallback -join ' | ')"
    $everyHelper = @($supervise) + $helperIds
    Wait-Until { -not (Alive $everyHelper) } 60 { "a helper survived the app: $((Alive $everyHelper | ForEach-Object { (Get-Process -Id $_.Id -ErrorAction SilentlyContinue).ProcessName + ' ' + $_.Id }) -join ', ')" }
    Assert-That (@(Get-Process AgentQueue -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $exe }).Count -eq 0) 'an AgentQueue process remains after Quit.'
    $next = Start-Process -FilePath $exe -ArgumentList @('--smoke-report', $nextReport, '--await-startup') -PassThru
    $script:Current = @{ App = $next; Client = $null; ClientOut = (Join-Path $Output "$name-client.out.txt"); ClientErr = (Join-Path $Output "$name-client.err.txt") }
    Wait-Until { (Test-Path $nextReport) -or $next.HasExited } 180 'the next launch wrote no startup report'
    Assert-That (Test-Path $nextReport) "the next launch exited with code $($next.ExitCode) before it reported."
    $running = @(Get-Process AgentQueue -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $exe })
    Assert-That ($running.Count -eq 1 -and $running[0].Id -eq $next.Id) "after the next launch these AgentQueue processes run: $(($running | ForEach-Object { $_.Id }) -join ', '), expected only $($next.Id)."
    Write-Host 'Quit by the keyboard ended the app and its helpers, and the next launch is the only one.'
  } finally {
    Save-Diagnostics $name
    foreach ($left in @($app, $next)) { if ($left) { Stop-Process -Id $left.Id -Force -ErrorAction SilentlyContinue } }
    $script:Current = $null
  }
}

try {
  if ($ci) {
    Assert-That (-not (Test-Path $installed)) "$installed exists already."
    New-Item -ItemType Directory -Force -Path (Split-Path $installed) | Out-Null
    Copy-Item -Recurse -Path $published -Destination $installed
  }
  Invoke-Scenario 'kill' $skipSetup $false
  Invoke-Scenario 'quit' ($skipSetup + @('--quit-when-job-runs')) $true 'graceful'
  Invoke-Scenario 'forced' ($skipSetup + @('--quit-when-job-runs', '--quit-grace-ms', '1')) $true 'forced' $true
  Invoke-SetupScenario 'setup-sound' 'sound'
  Invoke-SetupScenario 'setup-unsound' 'unsound'
  Invoke-SetupScenario 'setup-missing' 'missing'
  Invoke-MenuQuitScenario
  Write-Host 'Supervisor acceptance passed.'
} finally {
  Stop-Everything
  if ($ci) { Remove-Item -Recurse -Force $installed -ErrorAction SilentlyContinue }
}
# A native command's exit status (the diagnostics ask a stopped daemon for its status) must not become the step's.
exit 0
