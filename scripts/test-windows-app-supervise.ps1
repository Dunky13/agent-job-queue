# Acceptance of the Windows app's supervisor wiring, with the real app binary and the real Go helpers, in three scenarios:
#   kill   the app is ended with TerminateProcess (Task Manager's End task): no shutdown code runs;
#   quit   the app quits itself the way the notification-area menu's Quit does (supervise stops gracefully);
#   forced the same Quit while supervise is suspended, so it cannot finish its graceful stop and the app ends it by force
#          (the grace is one millisecond only to keep the scenario short; the outcome does not depend on it) while a queue job runs.
# In each, a queue job is running when the app ends. supervise and every helper must be gone, and the job's command must
# still be running. The first scenario also checks the startup report, the removal of planted old images, and that setup
# accepts the real app, supervise, helper chain as the lock holder.
param(
  [Parameter(Mandatory)][string]$Publish,
  [Parameter(Mandatory)][string]$Output
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$root = Resolve-Path (Join-Path $PSScriptRoot '..')
$directory = Resolve-Path $Publish
$exe = Join-Path $directory 'AgentQueue.exe'
$heavy = Join-Path $directory 'agent-heavy.exe'
New-Item -ItemType Directory -Force -Path $Output | Out-Null
$Output = Resolve-Path $Output
$state = Join-Path $env:LOCALAPPDATA 'agent-heavy'
$crashLog = Join-Path $env:LOCALAPPDATA 'AgentQueue\app\crash.log' # where an unhandled app failure is written

# $Failure is the message, or a script block that builds it when the wait ends (what is still running by then).
function Wait-Until([scriptblock]$Condition, [int]$Seconds, $Failure) {
  $deadline = (Get-Date).AddSeconds($Seconds)
  while (-not (& $Condition)) {
    if ((Get-Date) -gt $deadline) { throw "$(if ($Failure -is [scriptblock]) { & $Failure } else { $Failure }) (after $Seconds seconds)" }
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
  Remove-Item -ErrorAction SilentlyContinue $report, "$report.quit", $crashLog
  $first = $Name -eq 'kill'
  # The installer's renamed images, which the app removes at launch once nothing runs them.
  $old = @('agent-heavy.old-ci1a.exe', 'agent-remote.old-ci2b.exe') | ForEach-Object { Join-Path $directory $_ }
  if ($first) { $old | ForEach-Object { Set-Content -Path $_ -Value 'old image' } }
  $app = Start-Process -FilePath $exe -ArgumentList (@('--smoke-report', $report, '--await-startup') + $AppArguments) -PassThru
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
    $client = Start-Process -FilePath $heavy -ArgumentList @('run', '--', 'ping', '-n', '600', '127.0.0.1') -PassThru -WindowStyle Hidden
    Wait-Until { $status = & $heavy status --json 2>$null | ConvertFrom-Json -ErrorAction SilentlyContinue; $status -and @($status.jobs | Where-Object { $_.list -eq 'running' -and $_.kind -eq 'command' }).Count -ge 1 } 90 'the queue job never started'
    # The queue lists a job as running when it admits it; its command follows.
    Wait-Until { Get-Process ping -ErrorAction SilentlyContinue } 60 'the queue job has no running command'
    $ping = @(Get-Process ping -ErrorAction SilentlyContinue)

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
  }
}

try {
  Invoke-Scenario 'kill' @() $false
  Invoke-Scenario 'quit' @('--quit-when-job-runs') $true 'graceful'
  Invoke-Scenario 'forced' @('--quit-when-job-runs', '--quit-grace-ms', '1') $true 'forced' $true
  Write-Host 'Supervisor acceptance passed.'
} finally {
  Stop-Everything
}
# A native command's exit status (the diagnostics ask a stopped daemon for its status) must not become the step's.
exit 0
