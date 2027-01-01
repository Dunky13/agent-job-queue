#if TEST_HOOKS
using System.Text.Json;
using AgentQueue.Core.Shell;
using AgentQueue.Core.Supervision;
using AgentQueue.Flyouts;
using AgentQueue.Status;
using Microsoft.UI.Dispatching;

namespace AgentQueue;

// The launch check's side of the app: only a test-hook build has it. Once the first read has an outcome and the
// shell has placed the icon, the app runs its proofs on the Queue page and writes what it saw to a report file
// that scripts/test-windows-app.ps1 asserts. A release build has none of this.
public partial class App
{
    private DispatcherQueueTimer? smokeTimer;
    private bool reported, revisited, elapsedStarted;
    private object? inPlace, reorder, elapsedTick, change, bulk, hiddenTimer, detail, pane, systemProof, schedulingProof, generalProof, agentsProof, phoneProof, permissionsProof, setupProof, assistProof, learningProof;
    private bool changeStarted, bulkStarted, detailStarted, paneStarted, systemStarted, schedulingStarted, generalStarted, agentsStarted, phoneStarted, permissionsStarted, setupStarted, assistStarted, learningStarted;

    private void ShowRecordedStartup(string state)
    {
        var failed = state == "failed";
        var line = PanelStartup.From(failed ? Startup.Failed : Startup.Starting, failed ? BuildPin.Refusal(8, 7)! : "Starting…", canStopWaiting: state == "stopping");
        tray!.SetStartup(line);
        window!.ShowStartup(line, () => Task.CompletedTask, () => Task.CompletedTask);
    }

    // What the quit proofs assert: how supervise ended (gracefully, or by force at the grace) and which processes were
    // its helpers at the moment of quitting, re-read then, not taken from the startup report.
    private static (int Supervise, int[] Helpers)? RecordHelpers(HelperSupervisor helpers) =>
        (helpers.SuperviseProcessId, [.. helpers.Helpers.Values.Where(h => h.Pid is not null).Select(h => h.Pid!.Value)]);

    private void RecordQuit((int Supervise, int[] Helpers)? alive, StopOutcome outcome)
    {
        if (options.SmokeReport is null) return;
        File.WriteAllText(options.SmokeReport + ".quit", JsonSerializer.Serialize(new
        {
            Path = outcome.ToString().ToLowerInvariant(),
            Supervise = alive?.Supervise ?? 0,
            Helpers = alive?.Helpers ?? [],
        }));
    }

    // Kept in a field: the framework holds a watcher only weakly, so a local would be collected before the file appears and the held change would never finish.
    private FileSystemWatcher? agentsRelease;

    // The first change the page sends waits until the script creates this file, which the app learns from the file system (an event, not a timer).
    private void HoldAgentChangesUntilReleased(FixtureBackend recorded, string release)
    {
        var held = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        recorded.HoldChange = held;
        var watcher = agentsRelease = new FileSystemWatcher(Path.GetDirectoryName(release)!, Path.GetFileName(release));
        watcher.Created += (_, _) =>
        {
            held.TrySetResult();
            watcher.Dispose();
        };
        watcher.EnableRaisingEvents = true;
        if (File.Exists(release)) held.TrySetResult();
    }

    private void StopSmokeReport() => smokeTimer?.Stop();

    private void StartSmokeReport(DispatcherQueue queue)
    {
        var started = DateTime.UtcNow;
        StartPanelHooks();
        smokeTimer = queue.CreateTimer();
        smokeTimer.Interval = TimeSpan.FromMilliseconds(250);
        smokeTimer.Tick += (_, _) =>
        {
            if (monitor is null || tray is null || window is null) return;
            // The quit proofs end the app once the real queue is running a job: graceful, or forced by a grace of a few milliseconds.
            // They run after the startup report, which is written as soon as the helpers are ready, so the timer keeps going.
            // The queue lists a job as running when it admits it and its command follows, and a forced stop that lands between the
            // two ends the daemon the worker still needs. So the script, which sees the command's process, says when it runs by
            // writing <report>.command-running, and the app quits only then.
            if (options.QuitWhenJobRuns && Interlocked.CompareExchange(ref quitting, 0, 0) == 0
                && options.SmokeReport is { } reportPath && File.Exists(reportPath + ".command-running")
                && monitor.Latest?.Jobs.Any(j => j.List == Core.Contract.JobList.Running && j.Kind == "command") == true)
            {
                Fault.Run(() => QuitAsync(options.QuitGraceMilliseconds is { } ms ? TimeSpan.FromMilliseconds(ms) : null));
                return;
            }
            if (reported) return;
            // A recorded startup state has no queue answering behind it, so it does not wait for a read.
            if (options.StartupFixture is null && (monitor.IsReading || !monitor.HasOutcome)) return;
            if (options.Revisit && !revisited)
            {
                revisited = true;
                window.Revisit();
                return;
            }
            if (options.Revisit && (window.QueueLoads < 2 || !window.QueueListening)) return;
            if (options.Revisit && !RunProofs()) return;
            if (options.ProveSystem && !RunSystemProof()) return;
            if (options.ProveScheduling && !RunPageProof(window.ProveSchedulingAsync, ref schedulingStarted, schedulingProof, proof => schedulingProof = proof)) return;
            if (options.ProveGeneral && !RunPageProof(window.ProveGeneralAsync, ref generalStarted, generalProof, proof => generalProof = proof)) return;
            if (options.Page == "agents" && !window.AgentsRead) return;
            if (options.ProveAgents && !RunPageProof(window.ProveAgentsAsync, ref agentsStarted, agentsProof, proof => agentsProof = proof)) return;
            // Ask agent over the recorded report, which the launch opens as a person would; with --assist-send, the answer too.
            if (options.AssistOpen && !window.AssistReady) return;
            if (options.ProveAssist && !RunPageProof(window.ProveAssistAsync, ref assistStarted, assistProof, proof => assistProof = proof)) return;
            // Learning over Go's recorded groups, once its first read and the group the launch asked for are on screen.
            if (options.Page == "learning" && options.LearningCatalog is not null && !window.LearningRead) return;
            if (options.ProveLearning && !RunPageProof(window.ProveLearningAsync, ref learningStarted, learningProof, proof => learningProof = proof)) return;
            if (options.Page == "phoneAccess" && !window.PhoneRead) return;
            if (options.ProvePhone && !RunPageProof(window.ProvePhoneAsync, ref phoneStarted, phoneProof, proof => phoneProof = proof)) return;
            if (options.Page == "permissions" && !window.PermissionsRead) return;
            if (options.ProvePermissions && !RunPageProof(window.ProvePermissionsAsync, ref permissionsStarted, permissionsProof, proof => permissionsProof = proof)) return;
            if (options.ProveSetup && !RunPageProof(window.ProveSetupAsync, ref setupStarted, setupProof, proof => setupProof = proof)) return;
            if (options.AwaitStartup && supervisor is not { Startup: Startup.Ready or Startup.Failed }) return;
            if (options.ProvePanel && !RunPageProof(ProvePanelAsync, ref panelStarted, panelProof, proof => panelProof = proof)) return;
            var bounds = tray.Bounds();
            var popups = window.OpenPopups();
            var waiting = bounds is null || (options.Confirm is not null && popups == 0) || (options.AssistOpen && popups == 0) || (options.CrashBehindQuestion && popups == 0) || !window.DetailReady || window.SetupFocusPending
                || (options.CrashLog is not null && !window.CrashSettled)
                || (options.PressReportProblem && (monitor.Backend.Desktop as RecordingDesktop)?.Requests.Count == 0);
            if (waiting && DateTime.UtcNow - started < TimeSpan.FromSeconds(20)) return;
            reported = true;
            if (!options.QuitWhenJobRuns) smokeTimer.Stop();
            var report = new Dictionary<string, object?>
            {
                ["window"] = window.Title,
                ["queueBadge"] = window.QueueBadgeShown(),
                ["frame"] = window.Frame,
                ["maximized"] = window.IsMaximized,
                ["crashSummary"] = window.CrashSummary,
                ["crashReported"] = window.CrashReported,
                ["copyFailureSaid"] = window.CopyFailureSaid,
                ["crashTrace"] = window.CrashTrace,
                ["desktopRequests"] = (monitor.Backend.Desktop as RecordingDesktop)?.Requests.Select(r => new { r.Kind, r.Value }),
                ["pages"] = AppDestination.All.Count,
                ["navigationItems"] = window.NavigationItemCount(),
                ["page"] = options.Page ?? "queue",
                ["trayIconAdded"] = tray.IsAdded,
                ["trayIconBounds"] = bounds is { } b ? new[] { b.Left, b.Top, b.Right, b.Bottom } : null,
                ["overflowHintShown"] = window.OverflowHintVisible,
                ["overflowHintCloseName"] = window.OverflowHintCloseName,
                ["openPopups"] = popups,
                ["queueStatusWord"] = monitor.Latest?.Queue.StatusWord,
                ["jobs"] = monitor.Latest?.Jobs.Count,
                ["renderedRows"] = window.RenderedJobRows(),
                ["trimmedRowTexts"] = window.TrimmedRowTexts(),
                ["errorBarOpen"] = window.ErrorBarOpen(),
                ["queueLoads"] = window.QueueLoads,
                ["queueListening"] = window.QueueListening,
                ["inPlaceUpdate"] = inPlace,
                ["reorder"] = reorder,
                ["elapsedTick"] = elapsedTick,
                ["change"] = change,
                ["bulk"] = bulk,
                ["detail"] = detail,
                ["pane"] = pane,
                ["hiddenTimer"] = hiddenTimer,
                ["system"] = window.SystemShown(),
                ["systemProof"] = systemProof,
                ["systemListening"] = window.SystemListening,
                ["windowShown"] = window.IsShown,
                ["scheduling"] = window.SchedulingShown(),
                ["schedulingProof"] = schedulingProof,
                ["schedulingListening"] = window.SchedulingListening,
                ["general"] = window.GeneralShown(),
                ["generalProof"] = generalProof,
                ["agents"] = window.AgentsShown(),
                ["agentsProof"] = agentsProof,
                ["phone"] = window.PhoneShown(),
                ["phoneProof"] = phoneProof,
                ["phoneListening"] = window.PhoneListening,
                ["assist"] = window.AssistShown(),
                ["assistProof"] = assistProof,
                ["learning"] = window.LearningShown(),
                ["learningProof"] = learningProof,
                ["learningListening"] = window.LearningListening,
                ["permissions"] = window.PermissionsShown(),
                ["permissionsProof"] = permissionsProof,
                ["setup"] = window.SetupShown(supervisor),
                ["setupProof"] = setupProof,
                ["queueNotes"] = window.QueueNotes(),
                ["queueMeters"] = window.QueueMeters(),
                ["queueHint"] = window.QueueHint(),
                ["startup"] = supervisor?.Startup.ToString(),
                ["startupMessage"] = supervisor?.Message,
                ["startupDiagnostic"] = supervisor?.Diagnostic,
                ["startupBar"] = window.StartupText,
                ["startupAction"] = window.StartupAction,
                ["selectionBar"] = window.SelectionText,
                ["superviseProcessId"] = supervisor?.SuperviseProcessId,
                ["superviseConfined"] = supervisor?.SuperviseConfined,
                ["statusLines"] = supervisor?.Lines,
                ["helpers"] = supervisor?.Helpers.ToDictionary(h => h.Key, h => new { h.Value.Phase, h.Value.Pid, h.Value.Reason }),
                ["error"] = monitor.Error,
                ["panel"] = panelProof,
            };
            File.WriteAllText(options.SmokeReport!, JsonSerializer.Serialize(report));
            // The menu is modal: it opens after the report, so a capture taken from outside shows it open.
            OpenFlyoutsForCapture(queue);
        };
        smokeTimer.Start();
        // A scenario that waits on the real queue leaves what the app saw of it, so a stall can be understood afterwards.
        if (options.QuitWhenJobRuns && monitor is not null)
            monitor.Changed += () => File.WriteAllText(options.SmokeReport + ".last", JsonSerializer.Serialize(new Dictionary<string, object?>
            {
                ["error"] = monitor.Error,
                ["jobs"] = monitor.Latest?.Jobs.Select(j => new { j.Id, List = j.List.ToString(), j.Kind, j.State }),
            }));
    }

    // The System page's proof, asynchronous like the detail's: it starts once the page is on screen, runs once and is waited for.
    private bool RunSystemProof()
    {
        if (systemProof is not null) return true;
        if (!systemStarted && window!.ProveSystemAsync() is { } proving)
        {
            systemStarted = true;
            Fault.Run(async () =>
            {
                try
                {
                    var proof = await proving;
                    systemProof = new { proof.Checks, proof.Seen, proof.Error };
                }
                catch (Exception error)
                {
                    // A proof that cannot finish says where, in the report, instead of ending the app before it writes one.
                    systemProof = new { Error = error.ToString() };
                }
            });
        }
        return false;
    }

    // A page's proof, asynchronous like the System page's: it starts once the page is on screen, runs once and is waited for. A proof that cannot
    // finish says where, in the report, instead of ending the app before it writes one.
    private static bool RunPageProof(Func<Task<Pages.PageProof>?> start, ref bool started, object? result, Action<object> finished)
    {
        if (result is not null) return true;
        if (!started && start() is { } proving)
        {
            started = true;
            Fault.Run(async () =>
            {
                try
                {
                    var proof = await proving;
                    finished(new { proof.Checks, proof.Seen, proof.Error });
                }
                catch (Exception error)
                {
                    finished(new { Error = error.ToString() });
                }
            });
        }
        return false;
    }

    // Runs the proofs in order, one per timer tick where they need the real timers to run in between. True when all are done.
    private bool RunProofs()
    {
        if (inPlace is null && window!.ProveInPlaceUpdate() is { } proof)
        {
            inPlace = new { proof.Acquired, proof.SameRows, proof.FocusKept, proof.Updated };
            return false;
        }
        if (reorder is null && window!.ProveReorder() is { } moves)
        {
            reorder = new { moves.Swapped, moves.Promoted, moves.Removed, moves.Restored, moves.RowNames, moves.FocusKeptOnSwap, moves.FocusKeptOnPromote };
            return false;
        }
        if (change is null)
        {
            // Through the real ChangeAsync: it is asynchronous, so the proof runs once and its result is waited for.
            if (!changeStarted && window!.ProveChangeAsync() is { } proving)
            {
                changeStarted = true;
                Fault.Run(async () =>
                {
                    var result = await proving;
                    change = new { result.Acquired, result.NoticeShown, result.FocusKept, result.CloseNamed, result.NoticeExpires, result.ErrorAnnounced, result.LayoutStable };
                });
            }
            return false;
        }
        if (bulk is null)
        {
            if (!bulkStarted && window!.ProveBulkMoveAsync() is { } moving)
            {
                bulkStarted = true;
                Fault.Run(async () =>
                {
                    try
                    {
                        bulk = new { Failed = await moving };
                    }
                    catch (Exception error)
                    {
                        bulk = new { Failed = new[] { error.ToString() } };
                    }
                });
            }
            return false;
        }
        if (detail is null)
        {
            // The job detail and its desktop requests, through the real controls; asynchronous, so it runs once and is waited for.
            if (!detailStarted && window!.ProveDetailAsync() is { } showing)
            {
                detailStarted = true;
                Fault.Run(async () =>
                {
                    try
                    {
                        detail = await showing;
                    }
                    catch (Exception error)
                    {
                        // A proof that cannot finish says where, in the report, instead of ending the app before it writes one.
                        detail = new { Error = error.ToString() };
                    }
                });
            }
            return false;
        }
        if (pane is null)
        {
            // The navigation pane around the detail, with the window narrowed while it is open; asynchronous like the detail proof.
            if (!paneStarted)
            {
                paneStarted = true;
                Fault.Run(async () =>
                {
                    try
                    {
                        var result = await window!.ProvePaneAsync();
                        pane = new { result.Started, result.Restored, result.NotOverTheContent, result.RestoredAfterTheWidthWasBack, result.Seen };
                    }
                    catch (Exception error)
                    {
                        pane = new { Error = error.ToString() };
                    }
                });
            }
            return false;
        }
        if (hiddenTimer is null && window!.ProveHiddenTimer() is { } hidden)
        {
            hiddenTimer = new { hidden.StoppedWhenHidden, hidden.RunningWhenShown };
            return false;
        }
        // The elapsed proof moves the clock and waits for the page's own one-second timer to act on it.
        if (!elapsedStarted)
        {
            elapsedStarted = window!.StartElapsedProof();
            return false;
        }
        if (elapsedTick is null)
        {
            if (window!.ElapsedProofResult() is { } tick) elapsedTick = new { tick.Ticked, tick.Restored, tick.Timer };
            return false;
        }
        return true;
    }
}
#endif
