using System.Globalization;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;
using Microsoft.UI.Xaml.Media;

namespace AgentQueue.Pages;

/// <summary>
/// The Queue page: the queue's status word and counts, then Running, Waiting and Finished, in the Mac's order and
/// words. Every word, tone and action state is Go's; this page only lays them out. The page is built once and
/// updated in place: each section is a stack of row views keyed by job, so a status update changes the rows' text
/// and buttons and never replaces a row, and the keyboard and Narrator keep their place. A row that moves is
/// removed from its stack and inserted again (never re-parented while attached), and Narrator hears "item x of y"
/// from each row's set position and size. A row has no click action yet (the inspector arrives with the job detail port); its
/// actions are trailing buttons and a context menu, as ADR 0008 requires, with the Mac's labels.
/// </summary>
internal sealed class QueuePage : UserControl
{
    private const int WaitingPreview = 5;
    private static readonly AppDestination Destination = AppDestination.All[0];

    private readonly QueueMonitor monitor;
    private readonly string? confirmationToShow;
    private readonly StackPanel body = Ui.Column(Ui.Space(3));
    private readonly InfoBar notice = new() { IsClosable = true, IsOpen = false, Visibility = Visibility.Collapsed };
    private readonly InfoBar errorBar = new() { Severity = InfoBarSeverity.Error, IsClosable = false, IsOpen = false, Visibility = Visibility.Collapsed };
    private readonly StackPanel connecting = Ui.Column(Ui.Space(2));
    private readonly TextBlock connectingTitle = Ui.Text("Connecting to queue", "SubtitleTextBlockStyle");
    private readonly Grid summary = new() { ColumnSpacing = Ui.Space(3) };
    private readonly TextBlock statusWord = Ui.Text("");
    private readonly TextBlock activeText = Ui.Secondary("", caption: false);
    private readonly Button resume, refresh;
    private readonly TextBlock resumeReason = Ui.Secondary("");
    private readonly InfoBar pausedBar = new() { Severity = InfoBarSeverity.Warning, IsClosable = false, IsOpen = false, Visibility = Visibility.Collapsed };
    private readonly InfoBar drainBar = new() { Severity = InfoBarSeverity.Error, IsClosable = false, IsOpen = false, Visibility = Visibility.Collapsed };
    private readonly Button stopDraining;
    private readonly SectionView running, waiting, finished;
    private readonly Dictionary<(JobList List, int Id), JobRowView> rows = [];
    private ActionState? resumeState, undrainState;
    private Tone shownTone;
    private readonly DispatcherTimer elapsed = new() { Interval = TimeSpan.FromSeconds(1) };
    private bool confirmationShown, changing, showsAllWaiting, listening, toneShown;

    public QueuePage(QueueMonitor monitor, string? confirmationToShow)
    {
        this.monitor = monitor;
        this.confirmationToShow = confirmationToShow;
        running = new SectionView("Running", "", "Nothing running", "");
        waiting = new SectionView("Waiting", "In start order", "Nothing waiting", "Jobs wait here while the queue is full or paused.");
        finished = new SectionView("Finished", "Newest first", "Nothing finished yet", "Jobs appear here with their outcome once they end.");
        resume = Ui.Named(new Button { Content = "Resume queue", Style = Ui.Style("AccentButtonStyle"), Visibility = Visibility.Collapsed }, "Resume queue");
        resume.Click += (_, _) => Fault.Run(() => ChangeAsync(QueueCommand.Resume, resumeState!));
        stopDraining = Ui.Named(new Button { Content = "Stop draining" }, "Stop draining");
        stopDraining.Click += (_, _) => Fault.Run(() => ChangeAsync(QueueCommand.UndrainKeepPaused, undrainState!));
        drainBar.ActionButton = stopDraining;
        waiting.Fold.Click += (_, _) =>
        {
            showsAllWaiting = !showsAllWaiting;
            Apply();
        };

        refresh = Ui.Named(new Button { Content = "Refresh" }, "Refresh the queue");
        refresh.Click += (_, _) => Fault.Run(monitor.RefreshAsync);
        connecting.Children.Add(connectingTitle);
        connecting.Children.Add(Ui.Secondary("Use Refresh to reconnect to agent-heavy.", caption: false));
        summary.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        summary.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var line = Ui.Row(Ui.Space(2));
        line.Children.Add(statusWord);
        line.Children.Add(activeText);
        summary.Children.Add(line);
        Grid.SetColumn(resume, 1);
        summary.Children.Add(resume);

        body.Padding = new Thickness(Ui.Space(5));
        foreach (UIElement item in new UIElement[] { PageScaffold.Header(Destination, refresh), notice, errorBar, connecting, summary, resumeReason, pausedBar, drainBar, running.Root, waiting.Root, finished.Root })
            body.Children.Add(item);
        Content = new ScrollViewer { Content = body, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };

        // A running job's elapsed time moves every second while the page is shown, as the Mac's row does.
        elapsed.Tick += (_, _) =>
        {
            foreach (var row in rows.Values) row.Tick();
#if TEST_HOOKS
            elapsedTicks++;
            AdvanceElapsedProof();
#endif
        };
        // The window caches this page, so it listens while it is on screen and draws what it missed when it returns.
        Loaded += (_, _) =>
        {
            monitor.VisibilityChanged += UpdateElapsedTimer;
            monitor.Changed += Apply;
            listening = true;
            Loads++;
            UpdateElapsedTimer();
            Apply();
        };
        Unloaded += (_, _) =>
        {
            monitor.VisibilityChanged -= UpdateElapsedTimer;
            monitor.Changed -= Apply;
            listening = false;
            UpdateElapsedTimer();
        };
    }

    /// <summary>How many times the page has been shown, whether it is listening to the monitor now, and what it drew; the launch check reports them.</summary>
    public int Loads { get; private set; }
    public bool IsListening => listening;
    public int RenderedRows => running.Items.Count + waiting.Items.Count + finished.Items.Count;
    public bool ElapsedTimerRunning => elapsed.IsEnabled;
    public bool ShowsError => monitor.Error is not null || (notice.IsOpen && notice.Severity == InfoBarSeverity.Error);

    private sealed record FocusMemory(int Id, int[] Neighbours);

    private static JobRowView? RowContaining(DependencyObject? element)
    {
        for (var node = element; node is not null; node = VisualTreeHelper.GetParent(node))
        {
            if (node is JobRowView row) return row;
        }
        return null;
    }

    // Which job's row holds the keyboard, and the jobs beside it, so focus can follow the job when its row moves.
    private FocusMemory? CaptureFocus()
    {
        if (XamlRoot is null || RowContaining(FocusManager.GetFocusedElement(XamlRoot) as DependencyObject) is not { } row) return null;
        var items = new[] { running, waiting, finished }.First(section => section.Items.Contains(row)).Items;
        var at = items.IndexOf(row);
        var near = new List<int>();
        if (at + 1 < items.Count) near.Add(items[at + 1].Job.Id);
        if (at > 0) near.Add(items[at - 1].Job.Id);
        return new FocusMemory(row.Job.Id, [.. near]);
    }

    // After a change the acted-on job's row may have moved, been replaced in another section or gone. When the keyboard is
    // still in that job's row, or has fallen to the window, it goes to the job's row wherever it is, else to a neighbour,
    // else to the page's first control, so it never stays lost. When the operator has moved on to something else it is left
    // alone.
    private bool RestoreFocus(FocusMemory? memory)
    {
        if (memory is null || XamlRoot is null) return false;
        var current = FocusManager.GetFocusedElement(XamlRoot) as DependencyObject;
        var inRow = RowContaining(current);
        var movedOn = current is not null && IsInsidePage(current) && inRow?.Job.Id != memory.Id;
        if (movedOn) return false;
        foreach (var id in new[] { memory.Id }.Concat(memory.Neighbours))
        {
            foreach (var candidate in rows.Values.Where(r => r.Job.Id == id))
            {
                if (candidate.FocusFirstButton()) return true;
            }
        }
        return refresh.Focus(FocusState.Programmatic);
    }

    private bool IsInsidePage(DependencyObject element)
    {
        for (var node = element; node is not null; node = VisualTreeHelper.GetParent(node))
        {
            if (ReferenceEquals(node, body)) return true;
        }
        return false;
    }

    private bool FocusIsIn(JobRowView row) => XamlRoot is not null && ReferenceEquals(RowContaining(FocusManager.GetFocusedElement(XamlRoot) as DependencyObject), row);

    // The elapsed-time timer runs only while the page is on screen and the window is showing: Hide() to the tray
    // raises no Unloaded, so the window's visibility is what stops it.
    private void UpdateElapsedTimer()
    {
        if (listening && monitor.WindowVisible) elapsed.Start();
        else elapsed.Stop();
    }

    private void Apply()
    {
        try
        {
            Apply(monitor.Latest);
        }
        catch (ContractException error)
        {
            ShowNotice(InfoBarSeverity.Error, error.Message);
        }
    }

    private void Apply(Snapshot? snapshot)
    {
        Open(errorBar, monitor.Error is not null);
        errorBar.Title = snapshot is null ? "Cannot load the queue" : "Showing the last received queue. Actions are disabled.";
        errorBar.Message = monitor.Error ?? "";
        connectingTitle.Text = monitor.HasOutcome ? "Cannot load the queue" : "Connecting to queue";
        var show = snapshot is null ? Visibility.Collapsed : Visibility.Visible;
        connecting.Visibility = snapshot is null ? Visibility.Visible : Visibility.Collapsed;
        foreach (UIElement item in new UIElement[] { summary, running.Root, waiting.Root, finished.Root }) item.Visibility = show;
        if (snapshot is null)
        {
            Open(pausedBar, false);
            Open(drainBar, false);
            return;
        }

        // A change in flight does not disable the buttons (that would drop the keyboard focus); `changing` refuses a second one.
        var enabled = monitor.Error is null;
        var queue = snapshot.Queue;
        statusWord.Text = queue.StatusWord;
        if (!toneShown || shownTone != queue.Tone)
        {
            statusWord.Style = Ui.ToneStyle(queue.Tone, strong: true);
            (shownTone, toneShown) = (queue.Tone, true);
        }
        activeText.Text = queue.ActiveText;
        resumeState = queue.Actions?.Resume;
        resume.Visibility = resumeState is { Visible: true } ? Visibility.Visible : Visibility.Collapsed;
        if (resumeState is { Visible: true } r)
        {
            resume.IsEnabled = enabled && r.Enabled;
            ReasonFor(resume, r);
        }
        // Go's reason the visible Resume is unavailable, printed where it can be read (a disabled button shows no tooltip).
        resumeReason.Text = resumeState is { Visible: true, Enabled: false, Reason: { Length: > 0 } why } ? why : "";
        resumeReason.Visibility = resumeReason.Text.Length > 0 ? Visibility.Visible : Visibility.Collapsed;
        Open(pausedBar, queue.PausedText is { Length: > 0 });
        pausedBar.Message = queue.PausedText ?? "";
        undrainState = queue.Actions?.Undrain;
        Open(drainBar, queue.DrainError is { Length: > 0 });
        drainBar.Message = (queue.DrainError ?? "") + (undrainState is { Visible: true, Enabled: false, Reason: { Length: > 0 } stop } ? "\n" + stop : "");
        stopDraining.Visibility = undrainState is { Visible: true } ? Visibility.Visible : Visibility.Collapsed;
        if (undrainState is { Visible: true } u)
        {
            stopDraining.IsEnabled = enabled && u.Enabled;
            ReasonFor(stopDraining, u);
        }

        var runningJobs = snapshot.Jobs.Where(j => j.List == JobList.Running).ToList();
        var waitingJobs = snapshot.Jobs.Where(j => j.List == JobList.Waiting).ToList();
        var paused = queue.Status == "paused";
        running.EmptyMessage.Text = paused ? "Resume the queue to start waiting jobs."
            : waitingJobs.Count == 0 ? "Agents add heavy commands by running them through the queue: agent-heavy run -- <command>"
            : "Waiting jobs start when the queue has room.";
        running.EmptyTitle.Text = paused ? "Queue paused" : "Nothing running";
        Sync(running, JobList.Running, runningJobs, enabled);
        // Past a few waiting jobs the rest fold away, so Finished and its failures stay in reach (the Mac's rule).
        Sync(waiting, JobList.Waiting, showsAllWaiting ? waitingJobs : waitingJobs.Take(WaitingPreview).ToList(), enabled, waitingJobs.Count);
        waiting.Fold.Visibility = waitingJobs.Count > WaitingPreview ? Visibility.Visible : Visibility.Collapsed;
        waiting.Fold.Content = showsAllWaiting ? Words.ShowFewer : Words.MoreWaiting(waitingJobs.Count - WaitingPreview);
        Sync(finished, JobList.Finished, snapshot.Jobs.Where(j => j.List == JobList.Finished).ToList(), enabled);
        ShowRequestedConfirmation(snapshot);
    }

    // Brings a section's rows to the wanted jobs in order, reusing each job's row view and moving only what moved.
    private void Sync(SectionView section, JobList list, List<Job> jobs, bool enabled, int? total = null)
    {
        section.Count.Text = (total ?? jobs.Count).ToString(CultureInfo.InvariantCulture);
        section.Empty.Visibility = jobs.Count == 0 ? Visibility.Visible : Visibility.Collapsed;
        section.Rows.Visibility = jobs.Count == 0 ? Visibility.Collapsed : Visibility.Visible;
        var wanted = jobs.Select(j => j.Id).ToHashSet();
        for (var i = section.Items.Count - 1; i >= 0; i--)
        {
            if (wanted.Contains(section.Items[i].Job.Id)) continue;
            rows.Remove((list, section.Items[i].Job.Id));
            section.Rows.Children.Remove(section.Items[i]);
            section.Items.RemoveAt(i);
        }
        for (var i = 0; i < jobs.Count; i++)
        {
            var job = jobs[i];
            if (!rows.TryGetValue((list, job.Id), out var row)) rows[(list, job.Id)] = row = new JobRowView(RequestChangeAsync);
            row.Update(job, enabled);
            var at = section.Items.IndexOf(row);
            if (at != i)
            {
                if (at >= 0)
                {
                    section.Items.RemoveAt(at);
                    section.Rows.Children.RemoveAt(at);
                }
                section.Items.Insert(i, row);
                section.Rows.Children.Insert(i, row);
            }
            row.SetPosition(i + 1, total ?? jobs.Count);
        }
    }

    // Go's reason a visible action is unavailable. A disabled button takes no focus and shows no tooltip, so the
    // reason is also its help text, and the row prints it where it can be read.
    internal static void ReasonFor(Button button, ActionState state)
    {
        var reason = !state.Enabled && state.Reason is { Length: > 0 } text ? text : null;
        AutomationProperties.SetHelpText(button, reason ?? "");
        ToolTipService.SetToolTip(button, reason);
    }

    private Task RequestChangeAsync(Job job, string name, ActionState state, bool destructive) =>
        ChangeAsync(QueueCommand.JobAction(name, job.Id), state, destructive, job);

    private async Task ChangeAsync(QueueCommand command, ActionState state, bool destructive = false, Job? job = null)
    {
        if (changing) return;
        var focus = CaptureFocus();
        if (state.Confirm is { } confirm && !await ConfirmAsync(confirm, destructive, job)) return;
        changing = true;
        ShowNotice(InfoBarSeverity.Informational, "Updating queue…");
        try
        {
            ShowNotice(InfoBarSeverity.Success, await monitor.Backend.ChangeAsync(command, CancellationToken.None));
        }
        catch (Exception error) when (error is ClientException or ContractException)
        {
            ShowNotice(InfoBarSeverity.Error, error.Message);
        }
        finally
        {
            changing = false;
        }
        await monitor.RefreshAsync();
        Apply();
        RestoreFocus(focus);
    }

    // The Mac's confirmation names the job it is about: its title, project and branch, and "Job #102 · Waiting".
    private ContentDialog Dialog(Confirm confirm, bool destructive, Job? job)
    {
        var content = Ui.Column(Ui.Space(2));
        if (job is not null)
        {
            content.Children.Add(Ui.Text(job.Title, "BodyStrongTextBlockStyle"));
            var where = string.Join(" / ", new[] { job.Project, job.Branch }.Where(t => t.Length > 0));
            if (where.Length > 0) content.Children.Add(Ui.Secondary(where, caption: false));
            content.Children.Add(Ui.Text($"Job #{job.Id} · {job.StatusWord}", tone: Ui.ToneStyle(job.Tone)));
        }
        content.Children.Add(Ui.Text(confirm.Body));
        var dialog = new ContentDialog
        {
            XamlRoot = XamlRoot,
            Title = confirm.Title,
            Content = content,
            PrimaryButtonText = confirm.Action,
            CloseButtonText = confirm.Decline,
            // A destructive button is never the default; Escape and Enter both keep the job.
            DefaultButton = ContentDialogButton.Close,
        };
        if (destructive)
        {
            dialog.PrimaryButtonStyle = Ui.Style("AqDestructiveButtonStyle");
            Ui.MakeDestructive(dialog);
        }
        return dialog;
    }

    private async Task<bool> ConfirmAsync(Confirm confirm, bool destructive, Job? job) =>
        await Dialog(confirm, destructive, job).ShowAsync() == ContentDialogResult.Primary;

    // The screenshots show the same confirmation the Mac's capture shows, over the recorded queue.
    private void ShowRequestedConfirmation(Snapshot snapshot)
    {
        if (confirmationToShow is null || confirmationShown || XamlRoot is null) return;
        foreach (var job in snapshot.Jobs)
        {
            var state = confirmationToShow switch { "next" => job.Actions.Next, "last" => job.Actions.Last, "start" => job.Actions.Start, _ => job.Actions.Cancel };
            if (state is { Visible: true, Confirm: { } confirm })
            {
                confirmationShown = true;
                _ = Dialog(confirm, confirmationToShow == "cancel", job).ShowAsync();
                return;
            }
        }
    }

    private void ShowNotice(InfoBarSeverity severity, string message)
    {
        notice.Severity = severity;
        notice.Message = message;
        Open(notice, true);
    }

    // A closed InfoBar still takes its layout space, so a closed one is collapsed.
    private static void Open(InfoBar bar, bool open)
    {
        bar.IsOpen = open;
        bar.Visibility = open ? Visibility.Visible : Visibility.Collapsed;
    }

#if TEST_HOOKS
    /// <summary>
    /// The launch check's proof that an update is in place: with one waiting job holding the keyboard, a status that
    /// changes another waiting job's text must leave every row view, and the focused control, the same instances.
    /// </summary>
    internal (bool Acquired, bool SameRows, bool FocusKept, bool Updated) ProveInPlaceUpdate()
    {
        var raw = monitor.LatestRaw ?? throw new InvalidOperationException("No status to edit.");
        var edit = System.Text.Json.Nodes.JsonNode.Parse(raw)!.AsObject();
        var jobs = edit["jobs"]!.AsArray();
        var focusJob = jobs.First(j => (string?)j!["list"] == "waiting")!;
        var changedJob = jobs.Last(j => (string?)j!["list"] == "waiting")!;
        var focusRow = rows[(JobList.Waiting, (int)focusJob["id"]!)];
        var changedRow = rows[(JobList.Waiting, (int)changedJob["id"]!)];
        var before = rows.Values.ToList();
        var acquired = focusRow.FocusFirstButton();
        var focused = FocusManager.GetFocusedElement(XamlRoot);
        var detailBefore = changedRow.DetailText;
        changedJob["waitDetail"] = (string?)changedJob["waitDetail"] + " (updated)";
        Apply(SnapshotParser.Parse(edit.ToJsonString(), "edited status"));
        var same = before.Count == rows.Count && before.All(rows.Values.Contains) && ReferenceEquals(rows[(JobList.Waiting, (int)changedJob["id"]!)], changedRow);
        var kept = ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), focused);
        var updated = changedRow.DetailText != detailBefore;
        Apply(monitor.Latest);
        return (acquired, same, kept, updated);
    }

    /// <summary>
    /// The launch check's proof that rows survive what "Run next" and the daemon do to a list: two waiting jobs
    /// swap places (the same two row views, reordered), one is promoted to Running (its row moves sections), and
    /// one is removed. The keyboard is on the acted-on row before the swap and before the promotion, and the
    /// restore step the real change path uses must put it back on that job. An exception from any step would end
    /// the app through <see cref="Fault"/>, so reaching the end is itself part of the proof.
    /// </summary>
    internal (bool Swapped, bool Promoted, bool Removed, bool Restored, string RowNames, bool FocusKeptOnSwap, bool FocusKeptOnPromote) ProveReorder()
    {
        var raw = monitor.LatestRaw ?? throw new InvalidOperationException("No status to edit.");
        var edit = System.Text.Json.Nodes.JsonNode.Parse(raw)!.AsObject();
        var jobs = edit["jobs"]!.AsArray();
        var waitingNodes = jobs.Where(j => (string?)j!["list"] == "waiting").ToList();
        var (firstId, secondId) = ((int)waitingNodes[0]!["id"]!, (int)waitingNodes[1]!["id"]!);
        var firstRow = rows[(JobList.Waiting, firstId)];
        var secondRow = rows[(JobList.Waiting, secondId)];
        static int[] Ids(SectionView section) => section.Items.Select(r => r.Job.Id).ToArray();
        static bool Consistent(SectionView section) => section.Rows.Children.Cast<UIElement>().SequenceEqual(section.Items);

        // 1. swap the two waiting jobs, with the keyboard on the first
        // The row that moves is the second one (the first stays put while the other is taken out and put back).
        var focusAcquired = secondRow.FocusFirstButton();
        var memory = CaptureFocus();
        var (a, b) = (waitingNodes[0]!, waitingNodes[1]!);
        var (positionA, positionB) = (a["queuePosition"]?.DeepClone(), b["queuePosition"]?.DeepClone());
        var (indexA, indexB) = (jobs.IndexOf(a), jobs.IndexOf(b));
        jobs.Remove(a);
        jobs.Remove(b);
        a["queuePosition"] = positionB;
        b["queuePosition"] = positionA;
        jobs.Insert(Math.Min(indexA, indexB), b);
        jobs.Insert(Math.Max(indexA, indexB), a);
        Apply(SnapshotParser.Parse(edit.ToJsonString(), "swapped status"));
        RestoreFocus(memory);
        var swapped = Ids(waiting).SequenceEqual([secondId, firstId]) && ReferenceEquals(rows[(JobList.Waiting, firstId)], firstRow)
            && ReferenceEquals(rows[(JobList.Waiting, secondId)], secondRow) && Consistent(waiting);
        var keptOnSwap = focusAcquired && memory is not null && FocusIsIn(secondRow);

        // 2. promote the job now first to Running, with the keyboard on it
        var promotedAcquired = secondRow.FocusFirstButton();
        memory = CaptureFocus();
        b["list"] = "running";
        b["state"] = "running";
        b["queuePosition"] = null;
        b["statusWord"] = "Running";
        b["tone"] = "positive";
        b["icon"] = "running";
        Apply(SnapshotParser.Parse(edit.ToJsonString(), "promoted status"));
        RestoreFocus(memory);
        var promoted = Ids(running).Contains(secondId) && Ids(waiting).SequenceEqual([firstId]) && Consistent(running) && Consistent(waiting);
        var keptOnPromote = promotedAcquired && memory is not null && rows.TryGetValue((JobList.Running, secondId), out var promotedRow) && FocusIsIn(promotedRow);

        // 3. remove the remaining waiting job
        jobs.Remove(a);
        Apply(SnapshotParser.Parse(edit.ToJsonString(), "removed status"));
        var removed = waiting.Items.Count == 0 && waiting.Rows.Children.Count == 0;

        Apply(monitor.Latest);
        var restored = RenderedRows == monitor.Latest!.Jobs.Count && Consistent(running) && Consistent(waiting) && Consistent(finished);
        var names = string.Join("|", rows.Values.Select(r => r.AccessibleName));
        return (swapped, promoted, removed, restored, names, keptOnSwap, keptOnPromote);
    }

    /// <summary>
    /// The launch check's proof of the real change path: Run next is sent through <see cref="ChangeAsync"/> against the
    /// recorded backend, with the keyboard on that button. It must answer with the backend's sentence and leave the keyboard
    /// in the job's row; deleting the restore step from <c>ChangeAsync</c> fails this.
    /// </summary>
    internal async Task<(bool Acquired, bool NoticeShown, bool FocusKept)> ProveChangeAsync()
    {
        var job = monitor.Latest!.Jobs.First(j => j.List == JobList.Waiting && j.Actions.Next.Visible);
        var row = rows[(JobList.Waiting, job.Id)];
        var acquired = row.FocusFirstButton();
        notice.IsOpen = false;
        await ChangeAsync(QueueCommand.JobAction("next", job.Id), job.Actions.Next, false, job);
        // The recorded backend applied Run next: the job's row moved to the front, lost its Run next button, and the
        // keyboard followed it there through the restore step of ChangeAsync.
        var moved = waiting.Items.Count > 0 && waiting.Items[0].Job.Id == job.Id && ReferenceEquals(waiting.Items[0], row);
        var message = notice.IsOpen && notice.Message.StartsWith("Job #", StringComparison.Ordinal);
        var kept = FocusIsIn(row);
        // Put the recorded queue back, by the same path, so the captures that follow show the fixture's own order.
        var passed = monitor.Latest!.Jobs.First(j => j.List == JobList.Waiting && j.Id != job.Id && j.Actions.Next.Visible);
        await ChangeAsync(QueueCommand.JobAction("next", passed.Id), passed.Actions.Next, false, passed);
        var restored = waiting.Items.Count > 0 && waiting.Items[0].Job.Id == passed.Id;
        return (acquired, message && moved && restored, kept);
    }

    /// <summary>Hides the window as closing it does, and says whether the elapsed timer stopped; then shows it and says whether it ran again.</summary>
    internal (bool StoppedWhenHidden, bool RunningWhenShown) ProveHiddenTimer(Action hide, Action show)
    {
        var shown = elapsed.IsEnabled;
        hide();
        var stopped = !elapsed.IsEnabled;
        show();
        return (shown && stopped, elapsed.IsEnabled);
    }

    private int elapsedTicks, elapsedPhase, elapsedProofStartTicks;
    private string elapsedBefore = "";
    private Func<DateTimeOffset> elapsedClock = () => DateTimeOffset.Now;
    private bool elapsedTicked, elapsedRestored;

    /// <summary>
    /// Starts the proof that a running job's elapsed time moves by the page's own timer: the clock jumps five
    /// seconds and the next real tick of the one-second timer must change the text. The following tick, after the
    /// clock is put back, must change it back. <see cref="ElapsedProofResult"/> is empty until both have happened.
    /// </summary>
    internal bool StartElapsedProof()
    {
        var row = rows.First(r => r.Key.List == JobList.Running).Value;
        elapsedBefore = row.DetailText;
        elapsedClock = Clock.Now;
        Clock.Now = () => elapsedClock().AddSeconds(5);
        elapsedProofStartTicks = elapsedTicks;
        elapsedPhase = 1;
        return true;
    }

    private void AdvanceElapsedProof()
    {
        if (elapsedPhase is 0 or 3) return;
        var text = rows.First(r => r.Key.List == JobList.Running).Value.DetailText;
        if (elapsedPhase == 1)
        {
            elapsedTicked = text != elapsedBefore;
            Clock.Now = elapsedClock;
            elapsedPhase = 2;
        }
        else
        {
            elapsedRestored = text == elapsedBefore;
            elapsedPhase = 3;
        }
    }

    internal (bool Ticked, bool Restored, int Timer)? ElapsedProofResult() =>
        elapsedPhase == 3 ? (elapsedTicked, elapsedRestored, elapsedTicks - elapsedProofStartTicks) : null;
#endif

    private sealed class SectionView
    {
        public SectionView(string title, string subtitle, string emptyTitle, string emptyMessage)
        {
            Root = Ui.Column(Ui.Space(2));
            var header = new Grid { ColumnSpacing = Ui.Space(2), Margin = new Thickness(0, Ui.Space(3), 0, 0) };
            header.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
            header.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
            header.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
            var heading = Ui.Text(title, "BodyStrongTextBlockStyle");
            AutomationProperties.SetHeadingLevel(heading, Microsoft.UI.Xaml.Automation.Peers.AutomationHeadingLevel.Level2);
            header.Children.Add(heading);
            var sub = Ui.Secondary(subtitle);
            Grid.SetColumn(sub, 1);
            header.Children.Add(sub);
            Count = Ui.Secondary("0");
            Grid.SetColumn(Count, 2);
            header.Children.Add(Count);
            Root.Children.Add(header);

            EmptyTitle = Ui.Text(emptyTitle, "BodyStrongTextBlockStyle");
            EmptyMessage = Ui.Secondary(emptyMessage, caption: false);
            Empty = Ui.Column(Ui.Space(1));
            Empty.Children.Add(EmptyTitle);
            Empty.Children.Add(EmptyMessage);
            Root.Children.Add(Empty);

            Rows = new JobListPanel { Orientation = Orientation.Vertical, Spacing = Ui.Space(2) };
            AutomationProperties.SetName(Rows, title + " jobs");
            Root.Children.Add(Rows);

            Fold = new HyperlinkButton { Visibility = Visibility.Collapsed };
            Root.Children.Add(Fold);
        }

        public StackPanel Root { get; }
        public TextBlock Count { get; }
        public TextBlock EmptyTitle { get; }
        public TextBlock EmptyMessage { get; }
        public StackPanel Empty { get; }
        public JobListPanel Rows { get; }
        public HyperlinkButton Fold { get; }
        public List<JobRowView> Items { get; } = [];
    }
}
