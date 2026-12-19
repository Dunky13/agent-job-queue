# Acceptance of the Windows app's supervisor wiring, with the real app binary and the real Go helpers:
#   - the app starts `agent-heavy supervise` and the queue comes up (Ready), with no old image left behind;
#   - setup accepts the real app, supervise, helper chain as the lock holder;
#   - killing the app (TerminateProcess) ends supervise and every helper while a queue job keeps running.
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
$report = Join-Path $Output 'supervise.json'
Remove-Item -ErrorAction SilentlyContinue $report

function Wait-Until([scriptblock]$Condition, [int]$Seconds, [string]$Failure) {
  $deadline = (Get-Date).AddSeconds($Seconds)
  while (-not (& $Condition)) {
    if ((Get-Date) -gt $deadline) { throw "$Failure (after $Seconds seconds)" }
    Start-Sleep -Milliseconds 500
  }
}
function Assert-That([bool]$Condition, [string]$Message) { if (-not $Condition) { throw $Message } }

# The installer's renamed images, which the app removes at launch once nothing runs them.
$old = @('agent-heavy.old-ci1a.exe', 'agent-remote.old-ci2b.exe') | ForEach-Object { Join-Path $directory $_ }
$old | ForEach-Object { Set-Content -Path $_ -Value 'old image' }

# What a failure needs to be understood from the artifact: the helpers' own logs, the state tree and what the CLI says.
function Save-Diagnostics([string]$Label) {
  $state = Join-Path $env:LOCALAPPDATA 'agent-heavy'
  if (Test-Path $state) {
    Get-ChildItem $state -Recurse -Force -ErrorAction SilentlyContinue | Select-Object FullName, Length, Mode | Out-File (Join-Path $Output "$Label-state-tree.txt")
    Get-ChildItem $state -Recurse -File -Filter '*.log' -ErrorAction SilentlyContinue | ForEach-Object { Copy-Item $_.FullName (Join-Path $Output "$Label-$($_.Name)") -ErrorAction SilentlyContinue }
  }
  & $heavy status --json *> (Join-Path $Output "$Label-status.txt")
  Get-Process | Where-Object { $_.ProcessName -match 'agent|ping' } | Select-Object Id, ProcessName, StartTime | Out-File (Join-Path $Output "$Label-processes.txt")
}

$app = Start-Process -FilePath $exe -ArgumentList @('--smoke-report', $report, '--await-startup') -PassThru
$cleanup = @($app.Id)
try {
  Wait-Until { (Test-Path $report) -or $app.HasExited } 180 'the app wrote no startup report'
  Assert-That (Test-Path $report) "the app exited with code $($app.ExitCode) before it reported."
  Write-Host "report: $(Get-Content -Raw $report)"
  $result = Get-Content -Raw $report | ConvertFrom-Json
  Assert-That ($result.startup -eq 'Ready') "the helpers did not come up: $($result.startup) '$($result.startupMessage)'."
  Assert-That ($result.superviseProcessId -gt 0) 'the app reports no supervise process.'
  Assert-That ([string]::IsNullOrEmpty($result.startupBar)) "the window still shows a startup bar: '$($result.startupBar)'."
  Assert-That (-not ($old | Where-Object { Test-Path $_ })) 'the app left an old image behind.'
  $queue = $result.helpers.queue
  Assert-That ($null -ne $queue -and $queue.Phase -eq 'running' -and $queue.Pid -gt 0) "the queue helper is not running: $($queue | ConvertTo-Json -Compress)."
  $helperIds = @($result.helpers.PSObject.Properties | ForEach-Object { $_.Value.Pid } | Where-Object { $_ })
  $superviseId = [int]$result.superviseProcessId
  Assert-That ((Get-CimInstance Win32_Process -Filter "ProcessId=$superviseId").ParentProcessId -eq $app.Id) 'supervise is not a child of the app.'

  # Setup accepts the real chain as the lock holder (installAppOwnsHolder, Windows chain).
  $env:AGENT_QUEUE_REAL_APP_DIR = "$directory"
  $env:AGENT_QUEUE_REAL_HOLDER_PID = "$($queue.Pid)"
  Push-Location $root
  try {
    go test -p 2 -count=1 -v -run '^TestRealAppChain$' ./internal/backend
    if ($LASTEXITCODE -ne 0) { throw 'setup refused the real app, supervise, helper chain.' }
  } finally { Pop-Location }

  # A queue job that must outlive the app.
  $client = Start-Process -FilePath $heavy -ArgumentList @('run', '--', 'ping', '-n', '600', '127.0.0.1') -PassThru -WindowStyle Hidden
  $cleanup += $client.Id
  Wait-Until { $status = & $heavy status --json 2>$null | ConvertFrom-Json -ErrorAction SilentlyContinue; $status -and @($status.jobs | Where-Object { $_.list -eq 'running' -and $_.kind -eq 'command' }).Count -ge 1 } 90 'the queue job never started'
  $ping = @(Get-Process ping -ErrorAction SilentlyContinue)
  Assert-That ($ping.Count -ge 1) 'the queue job has no running command.'

  # Kill the app the way Task Manager does: no chance to run any shutdown code.
  Stop-Process -Id $app.Id -Force
  $app.WaitForExit()
  $everyHelper = @($superviseId) + $helperIds
  Wait-Until { -not (Get-Process -Id $everyHelper -ErrorAction SilentlyContinue) } 60 "a helper survived the app: $((Get-Process -Id $everyHelper -ErrorAction SilentlyContinue | ForEach-Object { $_.ProcessName + ' ' + $_.Id }) -join ', ')"
  Write-Host "supervise $superviseId and helpers $($helperIds -join ', ') are gone."
  Assert-That ([bool](Get-Process -Id $ping[0].Id -ErrorAction SilentlyContinue)) 'the queue job ended with the app.'
  Write-Host "the queue job (ping $($ping[0].Id)) is still running."
  Write-Host 'Supervisor acceptance passed.'
} catch {
  Save-Diagnostics 'failure'
  throw
} finally {
  Get-Process ping -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
  foreach ($id in $cleanup) { Stop-Process -Id $id -Force -ErrorAction SilentlyContinue }
  Get-Process agent-heavy, agent-remote -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
}
