using System.Globalization;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Automation.Provider;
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
/// from each row's set position and size. A row opens the job's detail in a
/// column beside the page (a click, Enter on the row, Space on a row that cannot be picked, or "Show details" in its menu); its actions are
/// trailing buttons and a context menu, as ADR 0008 requires, with the Mac's labels. Above the lists are the queue's
/// controls (the parallel limit, the scheduling mode and Drain) and below them the last change, as on the Mac.
/// </summary>
internal sealed partial class QueuePage : UserControl
{
    private const int WaitingPreview = 5;
    // The Mac's inspector column, and the page width below which the detail replaces the page, as the spec's narrow rule says.
    private const double InspectorWidth = 380, NarrowBelow = 860;
    private static readonly AppDestination Destination = AppDestination.All[0];

    private readonly QueueMonitor monitor;
    private readonly string? confirmationToShow;
    // The status, the controls and the meters stay in sight (the head) while the lists (the body) scroll, as on the Mac.
    private readonly StackPanel head = Ui.Column(Ui.Space(3)), body = Ui.Column(Ui.Space(3));
    private readonly ScrollViewer lists;
    // A failed change. Its result sentence goes to the footer instead, as on the Mac (see footerNotice).
    private static readonly (string Part, string Name)[] NoticeParts = [("CloseButton", NoticeWords.DismissNotice)];
    private readonly InfoBar notice = Ui.NameParts(new InfoBar { Severity = InfoBarSeverity.Error, IsClosable = true, IsOpen = false, Visibility = Visibility.Collapsed }, NoticeParts);
    // What a change answered: the footer's line takes its place for five seconds and the list never changes height (the Mac's QueueFooter).
    // The timer runs only while the page is on screen, as the Mac's task belongs to the footer view.
    private readonly DispatcherTimer noticeTimer = new() { Interval = NoticeWords.Lifetime };
    private string? footerNotice;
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
    private readonly Action<string> openLearning;
    private readonly Action openSystem;
    private readonly HostMetersView hostMeters = new();
    private readonly HyperlinkButton notes = new() { Visibility = Visibility.Collapsed, Padding = new Thickness(Ui.Space(1), 0, Ui.Space(1), 0), MinHeight = 0 };
    private readonly TextBlock notesText = new() { TextWrapping = TextWrapping.NoWrap, Style = Ui.ToneStyle(Tone.Caution, strong: true) };
    private readonly int? jobToShow;
    private bool jobShown;
    private readonly JobDetailView inspector;
    private readonly Border inspectorHost;
    private readonly Grid pane, layout;
    private double narrowBelow = NarrowBelow;
    private readonly ComboBox limitBox = Ui.Named(new ComboBox { Header = null, MinWidth = 96 }, SchedulingWords.PickerLimitName), modeBox = Ui.Named(new ComboBox { MinWidth = 128 }, SchedulingWords.PickerMode);
    private readonly TextBlock limitLabel = Ui.Secondary(SchedulingWords.PickerLimit), modeLabel = Ui.Secondary(SchedulingWords.PickerMode), controlsNote = Ui.Secondary("");
    // Go's advice about the limit, in the caution tone with its reason as help, while it is about the limit the queue has now (the Mac's hint beside the picker).
    private readonly TextBlock adviceHint = Ui.Text("", tone: Ui.ToneCaptionStyle(Tone.Caution));
    private Advice? advice;
    private string limitHelpText = "";
    private readonly DropDownButton drainButton = new() { Content = "Drain" };
    private readonly StackPanel drainPanel = Ui.Column(Ui.Space(1));
    private readonly StackPanel controls = Ui.Row(Ui.Space(3));
    private readonly TextBlock legacyNote = Ui.Secondary("The shared job slot has no valid owner record, so jobs cannot start. Inspect it before clearing anything.", caption: false);
    private readonly StatusFooter footer = new();
    private string limitKey = "", modeKey = "", drainKey = "";
    private int? pendingLimit;
    private string? pendingMode;
    private bool updatingControls;
    private ActionState? limitState, modeState, drainState;
    private int? detailId;
    private readonly SectionView running, waiting, finished;
    // The waiting jobs picked to move together. The bar sits below the scrolling lists, so the first pick shifts no row under the pointer (the Mac's).
    private readonly QueueSelection selection = new();
    private readonly TextBlock selectionCount = Ui.Text("");
    private readonly Button clearSelection, moveToTop, moveToEnd;
    private readonly Border selectionBar;
    // The jobs the bar was last about: where the keyboard goes when the bar leaves with it.
    private int[] barJobs = [];
    private bool pickAtStart;
    private readonly Dictionary<(JobList List, int Id), JobRowView> rows = [];
    private ActionState? resumeState, undrainState;
    private Tone shownTone;
    private readonly DispatcherTimer elapsed = new() { Interval = TimeSpan.FromSeconds(1) };
    private bool confirmationShown, changing, showsAllWaiting, listening, toneShown;

    public QueuePage(QueueMonitor monitor, string? confirmationToShow, int? jobToShow, Action<string> openLearning, Action openSystem, bool pickWaiting = false)
    {
        pickAtStart = pickWaiting;
        this.jobToShow = jobToShow;
        this.monitor = monitor;
        this.confirmationToShow = confirmationToShow;
        this.openLearning = openLearning;
        this.openSystem = openSystem;
        inspector = new JobDetailView(monitor.Backend, openLearning, CloseDetails, RequestDesktop);
        running = new SectionView(RowWords.Running.Title, RowWords.Running.Subtitle, RowWords.Idle.Title, "", snippet: RowWords.Snippet);
        waiting = new SectionView(RowWords.Waiting.Title, RowWords.Waiting.Subtitle, RowWords.NoWaiting.Title, RowWords.NoWaiting.Body);
        finished = new SectionView(RowWords.Finished.Title, RowWords.Finished.Subtitle, RowWords.NoFinished.Title, RowWords.NoFinished.Body);
        resume = Ui.Named(new Button { Content = "Resume queue", Style = Ui.Style("AccentButtonStyle"), Visibility = Visibility.Collapsed }, "Resume queue");
        resume.Click += (_, _) => Fault.Run(async () =>
        {
            // The button stays on while its change runs: a second press changes nothing, the word included.
            if (changing || resume.Content is "Resuming…") return;
            resume.Content = "Resuming…";
            try
            {
                await ChangeAsync(QueueCommand.Resume, resumeState!);
            }
            finally
            {
                resume.Content = "Resume queue";
            }
        });
        stopDraining = Ui.Named(new Button { Content = "Stop draining" }, "Stop draining");
        stopDraining.Click += (_, _) => Fault.Run(() => ChangeAsync(QueueCommand.UndrainKeepPaused, undrainState!));
        drainBar.ActionButton = stopDraining;
        waiting.Fold.Click += (_, _) => ToggleFold();
        selectionCount.VerticalAlignment = VerticalAlignment.Center;
        clearSelection = Ui.Named(new Button { Content = SelectionWords.Clear }, SelectionWords.Clear);
        clearSelection.Click += (_, _) => ClearSelection();
        moveToTop = MoveButton("\uE74A", SelectionWords.MoveToTop, toFront: true);
        moveToEnd = MoveButton("\uE74B", SelectionWords.MoveToEnd, toFront: false);
        var barLine = new FlowPanel { Spacing = Ui.Space(2) };
        foreach (UIElement item in new UIElement[] { selectionCount, clearSelection, moveToTop, moveToEnd }) barLine.Children.Add(item);
        selectionBar = new Border { Child = barLine, Padding = new Thickness(Ui.Space(5), Ui.Space(2), Ui.Space(5), Ui.Space(2)), Style = Ui.Style("AqRowCardSelectedStyle"), Visibility = Visibility.Collapsed };

        running.CopySnippet.Click += (_, _) => RequestDesktop("copy the command", d => d.Copy(running.SnippetText));
        refresh = Ui.Refresh("Refresh the queue", async () =>
        {
            // The advice is read when the page opens and on Refresh, not with each poll.
            var reading = ReadAdviceAsync();
            await monitor.RefreshAsync();
            await reading;
        });
        // A closed bar gives its space back, and the user's own Close leaves the keyboard on Refresh, not wherever WinUI would put it.
        notice.Closed += (bar, args) =>
        {
            notice.Visibility = Visibility.Collapsed;
            if (args.Reason == InfoBarCloseReason.CloseButton) _ = refresh.Focus(FocusState.Programmatic);
        };
        noticeTimer.Tick += (_, _) =>
        {
            noticeTimer.Stop();
            footerNotice = null;
            ShowFooter();
#if TEST_HOOKS
            NoticeCleared?.Invoke();
#endif
        };
        BuildControls();
        connecting.Children.Add(connectingTitle);
        connecting.Children.Add(Ui.Secondary("Use Refresh to reconnect to agent-heavy.", caption: false));
        summary.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        summary.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var line = new FlowPanel { Spacing = Ui.Space(2) };
        line.Children.Add(statusWord);
        line.Children.Add(activeText);
        // The scheduler's notes beside the status: one button that opens System, where they are explained (the Mac's status pill).
        var notesContent = Ui.Row(Ui.Space(1));
        notesContent.Children.Add(notesText);
        notesContent.Children.Add(new TextBlock { Text = "\uE76C", FontFamily = Ui.Symbols, FontSize = 10, VerticalAlignment = VerticalAlignment.Center, Style = Ui.ToneStyle(Tone.Caution, strong: true) });
        notes.Content = notesContent;
        notes.Click += (_, _) => this.openSystem();
        line.Children.Add(notes);
        summary.Children.Add(line);
        Grid.SetColumn(resume, 1);
        summary.Children.Add(resume);

        head.Padding = new Thickness(Ui.Space(5), Ui.Space(5), Ui.Space(5), Ui.Space(2));
        foreach (UIElement item in new UIElement[] { PageScaffold.Header(Destination, refresh), summary, controls, controlsNote, hostMeters, resumeReason })
            head.Children.Add(item);
        body.Padding = new Thickness(Ui.Space(5), Ui.Space(2), Ui.Space(5), Ui.Space(5));
        foreach (UIElement item in new UIElement[] { notice, errorBar, connecting, pausedBar, drainBar, legacyNote, running.Root, waiting.Root, finished.Root })
            body.Children.Add(item);
        lists = new ScrollViewer { Content = body, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };

        // The page, its footer and the inspector: the job's detail sits in a column beside the whole page, as on the Mac.
        pane = new Grid();
        pane.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        pane.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        pane.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        pane.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        pane.Children.Add(head);
        Grid.SetRow(lists, 1);
        pane.Children.Add(lists);
        Grid.SetRow(selectionBar, 2);
        pane.Children.Add(selectionBar);
        Grid.SetRow(footer, 3);
        pane.Children.Add(footer);
        inspectorHost = new Border
        {
            Child = inspector,
            Width = InspectorWidth,
            Visibility = Visibility.Collapsed,
            Style = Ui.Style("AqInspectorStyle"),
        };
        layout = new Grid();
        layout.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        layout.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        layout.Children.Add(pane);
        Grid.SetColumn(inspectorHost, 1);
        layout.Children.Add(inspectorHost);
        Content = layout;
        SizeChanged += (_, _) =>
        {
            Arrange();
            PlaceHead();
        };
        head.SizeChanged += (_, _) => PlaceHead();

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
            Fault.Run(ReadAdviceAsync);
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
    public int TrimmedRowTexts => rows.Values.Sum(row => row.TrimmedTexts);
    public int RenderedRows => running.Items.Count + waiting.Items.Count + finished.Items.Count;
    public bool ElapsedTimerRunning => elapsed.IsEnabled;
    /// <summary>False while a job's detail was asked for at launch and its output has not been read yet; the launch check captures after it.</summary>
    public bool DetailReady => jobToShow is null || (detailId == jobToShow && inspector.OutputText.Length > 0 && inspector.OutputText != JobDetailText.LoadingOutput);

    public bool ShowsError => monitor.Error is not null || notice.IsOpen;

    private sealed record FocusMemory(int Id, int[] Neighbours, bool OnRow);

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
        var onRow = ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), row);
        var items = new[] { running, waiting, finished }.First(section => section.Items.Contains(row)).Items;
        var at = items.IndexOf(row);
        var near = new List<int>();
        if (at + 1 < items.Count) near.Add(items[at + 1].Job.Id);
        if (at > 0) near.Add(items[at - 1].Job.Id);
        return new FocusMemory(row.Job.Id, [.. near], onRow);
    }

    // After a change the acted-on job's row may have moved, been replaced in another section or gone. When the keyboard is
    // still in that job's row, or has fallen to the window, it goes to the job's row wherever it is, else to a neighbour,
    // else to the page's first control, so it never stays lost. When the operator has moved on to something else it is left
    // alone.
    // Right after a confirmation closes, accepted or declined, the operator cannot have moved on (the dialog was modal), so WinUI's own
    // fallback is not read as that.
    private bool RestoreFocus(FocusMemory? memory, bool afterModal = false)
    {
        if (memory is null || XamlRoot is null) return false;
        var current = FocusManager.GetFocusedElement(XamlRoot) as DependencyObject;
        var inRow = RowContaining(current);
        var movedOn = !afterModal && current is not null && IsInsidePage(current) && inRow?.Job.Id != memory.Id;
        if (movedOn) return false;
        // Already on the job's row (the page put it back as the rows moved): there is nothing to restore.
        if (inRow is not null && inRow.Job.Id == memory.Id) return true;
        foreach (var id in new[] { memory.Id }.Concat(memory.Neighbours))
        {
            foreach (var candidate in rows.Values.Where(r => r.Job.Id == id))
            {
                // A row that held the keyboard itself, or its neighbour when it is gone, gets it as a row; a button's focus goes to a button.
                if (memory.OnRow ? candidate.Focus(FocusState.Programmatic) : candidate.FocusFirstButton() || candidate.Focus(FocusState.Programmatic)) return true;
            }
        }
        return refresh.Focus(FocusState.Programmatic);
    }

    private bool IsInsidePage(DependencyObject element)
    {
        for (var node = element; node is not null; node = VisualTreeHelper.GetParent(node))
        {
            if (ReferenceEquals(node, head) || ReferenceEquals(node, body) || ReferenceEquals(node, selectionBar)) return true;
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
        // A sentence expires while it is seen: it starts its five seconds again when the page or the window comes back.
        if (footerNotice is not null && listening && monitor.WindowVisible) { if (!noticeTimer.IsEnabled) noticeTimer.Start(); }
        else noticeTimer.Stop();
    }

    /// <summary>The fold's toggle, as its click takes it.</summary>
    internal void ToggleFold()
    {
        showsAllWaiting = !showsAllWaiting;
        // What is on screen is drawn again, which is the monitor's last answer except while a proof shows its own.
        if (shown is not null) Apply(shown);
        else Apply();
    }

    private Snapshot? shown;

    private void Apply()
    {
        try
        {
            Apply(monitor.Latest);
        }
        catch (ContractException error)
        {
            ShowError(error.Message);
        }
    }

    // The row and part that hold the keyboard when an update starts, read once before anything on the page changes: hiding a section
    // (the last running job leaving Running) already makes WinUI move the keyboard, so reading it later sees where WinUI put it.
    private (JobRowView Row, string Part)? held;

    private void Apply(Snapshot? snapshot)
    {
        var focused = XamlRoot is null ? null : FocusManager.GetFocusedElement(XamlRoot);
        held = RowContaining(focused as DependencyObject) is { } holder ? (holder, holder.FocusedPart(focused))
            // The keyboard is in a popup (the row's open menu): that row is the one holding it.
            : rows.Values.FirstOrDefault(r => r.MenuIsOpen) is { } withMenu ? (withMenu, "row") : null;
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
            ReasonFor(resume, r, ResumeHelp);
        }
        // Go's reason the visible Resume is unavailable, printed where it can be read (a disabled button shows no tooltip).
        resumeReason.Text = resumeState is { Visible: true, Enabled: false, Reason: { Length: > 0 } why } ? why : "";
        resumeReason.Visibility = resumeReason.Text.Length > 0 ? Visibility.Visible : Visibility.Collapsed;
        Open(pausedBar, queue.PausedText is { Length: > 0 });
        pausedBar.Message = queue.PausedText ?? "";
        undrainState = queue.Actions?.Undrain;
        // The drain notice shows whenever Go offers Stop draining: the end time and what draining does, or the problem
        // with the drain file and Remove drain (the Mac's banner).
        var draining = undrainState is { Visible: true };
        Open(drainBar, draining || queue.DrainError is { Length: > 0 });
        drainBar.Severity = queue.DrainError is null ? InfoBarSeverity.Informational : InfoBarSeverity.Warning;
        drainBar.Message = Words.DrainBanner(queue, Clock.Now(), CultureInfo.CurrentCulture)
            + (undrainState is { Visible: true, Enabled: false, Reason: { Length: > 0 } stop } ? "\n" + stop : "");
        stopDraining.Visibility = draining ? Visibility.Visible : Visibility.Collapsed;
        stopDraining.Content = queue.DrainError is null ? "Stop draining" : "Remove drain";
        AutomationProperties.SetName(stopDraining, queue.DrainError is null ? "Stop draining" : "Remove drain file");
        if (undrainState is { Visible: true } u)
        {
            stopDraining.IsEnabled = enabled && u.Enabled;
            ReasonFor(stopDraining, u, StopDrainingHelp);
        }
        legacyNote.Visibility = queue.LegacyOccupied ? Visibility.Visible : Visibility.Collapsed;
        ApplyControls(snapshot, enabled);
        ApplyNotes(snapshot.Scheduler, enabled);
        hostMeters.Show(snapshot.Scheduler, CultureInfo.CurrentCulture);

        shown = snapshot;
        selection.Sync(snapshot.Jobs);
        if (pickAtStart)
        {
            pickAtStart = false;
            foreach (var job in snapshot.Jobs) selection.Toggle(job.Id);
        }
        currentIds = [.. snapshot.Jobs.Select(j => j.Id)];
        var runningJobs = snapshot.Jobs.Where(j => j.List == JobList.Running).ToList();
        var waitingJobs = snapshot.Jobs.Where(j => j.List == JobList.Waiting).ToList();
        // Go decides: the queue is paused when it lets the operator resume it (the Mac's isPaused is the resume action's allowance).
        var paused = queue.Actions?.Resume is { Enabled: true };
        running.EmptyMessage.Text = (paused ? RowWords.Paused : waitingJobs.Count == 0 ? RowWords.Idle : RowWords.WaitingOnly).Body;
        // The snippet and its Copy button hide only after the keyboard has left them (below), so hiding never moves it.
        var snippet = !paused && waitingJobs.Count == 0;
        var copyHeld = ReferenceEquals(focused, running.CopySnippet);
        if (snippet) running.SnippetRow.Visibility = Visibility.Visible;
        running.EmptyTitle.Text = (paused ? RowWords.Paused : RowWords.Idle).Title;
        try
        {
            Sync(running, JobList.Running, runningJobs, enabled);
            // Past a few waiting jobs the rest fold away, so Finished and its failures stay in reach (the Mac's rule).
            Sync(waiting, JobList.Waiting, showsAllWaiting ? waitingJobs : waitingJobs.Take(WaitingPreview).ToList(), enabled, waitingJobs.Count);
            waiting.Fold.Visibility = waitingJobs.Count > WaitingPreview ? Visibility.Visible : Visibility.Collapsed;
            waiting.Fold.Content = showsAllWaiting ? Words.ShowFewer : Words.MoreWaiting(waitingJobs.Count - WaitingPreview);
            Sync(finished, JobList.Finished, snapshot.Jobs.Where(j => j.List == JobList.Finished).ToList(), enabled);
            // Every list that will have rows is shown before the keyboard moves into it (showing never moves the keyboard; WinUI will not
            // focus an element under a collapsed parent), and a list that emptied is hidden only after, so hiding never moves it either.
            foreach (var section in new[] { running, waiting, finished })
            {
                if (section.Items.Count > 0) section.Rows.Visibility = Visibility.Visible;
            }
            // Copy in the empty state loses its place when the first job arrives (or the paused or waiting message replaces the
            // snippet): the keyboard goes to the first job in Running or Waiting, else Refresh, before Copy is hidden.
            if (copyHeld && (!snippet || running.Items.Count > 0))
            {
                var firstJob = running.Items.FirstOrDefault() ?? waiting.Items.FirstOrDefault();
                if (firstJob is null || !firstJob.FocusPart("row")) _ = refresh.Focus(FocusState.Programmatic);
            }
            foreach (var section in new[] { running, waiting, finished })
            {
                if (section.Items.Count > 0) section.Empty.Visibility = Visibility.Collapsed;
            }
        }
        finally
        {
            // Whatever happened above, a pending hand-off is completed and its old row released, never left holding the keyboard.
            CompleteHandoff();
            if (!snippet) running.SnippetRow.Visibility = Visibility.Collapsed;
            foreach (var section in new[] { running, waiting, finished })
            {
                section.Empty.Visibility = section.Items.Count == 0 ? Visibility.Visible : Visibility.Collapsed;
                section.Rows.Visibility = section.Items.Count == 0 ? Visibility.Collapsed : Visibility.Visible;
            }
        }
        // An open detail follows its job through the lists and keeps the last facts when the job is no longer reported.
        if (detailId is { } open)
        {
            inspector.Show(snapshot.Jobs.FirstOrDefault(j => j.Id == open) ?? inspector.Job, reloadOutput: false);
            foreach (var row in rows.Values) row.SetSelected(row.Job.Id == open);
        }
        ShowSelection();
        ShowFooter();
        ShowRequestedConfirmation(snapshot);
        ShowRequestedDetail(snapshot);
    }

    // The next row that stays, else the one before it, else the page's Refresh: the keyboard goes there as a row, as it was on one.
    private void HandOffKeyboard(SectionView section, int removing, HashSet<int> staying)
    {
        var neighbour = section.Items.Skip(removing + 1).FirstOrDefault(r => staying.Contains(r.Job.Id))
            ?? section.Items.Take(removing).LastOrDefault(r => staying.Contains(r.Job.Id));
        if (neighbour is null || !neighbour.Focus(FocusState.Programmatic)) _ = refresh.Focus(FocusState.Programmatic);
    }

    private HashSet<int> currentIds = [];

    private sealed record Handoff(SectionView Section, JobList List, JobRowView Row, string Part);

    private Handoff? handoff;

#if TEST_HOOKS
    /// <summary>What the last move of the keyboard between lists did, for the launch check's report.</summary>
    private string handoffReport = "no move";
#endif

    // The keyboard of a job that moved goes straight from its old row to the same button of its new row (else the row itself), or to
    // the fold's toggle when it was folded away; it passes through nothing else, so a screen reader announces only the destination.
    // The old row is detached afterwards.
    private void CompleteHandoff()
    {
        if (handoff is not { } move) return;
        handoff = null;
        // A menu open on the old row closes first, so its popup does not hold the keyboard the new row is about to take.
        if (move.Row.MenuIsOpen) move.Row.HideMenu();
        var target = rows.Values.FirstOrDefault(r => r.Job.Id == move.Row.Job.Id && !ReferenceEquals(r, move.Row));
        // The first place that takes the keyboard wins: the same part of the new row, the fold's toggle for a folded job, then Refresh.
        var placed = target is not null ? target.FocusPart(move.Part)
            : waiting.Fold.Visibility == Visibility.Visible && waiting.Fold.Focus(FocusState.Programmatic);
        if (!placed) placed = refresh.Focus(FocusState.Programmatic);
#if TEST_HOOKS
        handoffReport = $"was on {move.Part} of job {move.Row.Job.Id}; new row {(target is null ? "none (folded)" : "exists")}; now on {DescribeFocus(FocusManager.GetFocusedElement(XamlRoot))}";
#endif
        // Only the entry that is still this row: a job that moved back into this list meanwhile has a new row under the same key.
        if (rows.TryGetValue((move.List, move.Row.Job.Id), out var tracked) && ReferenceEquals(tracked, move.Row)) rows.Remove((move.List, move.Row.Job.Id));
        move.Section.Rows.Children.Remove(move.Row);
        move.Section.Items.Remove(move.Row);
    }

    // Brings a section's rows to the wanted jobs in order, reusing each job's row view and moving only what moved.
    private void Sync(SectionView section, JobList list, List<Job> jobs, bool enabled, int? total = null)
    {
        section.Count.Text = (total ?? jobs.Count).ToString(CultureInfo.InvariantCulture);
        var wanted = jobs.Select(j => j.Id).ToHashSet();
        for (var i = section.Items.Count - 1; i >= 0; i--)
        {
            if (wanted.Contains(section.Items[i].Job.Id)) continue;
            // A row that holds the keyboard never leaves with it, so WinUI never picks a new place for it. A job gone from the queue hands
            // it to a neighbour; one that moved to another list or was folded away keeps its row until the destination exists.
            var leaving = section.Items[i];
            if (held is { } keeping && ReferenceEquals(keeping.Row, leaving))
            {
                // An open menu closes first, whichever way the row leaves, so its popup neither holds the keyboard nor acts on a job that is gone.
                if (leaving.MenuIsOpen) leaving.HideMenu();
                if (!currentIds.Contains(leaving.Job.Id)) HandOffKeyboard(section, i, wanted);
                else
                {
                    // Moved to another list or folded away: its row stays, holding the keyboard, until the destination is built; then
                    // the keyboard goes straight to it and only then does this row go (CompleteHandoff).
                    handoff = new Handoff(section, list, leaving, keeping.Part);
                    continue;
                }
            }
            rows.Remove((list, section.Items[i].Job.Id));
            section.Rows.Children.Remove(section.Items[i]);
            section.Items.RemoveAt(i);
        }
        for (var i = 0; i < jobs.Count; i++)
        {
            var job = jobs[i];
            if (!rows.TryGetValue((list, job.Id), out var row)) rows[(list, job.Id)] = row = new JobRowView(new RowCommands(RequestChangeAsync, ShowDetails, OpenLog, chosen => openLearning(chosen.Resources?.Learning?.Id ?? ""), Pick, chosen => selection.Anchor(chosen.Id)));
            row.Update(job, enabled);
            var at = section.Items.IndexOf(row);
            if (at != i)
            {
                if (at >= 0)
                {
                    // Moved within its list without being detached, so the keyboard stays on it.
                    section.Rows.Children.Move((uint)at, (uint)i);
                    section.Items.RemoveAt(at);
                    section.Items.Insert(i, row);
                }
                else
                {
                    section.Items.Insert(i, row);
                    section.Rows.Children.Insert(i, row);
                }
            }
            row.SetPosition(i + 1, total ?? jobs.Count);
        }
    }

    private Button MoveButton(string glyph, string label, bool toFront)
    {
        var content = Ui.Row(Ui.Space(1));
        content.Children.Add(new FontIcon { Glyph = glyph, FontSize = 14 });
        content.Children.Add(new TextBlock { Text = label });
        var button = Ui.Named(new Button { Content = content }, label);
        button.Click += (_, _) => Fault.Run(() => MoveSelectionAsync(toFront));
        return button;
    }

    // Space or a modified click on a row, or its checkbox. False for a row that cannot be picked, which then does what it always did.
    private bool Pick(Job job, Windows.System.VirtualKeyModifiers keys)
    {
        if (!selection.CanPick(job.Id)) return false;
        if (keys.HasFlag(Windows.System.VirtualKeyModifiers.Shift)) selection.ExtendTo(job.Id, [.. waiting.Items.Select(r => r.Job.Id)], keys.HasFlag(Windows.System.VirtualKeyModifiers.Control));
        else selection.Toggle(job.Id);
        ShowSelection();
        SaySelection();
        return true;
    }

    private void ClearSelection()
    {
        selection.Clear();
        ShowSelection();
        SaySelection();
    }

    // A pick changes a row, its checkbox and the bar, none of which need have the screen reader's attention: the person's own picks are said.
    private void SaySelection() => Announce.Say(footer, selection.Selected.Count is var count and > 0 ? SelectionWords.Count(count) : SelectionWords.Cleared, refusal: false);

    // The rows' checkboxes and the bar, from the selection model.
    private void ShowSelection()
    {
        foreach (var row in waiting.Items) row.SetPicked(selection.CanPick(row.Job.Id), selection.IsPicked(row.Job.Id));
        var chosen = selection.Selected;
        var focused = XamlRoot is null ? null : FocusManager.GetFocusedElement(XamlRoot);
        if (chosen.Count == 0)
        {
            if (selectionBar.Visibility == Visibility.Collapsed) return;
            // The bar never takes the keyboard with it: it goes to a job it was about, else Refresh.
            if (ReferenceEquals(focused, clearSelection) || ReferenceEquals(focused, moveToTop) || ReferenceEquals(focused, moveToEnd))
            {
                // A moved job that folded away leaves the fold's toggle, as a single job does; the page header, which would scroll the page away, is the last resort.
                var back = barJobs.Select(id => rows.Values.FirstOrDefault(r => r.Job.Id == id)).FirstOrDefault(r => r is not null);
                var placed = back?.Focus(FocusState.Programmatic) == true
                    || waiting.Fold.Visibility == Visibility.Visible && waiting.Fold.Focus(FocusState.Programmatic)
                    || rows.Values.FirstOrDefault()?.Focus(FocusState.Programmatic) == true;
                if (!placed) _ = refresh.Focus(FocusState.Programmatic);
            }
            selectionBar.Visibility = Visibility.Collapsed;
            return;
        }
        barJobs = [.. chosen.Select(j => j.Id)];
        selectionCount.Text = SelectionWords.Count(chosen.Count);
        selectionBar.Visibility = Visibility.Visible;
        foreach (var (button, toFront, help) in new[] { (moveToTop, true, SelectionWords.TopHelp), (moveToEnd, false, SelectionWords.EndHelp) })
        {
            var refusal = selection.Refusal(toFront);
            var can = monitor.Error is null && refusal is null;
            _ = FocusHandoff.Hand(focused, button, can, () => clearSelection);
            button.IsEnabled = can;
            if (refusal is null)
            {
                AutomationProperties.SetHelpText(button, help);
                ToolTipService.SetToolTip(button, help);
            }
            else ReasonFor(button, refusal);
        }
    }

    // One command for the whole selection: Go moves all of it or none, words the answer, and a refused move keeps the selection.
    private async Task MoveSelectionAsync(bool toFront)
    {
        int[] ids = [.. selection.Selected.Select(j => j.Id)];
        if (ids.Length == 0 || selection.Refusal(toFront) is not null || monitor.Error is not null) return;
        if (!await ChangeAsync(QueueCommand.Move(toFront, ids), null)) return;
        selection.Remove(ids);
        ShowSelection();
    }

    // The queue's controls as the Mac lays them out: the parallel limit and the scheduling mode as menus that apply on selection,
    // and Drain with its durations. Every choice, label and refusal is Go's; the help text is the Mac's.
    private void BuildControls()
    {
        AutomationProperties.SetLabeledBy(limitBox, limitLabel);
        limitBox.SelectionChanged += (_, _) =>
        {
            if (updatingControls || limitBox.SelectedItem is not ComboBoxItem { Tag: int value } || limitState is null) return;
            pendingLimit = value;
            Fault.Run(() => ChangeAsync(QueueCommand.Limit(value), limitState));
        };
        modeBox.SelectionChanged += (_, _) =>
        {
            if (updatingControls || modeBox.SelectedItem is not ComboBoxItem { Tag: string value } || modeState is null) return;
            pendingMode = value;
            Fault.Run(() => ChangeAsync(QueueCommand.Scheduling(value), modeState));
        };
        ToolTipService.SetToolTip(modeBox, SchedulingWords.PickerModeHelp);
        AutomationProperties.SetHelpText(modeBox, SchedulingWords.PickerModeHelp);
        const string DrainHelp = "Hold new jobs back for a while, for example before an update or a restart. Queued and running jobs continue, and intake reopens on its own when the time is up.";
        ToolTipService.SetToolTip(drainButton, DrainHelp);
        AutomationProperties.SetName(drainButton, "Drain queue");
        AutomationProperties.SetHelpText(drainButton, DrainHelp);
        // A flyout with its heading as text, not a disabled menu item, which a screen reader would read as unavailable.
        drainButton.Flyout = new Flyout { Content = drainPanel };
        adviceHint.Visibility = Visibility.Collapsed;
        adviceHint.VerticalAlignment = VerticalAlignment.Center;
        foreach (UIElement item in new UIElement[] { limitLabel, limitBox, adviceHint, modeLabel, modeBox, drainButton }) controls.Children.Add(item);
        controls.VerticalAlignment = VerticalAlignment.Center;
        limitLabel.VerticalAlignment = modeLabel.VerticalAlignment = VerticalAlignment.Center;
        controls.Visibility = Visibility.Collapsed;
        controlsNote.Visibility = Visibility.Collapsed;
        legacyNote.Visibility = Visibility.Collapsed;
    }

    // The scheduler's notes (the floor over the headroom, the swap brake) as one button that opens System, where they are explained. A read
    // that failed has no controller to say them.
    private void ApplyNotes(Scheduler? scheduler, bool readable)
    {
        var list = readable && scheduler is not null ? scheduler.Notes : [];
        notes.Visibility = list.Count > 0 ? Visibility.Visible : Visibility.Collapsed;
        if (list.Count == 0) return;
        var text = string.Join(" · ", list.Select(n => n.Text));
        notesText.Text = text;
        AutomationProperties.SetName(notes, text);
        AutomationProperties.SetHelpText(notes, SystemWords.NotesHint);
        ToolTipService.SetToolTip(notes, Words.Fill(SystemWords.NotesHelp, string.Join(" ", list.Select(n => n.Detail))));
    }

    internal (bool Shown, string Text, string Name) NotesButton => (notes.Visibility == Visibility.Visible, notesText.Text, AutomationProperties.GetName(notes));

    internal HostMetersView HostMeters => hostMeters;

    internal (bool Shown, string Text, string Name, string Help, string Tip) AdviceHintShown =>
        (adviceHint.Visibility == Visibility.Visible, adviceHint.Text, AutomationProperties.GetName(adviceHint), AutomationProperties.GetHelpText(limitBox), ToolTipService.GetToolTip(limitBox) as string ?? "");

    // The advice about the limit, read when the page opens and on Refresh. It is a hint: a read that fails leaves the one before, and the System page tells the failure.
    private async Task ReadAdviceAsync()
    {
        try
        {
            advice = await monitor.Backend.ReadAdviceAsync(CancellationToken.None);
        }
        catch (Exception error) when (error is ClientException or ContractException or IOException or UnauthorizedAccessException)
        {
            return;
        }
        if (monitor.Latest is { } latest) ShowAdviceHint(latest.Queue.Limit);
    }

    private void ShowAdviceHint(int? limit)
    {
        var shown = SchedulingWords.HintFor(advice, limit);
        adviceHint.Visibility = shown is null ? Visibility.Collapsed : Visibility.Visible;
        // The reason is also the limit menu's own help while the hint shows, so a keyboard (its tooltip shows on focus) and a screen reader reach it from the menu.
        var help = shown is null ? limitHelpText : limitHelpText + " " + shown.Reason;
        ToolTipService.SetToolTip(limitBox, help);
        AutomationProperties.SetHelpText(limitBox, help);
        if (shown is null) return;
        adviceHint.Text = shown.Hint;
        ToolTipService.SetToolTip(adviceHint, shown.Reason);
        AutomationProperties.SetName(adviceHint, Words.Fill(SchedulingWords.PickerHint, shown.Hint, shown.Reason));
    }

    private void ApplyControls(Snapshot snapshot, bool enabled)
    {
        var actions = snapshot.Queue.Actions;
        controls.Visibility = actions is null ? Visibility.Collapsed : Visibility.Visible;
        // The Mac says so when the controller reports no scheduler, instead of leaving the mode menu out without a word.
        controlsNote.Text = snapshot.Scheduler is null ? SystemWords.MetersUnavailable : "";
        controlsNote.Visibility = controlsNote.Text.Length > 0 ? Visibility.Visible : Visibility.Collapsed;
        if (actions is null) return;
        updatingControls = true;
        try
        {
            limitState = actions.Limit;
            var limit = actions.Limit.Choices;
            var key = string.Join("|", limit.Select(c => $"{c.Value}:{c.Label}:{c.Enabled}"));
            if (key != limitKey)
            {
                limitBox.Items.Clear();
                foreach (var choice in limit) limitBox.Items.Add(new ComboBoxItem { Content = choice.Label, Tag = choice.Value, IsEnabled = choice.Enabled });
                limitKey = key;
            }
            // The requested value shows until the queue reports it, so the menu never snaps back mid-change.
            if (pendingLimit == snapshot.Queue.Limit || monitor.Error is not null) pendingLimit = null;
            var shownLimit = pendingLimit ?? snapshot.Queue.Limit ?? 1;
            limitBox.SelectedItem = limitBox.Items.OfType<ComboBoxItem>().FirstOrDefault(i => i.Tag is int v && v == shownLimit);
            limitBox.IsEnabled = enabled && actions.Limit.Enabled;
            limitHelpText = SchedulingWords.LimitHelp(limit);
            ShowAdviceHint(snapshot.Queue.Limit);

            var showMode = snapshot.Scheduler is not null;
            modeLabel.Visibility = modeBox.Visibility = showMode ? Visibility.Visible : Visibility.Collapsed;
            if (showMode)
            {
                modeState = actions.Scheduling;
                var modes = actions.Scheduling.Choices;
                var modeChoices = string.Join("|", modes.Select(c => $"{c.Value}:{c.Label}:{c.Enabled}"));
                if (modeChoices != modeKey)
                {
                    modeBox.Items.Clear();
                    foreach (var choice in modes) modeBox.Items.Add(new ComboBoxItem { Content = choice.Label, Tag = choice.Value, IsEnabled = choice.Enabled });
                    modeKey = modeChoices;
                }
                var reported = snapshot.Scheduler!.Mode.Wire();
                if (pendingMode == reported || monitor.Error is not null) pendingMode = null;
                var shownMode = pendingMode ?? reported;
                modeBox.SelectedItem = modeBox.Items.OfType<ComboBoxItem>().FirstOrDefault(i => i.Tag is string v && v == shownMode);
                modeBox.IsEnabled = enabled && actions.Scheduling.Enabled;
            }

            drainState = actions.Drain;
            var drainChoices = actions.Drain.Choices;
            // Durations count from now, so a new choice replaces the current end time.
            var section = snapshot.Queue.DrainUntil is null ? "Close intake for" : "Restart the drain for";
            var drain = section + "|" + string.Join("|", drainChoices.Select(c => $"{c.Value}:{c.Label}:{c.Enabled}"));
            if (drain != drainKey)
            {
                drainPanel.Children.Clear();
                var heading = Ui.Text(section, "BodyStrongTextBlockStyle");
                AutomationProperties.SetHeadingLevel(heading, Microsoft.UI.Xaml.Automation.Peers.AutomationHeadingLevel.Level2);
                drainPanel.Children.Add(heading);
                foreach (var choice in drainChoices)
                {
                    var item = new Button { Content = choice.Label, IsEnabled = choice.Enabled, HorizontalAlignment = HorizontalAlignment.Stretch, HorizontalContentAlignment = HorizontalAlignment.Left };
                    var minutes = choice.Value;
                    item.Click += (_, _) =>
                    {
                        drainButton.Flyout.Hide();
                        Fault.Run(() => ChangeAsync(QueueCommand.Drain(minutes), drainState!));
                    };
                    drainPanel.Children.Add(item);
                }
                drainKey = drain;
            }
            drainButton.IsEnabled = enabled && actions.Drain.Enabled;
        }
        finally
        {
            updatingControls = false;
        }
    }

    // The last change, or what is happening now, with a dot in the Mac's two colors: normal and a connection problem.
    private void ShowFooter() => footer.Show(monitor, changing, footerNotice);

    // Shows a job's detail beside the page, and remembers the row that opened it so Done returns the keyboard there.
    private void ShowDetails(Job job, bool moveFocus)
    {
        detailId = job.Id;
        InspectorChanged?.Invoke(true);
        Arrange();
        inspectorHost.UpdateLayout(); // Done must be laid out to take the keyboard
        // Opening reads the output again, so a job reopened after Done does not show what it said before.
        inspector.Show(job, reloadOutput: true);
        foreach (var row in rows.Values) row.SetSelected(row.Job.Id == job.Id);
        if (moveFocus) inspector.FocusDone();
    }

    /// <summary>Raised when the detail opens or closes, so the window can give the page the room a detail needs.</summary>
    public event Action<bool>? InspectorChanged;

    // Beside the page the detail takes the Mac's column; in a page too narrow for both it replaces the page, with Done to go
    // back (the spec's rule for a narrow window).
    private void Arrange()
    {
        var open = detailId is not null;
        var narrow = open && ActualWidth > 0 && ActualWidth < narrowBelow;
        inspectorHost.Visibility = open ? Visibility.Visible : Visibility.Collapsed;
        inspectorHost.Width = narrow ? double.NaN : InspectorWidth;
        inspectorHost.HorizontalAlignment = HorizontalAlignment.Stretch;
        layout.ColumnDefinitions[1].Width = narrow ? new GridLength(1, GridUnitType.Star) : GridLength.Auto;
        layout.ColumnDefinitions[0].Width = narrow ? new GridLength(0) : new GridLength(1, GridUnitType.Star);
        pane.Visibility = narrow ? Visibility.Collapsed : Visibility.Visible;
    }

    private static bool IsInside(DependencyObject element, DependencyObject host)
    {
        for (var node = element; node is not null; node = VisualTreeHelper.GetParent(node))
        {
            if (ReferenceEquals(node, host)) return true;
        }
        return false;
    }

    // About two rows: with less than this left for the lists, the head goes into what scrolls, as the whole page did.
    private const double SmallestLists = 160;

    private void PlaceHead()
    {
        if (ActualHeight <= 0 || head.ActualHeight <= 0) return;
        // The head is measured without its own padding, which differs between its two places: measured with it, a page could send it back and forth forever.
        var controlsHeight = head.ActualHeight - head.Padding.Top - head.Padding.Bottom + Ui.Space(5) + Ui.Space(2);
        var scrolls = ActualHeight - controlsHeight - footer.ActualHeight - selectionBar.ActualHeight < SmallestLists;
        if (scrolls == body.Children.Contains(head)) return;
        // Taking the head out moves the keyboard, so it is put back where it was.
        var held = XamlRoot is null ? null : FocusManager.GetFocusedElement(XamlRoot) as Control;
        var inHead = held is not null && IsInside(held, head);
        if (scrolls)
        {
            pane.Children.Remove(head);
            body.Children.Insert(0, head);
        }
        else
        {
            body.Children.Remove(head);
            pane.Children.Add(head);
        }
        head.Padding = scrolls ? new Thickness(0) : new Thickness(Ui.Space(5), Ui.Space(5), Ui.Space(5), Ui.Space(2));
        body.Padding = new Thickness(Ui.Space(5), scrolls ? Ui.Space(5) : Ui.Space(2), Ui.Space(5), Ui.Space(5));
        if (inHead)
        {
            UpdateLayout();
            _ = held!.Focus(FocusState.Programmatic);
        }
    }

    /// <summary>True while a job's detail is open, which the window uses to keep its navigation pane out of the way.</summary>
    public bool InspectorIsOpen => detailId is not null;

    /// <summary>Whether the detail replaces the page, which the launch check reports.</summary>
    public bool InspectorIsAPage => inspectorHost.Visibility == Visibility.Visible && pane.Visibility == Visibility.Collapsed;

    private void CloseDetails()
    {
        // The row that opened it may have moved to another list or been folded away, so the job's row is looked up now.
        var opener = detailId is { } id ? rows.Values.FirstOrDefault(r => r.Job.Id == id) : null;
        detailId = null;
        Arrange();
        InspectorChanged?.Invoke(false);
        UpdateLayout(); // a page that was replaced by the detail is laid out again before the keyboard goes back to its row
        foreach (var row in rows.Values) row.SetSelected(false);
        if (opener is null || !opener.Focus(FocusState.Programmatic)) _ = refresh.Focus(FocusState.Programmatic);
    }

    private void OpenLog(Job job)
    {
        if (job.LogPath.Length > 0) RequestDesktop("open the log", d => d.Open(job.LogPath));
    }

    // A request to open, reveal or copy can fail (no app for the file, the clipboard busy): the page says so and carries on.
    internal bool RequestDesktop(string what, Action<IDesktop> request)
    {
        try
        {
            request(monitor.Backend.Desktop);
            return true;
        }
        catch (Exception error) when (error is System.ComponentModel.Win32Exception or IOException or InvalidOperationException or System.Runtime.InteropServices.COMException)
        {
            ShowError($"Cannot {what}: {error.Message}");
            return false;
        }
    }

    // The Mac's words on the two buttons of the banners.
    private const string ResumeHelp = "Resume automatic starts for waiting jobs.", StopDrainingHelp = "Accept new jobs again now. A paused queue stays paused.";

    // Go's reason a visible action is unavailable, else the button's own help if it has one. A disabled button takes no focus and shows no tooltip, so the
    // reason is also its help text, and the row prints it where it can be read.
    internal static void ReasonFor(Button button, ActionState state, string? help = null)
    {
        var reason = !state.Enabled && state.Reason is { Length: > 0 } text ? text : help;
        AutomationProperties.SetHelpText(button, reason ?? "");
        ToolTipService.SetToolTip(button, reason);
    }

    private Task<bool> RequestChangeAsync(Job job, string name, ActionState state, bool destructive) =>
        ChangeAsync(QueueCommand.JobAction(name, job.Id), state, destructive, job, snapshot => OpenQuestion.About(snapshot, job, Question(name)));

    // The two job actions Go asks about first.
    private static Func<JobActions, ActionState> Question(string name) => name switch
    {
        "start" => a => a.Start,
        "cancel" => a => a.Cancel,
        _ => actions => name switch
        {
            "next" => actions.Next,
            "last" => actions.Last,
            "pause-job" => actions.Pause,
            "resume-job" => actions.Resume,
            _ => throw new ContractException($"No job action is called {name}."),
        },
    };

    // The page's open question, which Finished asked for from the panel closes, as the Mac declines it.
    private ContentDialog? asking;

    private async Task<bool> ChangeAsync(QueueCommand command, ActionState? state, bool destructive = false, Job? job = null, Func<Snapshot, Asked>? about = null)
    {
        if (changing) return false;
        var focus = CaptureFocus();
        if (state?.Confirm is { } confirm)
        {
            // A question about the queue itself is about Resume or Stop draining.
            var accepted = await ConfirmAsync(confirm, destructive, job, about ?? (snapshot => OpenQuestion.About(snapshot, a => command == QueueCommand.Resume ? a.Resume : a.Undrain)));
#if TEST_HOOKS
            confirmationFallback = DescribeFocus(FocusManager.GetFocusedElement(XamlRoot));
#endif
            // Either way the dialog's own focus return has no target if the row moved meanwhile, so put the keyboard back now; the
            // restore after the change still respects the operator moving on during it.
            RestoreFocus(focus, afterModal: true);
            if (!accepted) return false;
        }
        changing = true;
        // The footer says "Updating queue…" and the last sentence gives way to it, as on the Mac.
        footerNotice = null;
        UpdateElapsedTimer();
        ShowFooter();
        var changed = false;
        try
        {
            ShowResult(await monitor.Backend.ChangeAsync(command, CancellationToken.None));
            changed = true;
        }
        catch (Exception error) when (error is ClientException or ContractException)
        {
            ShowError(error.Message);
        }
        finally
        {
            changing = false;
            pendingLimit = null;
            pendingMode = null;
        }
        await monitor.RefreshAsync();
        Apply();
        RestoreFocus(focus);
        return changed;
    }

    // The Mac's confirmation names the job it is about: its title, project and branch, and "Job #102 · Waiting".
    private ContentDialog Dialog(Confirm confirm, bool destructive, Job? job) => ConfirmDialog.Create(XamlRoot, confirm, destructive, job);

    private async Task<bool> ConfirmAsync(Confirm confirm, bool destructive, Job? job, Func<Snapshot, Asked> about)
    {
        var dialog = Dialog(confirm, destructive, job);
        // A second press in the same turn gets no dialog (the gate declines it), and leaves the one that is open alone.
        if (!DialogGate.IsOpen(XamlRoot))
        {
            asking = dialog;
#if TEST_HOOKS
            confirming = dialog;
#endif
        }
        return await ConfirmDialog.AskAsync(dialog, monitor, about);
    }

#if TEST_HOOKS
    // The confirmation on screen, which the launch check closes, and where the keyboard was when it had closed.
    private ContentDialog? confirming;
    private string confirmationFallback = "no confirmation";
#endif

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
                var dialog = Dialog(confirm, confirmationToShow == "cancel", job);
                asking = dialog;
                _ = ConfirmDialog.AskAsync(dialog, monitor, latest => OpenQuestion.About(latest, job, Question(confirmationToShow)));
                return;
            }
        }
    }

    // The screenshots show a job's detail open over the recorded queue, as the Mac's capture does.
    private void ShowRequestedDetail(Snapshot snapshot)
    {
        if (jobToShow is not { } id || jobShown) return;
        if (snapshot.Jobs.FirstOrDefault(j => j.Id == id) is not { } job) throw new ContractException($"--open-job {id}: the recorded queue has no such job.");
        jobShown = true;
        ShowDetails(job, moveFocus: true);
    }

    // A change's answer replaces the footer's line for five seconds, told to a screen reader once. A failure before it is over.
    private void ShowResult(string message)
    {
        Open(notice, false);
        footerNotice = message;
        noticeTimer.Stop();
        UpdateElapsedTimer();
        ShowFooter();
        Announce.Say(footer, message, refusal: false);
    }

    // A failure stays in the bar, said at once, until it is closed or a change succeeds: a short-lived error could be missed.
    // The Mac's clears at the next good read, which is two seconds at most.
    private void ShowError(string message)
    {
        notice.Message = message;
        Open(notice, true);
        // The template exists once the bar is measured, and WinUI names its close button then: name it again, now.
        Ui.NamePartsNow(notice, NoticeParts);
        // The change may have been asked for far down the page, or from the bar below it: the sentence is brought into view.
        notice.UpdateLayout();
        notice.StartBringIntoView(new BringIntoViewOptions { AnimationDesired = false });
        Announce.Say(notice, message, refusal: true);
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
        var swapped = Ids(waiting).SequenceEqual([secondId, firstId]) && ReferenceEquals(rows[(JobList.Waiting, firstId)], firstRow)
            && ReferenceEquals(rows[(JobList.Waiting, secondId)], secondRow) && Consistent(waiting);
        var keptOnSwap = focusAcquired && FocusIsIn(secondRow);

        // 2. promote the job now first to Running, with the keyboard on it
        var promotedAcquired = secondRow.FocusFirstButton();
        b["list"] = "running";
        b["state"] = "running";
        b["queuePosition"] = null;
        b["statusWord"] = "Running";
        b["tone"] = "positive";
        b["icon"] = "running";
        Apply(SnapshotParser.Parse(edit.ToJsonString(), "promoted status"));
        var promoted = Ids(running).Contains(secondId) && Ids(waiting).SequenceEqual([firstId]) && Consistent(running) && Consistent(waiting);
        var keptOnPromote = promotedAcquired && rows.TryGetValue((JobList.Running, secondId), out var promotedRow) && FocusIsIn(promotedRow);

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
    internal async Task<(bool Acquired, bool NoticeShown, bool FocusKept, bool CloseNamed, bool NoticeExpires, bool ErrorAnnounced, bool LayoutStable)> ProveChangeAsync()
    {
        var job = monitor.Latest!.Jobs.First(j => j.List == JobList.Waiting && j.Actions.Next.Visible);
        var row = rows[(JobList.Waiting, job.Id)];
        var acquired = row.FocusFirstButton();
        Open(notice, false);
        double Top() => waiting.Root.TransformToVisual(body).TransformPoint(new Windows.Foundation.Point(0, 0)).Y;
        var top = Top();
        var said = Announce.Log.Count;
        // Listening starts before the change: its five seconds begin inside it, and a slow runner must not miss the clearing.
        var cleared = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void OnCleared() => cleared.TrySetResult();
        NoticeCleared += OnCleared;
        try
        {
            await ChangeAsync(QueueCommand.JobAction("next", job.Id), job.Actions.Next, false, job);
            // The recorded backend applied Run next: the job's row moved to the front, lost its Run next button, and the
            // keyboard followed it there through the restore step of ChangeAsync.
            var moved = waiting.Items.Count > 0 && waiting.Items[0].Job.Id == job.Id && ReferenceEquals(waiting.Items[0], row);
            // The sentence is the footer's line, told once, and nothing on the page moved for it.
            var message = Announce.Log.Skip(said).Count(m => m.StartsWith("Job #", StringComparison.Ordinal)) == 1 && (footer.Text.StartsWith("Job #", StringComparison.Ordinal) || cleared.Task.IsCompleted);
            var stable = Top() == top && !notice.IsOpen;
            var kept = FocusIsIn(row);
            await Bounded(cleared.Task, "the change's sentence to clear itself");
            var expires = !footer.Text.StartsWith("Job #", StringComparison.Ordinal) && Top() == top;
            // A failure is the bar's, and its Close is named for what it dismisses the first time it shows (the window's own is "Close").
            var errors = Announce.Log.Count;
            const string failure = "The proof's failure.";
            ShowError(failure);
            var named = Ui.PartName(notice, "CloseButton") == NoticeWords.DismissNotice;
            await Bounded(NextLayoutAsync(), "the layout pass that measures the bar");
            var closeNamed = named && Ui.PartName(notice, "CloseButton") == NoticeWords.DismissNotice;
            var errorSaid = Announce.Log.Count == errors + 1 && Announce.Log[errors] == failure;
            Open(notice, false);
            // Put the recorded queue back, by the same path, so the captures that follow show the fixture's own order.
            var passed = monitor.Latest!.Jobs.First(j => j.List == JobList.Waiting && j.Id != job.Id && j.Actions.Next.Visible);
            await ChangeAsync(QueueCommand.JobAction("next", passed.Id), passed.Actions.Next, false, passed);
            var restored = waiting.Items.Count > 0 && waiting.Items[0].Job.Id == passed.Id;
            return (acquired, message && moved && restored, kept, closeNamed, expires, errorSaid, stable);
        }
        finally
        {
            NoticeCleared -= OnCleared;
        }
    }

    private event Action? NoticeCleared;

    private static string DescribeFocus(object? element) => element switch
    {
        null => "nothing",
        JobRowView row => $"row of job {row.Job.Id}",
        Button button => $"button '{AutomationProperties.GetName(button)}'" + (RowContaining(button) is { } owner ? $" of job {owner.Job.Id}" : ""),
        FrameworkElement other => other.GetType().Name + (RowContaining(other) is { } within ? $" in job {within.Job.Id}" : ""),
        _ => element.GetType().Name,
    };

    // A change as the daemon makes it: the recorded queue is replaced, the monitor reads it and announces it, and the page draws what it
    // announced. The keyboard is read once that has happened, and the way there is the one a real update takes. A queue that already
    // shows this content has nothing to announce, so it returns at once.
    private async Task SendAsync(System.Text.Json.Nodes.JsonObject status, string step)
    {
        var fixture = (FixtureBackend)monitor.Backend;
        var json = status.ToJsonString();
        if (monitor.LatestRaw is { } current && SnapshotParser.Fingerprint(current) == SnapshotParser.Fingerprint(json)) return;
        var announced = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void Announce() => announced.TrySetResult();
        // The page subscribed to Changed first, so it has drawn by the time this runs.
        monitor.Changed += Announce;
        try
        {
            fixture.Replace(json);
            _ = monitor.RefreshAsync();
            await Bounded(announced.Task, "the monitor to announce: " + step);
        }
        finally
        {
            monitor.Changed -= Announce;
        }
        UpdateLayout();
        await Task.Yield();
    }

    // Every wait in the proofs is bounded and says which step it was on when it gives up, so a hang names itself in the report.
    private static async Task Bounded(Task task, string step)
    {
        try
        {
            await task.WaitAsync(TimeSpan.FromSeconds(10));
        }
        catch (TimeoutException)
        {
            throw new TimeoutException($"the detail proof gave up waiting for: {step}");
        }
    }

    private Task NextLayoutAsync()
    {
        var next = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void Done(object? sender, object args)
        {
            LayoutUpdated -= Done;
            next.TrySetResult();
        }
        LayoutUpdated += Done;
        return next.Task;
    }

    internal sealed record DetailProof(
        bool TapOnAButtonIgnored, bool ClickOpens, bool EnterOpens, bool SpaceOpens, bool EnterOnAButtonLeftAlone, bool InvokeOpens, bool SelectionItem, bool MenuOpens,
        bool FocusOnDone, bool EscapeCloses, bool FocusReturnedToTheRow, int DetailRows, bool LearningLink, string Output, bool OutputIsTheSample,
        bool OpenLogRequested, bool RowFocusSurvivesARestore, bool NeighbourRowGetsTheKeyboard, string FocusAfterRemoval, bool FinishPreconditionHolds, bool TheLastRowOfAListGoingHandsTheKeyboardOn, bool FinishingIntoAnEmptyListKeepsTheKeyboard, bool StartingIntoAnEmptyListKeepsTheKeyboard, bool KeyboardFollowsAFinishedJob, string KeyboardAfterTheMove, bool ReorderKeepsTheKeyboardOnItsButton, bool FoldHandsTheKeyboardToItsToggle, bool NarrowPageKeepsTheKeyboardFlow, bool ClosingFindsTheMovedRow, bool LastChangeIgnoresRepeatsAndRecoveries,
        bool RefreshStaysEnabled, bool RefreshDropsAPressDuringARead, bool RefreshWorksAfterAJobWithoutALog, bool AStaleReadIsIgnored, bool RefreshKeepsFocus, bool RefreshKeepsTheOutput, bool ReopenReadsAgain, bool FinishedRowOpensItsLog, bool CopyRequested,
        bool DeclinedConfirmationKeepsTheKeyboard, string DeclinedFallback, bool AcceptedConfirmationKeepsTheKeyboard, string AcceptedFallback, bool OpenMenuHandsTheKeyboardToTheMovedJob, bool OpenMenuHandsTheKeyboardOnWhenTheJobLeaves, bool HiddenButtonHandsTheKeyboardToItsRow, bool DisabledButtonHandsTheKeyboardToItsRow, bool CopyHandsTheKeyboardToTheFirstJob,
        bool RowsFitBesideTheInspector, string RowFit, bool RowsCompact, bool ANarrowPageShowsTheDetailAsAPage, bool OpenQuestionFollowsItsJob, string QuestionSeen, bool ResumeSaysResuming, bool RowsShowChevronAndHover, bool ControlsStayInSight, bool AShortPageScrollsItsControls, string ShortPageSeen, string MenuItems, string ExpectedMenuItems, bool MenuEnabledAsGoSays, bool NothingLeftOver);

    // A finished job that kept its log, which the recorded queue does not have: added to the status for the proof. It is written
    // as Go publishes a finished job with a log, with every field the contract requires (`openLog`, `elapsedTone`, `statusInLine`, `countsAsFailure`).
    private const string FinishedJobWithLog = """
        {"actions":{"cancel":{"enabled":false,"reason":"This job is no longer available to cancel.","visible":false},"last":{"enabled":false,"reason":"This job cannot be moved from its current state.","visible":false},"next":{"enabled":false,"reason":"This job cannot be moved from its current state.","visible":false},"openLog":{"enabled":true,"visible":true},"pause":{"enabled":false,"reason":"Only a running command can be paused.","visible":false},"resume":{"enabled":false,"reason":"Only a paused job can be resumed.","visible":false},"start":{"enabled":false,"reason":"This job cannot be started from its current state. Return to the queue to see its latest status.","visible":false}},"branch":"","canCancel":false,"canReorder":false,"canStart":false,"countsAsFailure":true,"directory":"/example/project","elapsedTone":"neutral","executable":"","exitCode":7,"finishedAt":"2026-10-18T21:09:00Z","icon":"failed","id":190,"kind":"command","lane":"default","list":"finished","logPath":"/example/state/logs/190.log","phase":"Done","phaseText":"","priority":0,"project":"project","queuePosition":null,"startedAt":"2026-10-18T21:08:00Z","state":"done","statusInLine":true,"statusWord":"Failed (exit 7)","submittedAt":"2026-10-18T21:06:21.570177+02:00","tags":[{"accent":false,"text":"project"}],"title":"Fixture finished job","tone":"critical","waitDetail":"","waitInline":false}
        """;

    /// <summary>
    /// The launch check's proof of the job detail, through the controls an operator or a screen reader uses: a click, Enter and
    /// Space on a row, UI Automation's Invoke and the row menu's Show details each open it; Escape closes it and the keyboard
    /// returns to the row; Open log, Refresh and Copy reach the desktop. The recorded status is edited to give the running job
    /// resources and a learning reference and to add a finished job with a log; the menu is compared with a list written out
    /// for that job, not built from the flags the menu is built from. The recorded desktop starts nothing.
    /// </summary>
    internal async Task<DetailProof> ProveDetailAsync()
    {
        var raw = monitor.LatestRaw ?? throw new InvalidOperationException("No status to edit.");
        var edit = System.Text.Json.Nodes.JsonNode.Parse(raw)!.AsObject();
        var original = System.Text.Json.Nodes.JsonNode.Parse(raw)!.AsObject();
        var fixture = (FixtureBackend)monitor.Backend;
        var jobs = edit["jobs"]!.AsArray();
        var node = jobs.First(j => (string?)j!["list"] == "running")!;
        node["resources"] = System.Text.Json.Nodes.JsonNode.Parse("""
            {"decision": null, "learning": {"features": [], "id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "label": "Browser tests", "operation": "browser-tests", "reason": "Operator shared these job families"},
             "observed": {"complete": false, "cpuCores": 1.5, "cpuSeconds": 20, "durationSeconds": 15, "memoryBytes": 1073741824, "peakMemoryBytes": 1610612736, "samples": 5},
             "prediction": {"confidence": "low", "cpuCores": 2, "durationSeconds": 60, "familySamples": 3, "memoryBytes": 2147483648, "samples": 3, "source": "family"}}
            """);
        var id = (int)node["id"]!;
        jobs.Add(System.Text.Json.Nodes.JsonNode.Parse(FinishedJobWithLog));
        await SendAsync(edit, "detail status");
        var desktop = (RecordingDesktop)monitor.Backend.Desktop;
        desktop.Requests.Clear();
        var row = rows[(JobList.Running, id)];
        var job = row.Job;
        bool Shown() => inspectorHost.Visibility == Visibility.Visible && inspector.Job.Id == id;
        bool CloseWithEscape()
        {
            inspector.PressEscape();
            return !Shown() && !rows.Values.Any(r => r.IsSelected);
        }

        // Every way in. A tap that lands on one of the row's own buttons is that button's, not the row's.
        var tapOnButton = false;
        row.OnTapped(row.CancelButton);
        tapOnButton = !Shown();
        row.OnTapped(row);
        var click = Shown();
        var onDone = ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), inspector.DoneButton);
        var escaped = CloseWithEscape();
        var returned = FocusIsIn(row) && ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), row);
        var enter = row.OnKey(Windows.System.VirtualKey.Enter, row) && Shown();
        CloseWithEscape();
        var space = row.OnKey(Windows.System.VirtualKey.Space, row) && Shown();
        CloseWithEscape();
        var buttonKeyLeftAlone = !row.OnKey(Windows.System.VirtualKey.Enter, row.CancelButton) && !Shown();
        var peer = FrameworkElementAutomationPeer.CreatePeerForElement(row);
        ((IInvokeProvider)peer.GetPattern(PatternInterface.Invoke)).Invoke();
        var invoked = Shown();
        var selectionItem = peer.GetPattern(PatternInterface.SelectionItem) is ISelectionItemProvider { IsSelected: true };
        CloseWithEscape();
        row.PressMenuItem(RowWords.ShowDetails);
        var menuOpens = Shown();

        // Open, with the output read and the resources shown.
        await Bounded(inspector.OutputLoaded, "the detail's output read #1");
        var output = inspector.OutputText;
        var rowsShown = inspector.DetailRowCount;
        var link = inspector.HasLearningLink;
        // Beside the inspector the rows are narrow: titles and buttons must all still be there.
        // The navigation pane shrinks as the detail opens: the rows are measured once the page has the room that frees, which
        // the layout passes say (not a delay).
        try
        {
            for (var pass = 0; pass < 50 && ActualWidth < NarrowBelow; pass++) await Bounded(NextLayoutAsync(), "a layout pass that gives the page the room the detail needs");
        }
        catch (TimeoutException)
        {
            // A window too small to ever give the page that room: the check below reports what it finds.
        }
        (XamlRoot.Content as UIElement)?.UpdateLayout();
        var fitting = rows.Values.Select(r => (Fits: r.IsFullyVisible(out var why), Why: why)).ToList();
        var fits = fitting.All(f => f.Fits);
        var fitDetail = $"page {ActualWidth:0}, " + string.Join("; ", fitting.Where(f => !f.Fits).Select(f => f.Why));
        // Each row shows labels or icons by its own width (the Mac's 560), whatever the window the check runs in.
        var compact = rows.Values.All(r => r.IsCompact == (r.ActualWidth < 560));
        // In a page too narrow for both, the detail replaces the page (the spec's narrow rule), and the page comes back after.
        var sideBySide = !InspectorIsAPage;
        narrowBelow = double.MaxValue;
        Arrange();
        var asPage = sideBySide && InspectorIsAPage && Shown();
        narrowBelow = NarrowBelow;
        Arrange();
        asPage = asPage && !InspectorIsAPage;
        new ButtonAutomationPeer(inspector.OpenLogButton).Invoke();
        await Bounded(desktop.WhenAsync(1), "Open log to reach the desktop");
        var openedLog = desktop.Requests.Count >= 1 && desktop.Requests[0] == ("open", job.LogPath);

        // Refresh keeps the keyboard, keeps what is on screen until the new output lands, drops a press while a read runs, is not left
        // stuck by a job without a log opened mid-read, and a read that was replaced never lands.
        inspector.RefreshButton.Focus(FocusState.Programmatic);
        inspector.PressRefresh();
        await Bounded(inspector.OutputLoaded, "the detail's output read #2");
        var refreshKeptFocus = ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), inspector.RefreshButton);
        var before = inspector.OutputText;
        fixture.HeldRead = new TaskCompletionSource<string>(TaskCreationOptions.RunContinuationsAsynchronously);
        var startedBefore = inspector.OutputLoads;
        inspector.PressRefresh();
        var heldLoad = inspector.OutputLoaded;
        inspector.PressRefresh();
        inspector.PressRefresh();
        var oneRead = inspector.OutputLoads == startedBefore + 1;
        var enabledWhileReading = inspector.RefreshButton.IsEnabled && inspector.LoadingOutput;
        var keptOutput = inspector.OutputText == before;
        var waitingRow = rows[(JobList.Waiting, 102)];
        waitingRow.OnTapped(waitingRow);
        await Bounded(inspector.OutputLoaded, "the detail's output read #3");
        var noLogShown = inspector.OutputText == JobDetailText.NoOutputLog && !inspector.LoadingOutput;
        var afterNoLog = inspector.OutputLoads;
        inspector.PressRefresh();
        var worksAfterNoLog = noLogShown && inspector.OutputLoads == afterNoLog + 1 && inspector.RefreshButton.IsEnabled;
        fixture.HeldRead.SetResult("late output of the first job");
        fixture.HeldRead = null;
        // The replaced read finishes now; it must have left the screen alone.
        await Bounded(heldLoad, "the replaced read to finish");
        var staleIgnored = inspector.OutputText == JobDetailText.NoOutputLog;
        CloseWithEscape();

        // Done, then the same job again: it reads its output again.
        CloseWithEscape();
        var reopenLoads = inspector.OutputLoads;
        row.OnTapped(row);
        var reopenReads = inspector.OutputLoads > reopenLoads;
        await Bounded(inspector.OutputLoaded, "the detail's output read #4");
        CloseWithEscape();

        // A narrow page, reached by a real resize: the detail is the page, Done has the keyboard, and closing returns it to the row.
        Width = 700;
        await Bounded(NextLayoutAsync(), "the layout pass after the page was resized to 700 px");
        row.OnTapped(row);
        var asPageNarrow = InspectorIsAPage && ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), inspector.DoneButton);
        CloseWithEscape();
        var backOnRow = !InspectorIsAPage && ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), row);
        Width = double.NaN;
        await Bounded(NextLayoutAsync(), "the layout pass after the page's width was released");
        var narrowFlow = asPageNarrow && backOnRow;

        // The finished job's own Open log button.
        var finishedRow = rows[(JobList.Finished, 190)];
        new ButtonAutomationPeer(finishedRow.OpenLogRowButton).Invoke();
        await Bounded(desktop.WhenAsync(2), "the finished job's Open log to reach the desktop");
        var finishedOpens = desktop.Requests.Count >= 2 && desktop.Requests[1] == ("open", "/example/state/logs/190.log");

        // The keyboard on the row itself stays on the row when a change restores it, instead of jumping to a button.
        row.Focus(FocusState.Programmatic);
        var memory = CaptureFocus();
        Apply(SnapshotParser.Parse(edit.ToJsonString(), "detail status")); // the same content drawn again: no read announces it
        RestoreFocus(memory);
        var rowFocusKept = memory is { OnRow: true } && ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), rows[(JobList.Running, id)]);

        // The keyboard on a row that is removed goes to its neighbour row, not to a button of it.
        var neighbourEdit = System.Text.Json.Nodes.JsonNode.Parse(edit.ToJsonString())!.AsObject();
        var neighbourJobs = neighbourEdit["jobs"]!.AsArray();
        var removedNode = neighbourJobs.First(j => (int)j!["id"]! == 102)!;
        var waitingRow102 = rows[(JobList.Waiting, 102)];
        waitingRow102.Focus(FocusState.Programmatic);
        var onTheRow = ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), waitingRow102);
        neighbourJobs.Remove(removedNode);
        // Measured straight after the update: the page itself must have moved the keyboard, with no restore to help it.
        await SendAsync(neighbourEdit, "neighbour status");
        var landed = FocusManager.GetFocusedElement(XamlRoot);
        var neighbourFocus = onTheRow && rows.TryGetValue((JobList.Waiting, 103), out var neighbourRow) && ReferenceEquals(landed, neighbourRow);
        var focusAfterRemoval = $"keyboard was on the row: {onTheRow}; now on {DescribeFocus(landed)}";
        await SendAsync(edit, "detail status");

        // A job whose detail is open moves to Finished; closing finds its new row and the keyboard goes there.
        var movedEdit = System.Text.Json.Nodes.JsonNode.Parse(edit.ToJsonString())!.AsObject();
        var movedNode = movedEdit["jobs"]!.AsArray().First(j => (int)j!["id"]! == 103)!;
        var openedRow = rows[(JobList.Waiting, 103)];
        openedRow.OnTapped(openedRow);
        movedNode["list"] = "finished";
        movedNode["state"] = "done";
        movedNode["queuePosition"] = null;
        movedNode["statusWord"] = "Done";
        movedNode["tone"] = "positive";
        movedNode["icon"] = "succeeded";
        movedNode["startedAt"] = movedNode["submittedAt"]!.DeepClone();
        movedNode["finishedAt"] = movedNode["submittedAt"]!.DeepClone();
        await SendAsync(movedEdit, "moved status");
        CloseWithEscape();
        var closingFound = rows.TryGetValue((JobList.Finished, 103), out var movedRow) && !ReferenceEquals(movedRow, openedRow) && ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), movedRow);
        await SendAsync(edit, "detail status");

        // The daemon finishes the focused job: the keyboard follows it to its new row, on the same button.
        var finishingRow = rows[(JobList.Running, id)];
        // The proof sets its own precondition and asserts it: the keyboard is on a part of this job's row before the job moves.
        var focusedCancel = finishingRow.CancelButton.Focus(FocusState.Programmatic);
        if (!FocusIsIn(finishingRow)) _ = finishingRow.FocusFirstButton();
        var preconditionHolds = FocusIsIn(finishingRow);
        var heldPart = finishingRow.FocusedPart(FocusManager.GetFocusedElement(XamlRoot));
        var beforeMove = DescribeFocus(FocusManager.GetFocusedElement(XamlRoot));
        handoffReport = "no move";
        var finishEdit = System.Text.Json.Nodes.JsonNode.Parse(edit.ToJsonString())!.AsObject();
        var finishing = finishEdit["jobs"]!.AsArray().First(j => (int)j!["id"]! == id)!;
        finishing["list"] = "finished";
        finishing["state"] = "done";
        finishing["statusWord"] = "Done";
        finishing["tone"] = "positive";
        finishing["icon"] = "succeeded";
        finishing["finishedAt"] = finishing["startedAt"]!.DeepClone();
        await SendAsync(finishEdit, "finished status");
        var afterElement = FocusManager.GetFocusedElement(XamlRoot);
        var followed = preconditionHolds && rows.TryGetValue((JobList.Finished, id), out var followedRow) && FocusIsIn(followedRow) && followedRow.FocusedPart(afterElement) == heldPart;
        // Where it went, said before the proof puts the queue back: the precondition, which row (old instance or new, which list), and what ran.
        var moveReport = $"Focus() returned {focusedCancel}; before the move: {beforeMove} (in the running row: {preconditionHolds}, on its '{heldPart}'); after: {DescribeFocus(afterElement)}"
            + $", row in list {(RowContaining(afterElement as DependencyObject) is { } landedRow ? rows.Where(r => ReferenceEquals(r.Value, landedRow)).Select(r => r.Key.List.ToString()).FirstOrDefault() ?? "none (detached row)" : "none")}"
            + $", the old running row instance is {(rows.ContainsValue(finishingRow) ? "still tracked" : "released")}, the new finished row {(rows.ContainsKey((JobList.Finished, id)) ? "exists" : "is missing")}; hand-off: {handoffReport}";
        await SendAsync(edit, "detail status");
        row = rows[(JobList.Running, id)]; // the job came back as a new row

        // The only running job leaves the queue altogether while it holds the keyboard: its list empties, which hides the rows, and the
        // keyboard must go to a place the page chose (Refresh: the list has no neighbour), not where WinUI's tab order puts it.
        var lastEdit = System.Text.Json.Nodes.JsonNode.Parse(edit.ToJsonString())!.AsObject();
        lastEdit["jobs"]!.AsArray().Remove(lastEdit["jobs"]!.AsArray().First(j => (int)j!["id"]! == id));
        var onlyRunning = rows[(JobList.Running, id)];
        _ = onlyRunning.CancelButton.Focus(FocusState.Programmatic);
        var lastHeld = FocusIsIn(onlyRunning);
        await SendAsync(lastEdit, "no running job");
        var lastRowGone = lastHeld && ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), refresh);
        await SendAsync(edit, "detail status");
        row = rows[(JobList.Running, id)];

        // A job moves into a list that was empty: the list is shown before the keyboard goes into it, and a Finished row that has no Cancel
        // takes it as the row.
        var finishedGone = System.Text.Json.Nodes.JsonNode.Parse(edit.ToJsonString())!.AsObject();
        foreach (var gone in finishedGone["jobs"]!.AsArray().Where(j => (string?)j!["list"] == "finished").ToList()) finishedGone["jobs"]!.AsArray().Remove(gone);
        await SendAsync(finishedGone, "no finished jobs");
        var emptyFinishedBefore = finished.Items.Count == 0;
        var emptyHolder = rows[(JobList.Running, id)];
        _ = emptyHolder.CancelButton.Focus(FocusState.Programmatic);
        var emptyHeld = FocusIsIn(emptyHolder);
        var intoFinished = System.Text.Json.Nodes.JsonNode.Parse(finishedGone.ToJsonString())!.AsObject();
        var finishing2 = intoFinished["jobs"]!.AsArray().First(j => (int)j!["id"]! == id)!;
        finishing2["list"] = "finished";
        finishing2["state"] = "done";
        finishing2["statusWord"] = "Done";
        finishing2["tone"] = "positive";
        finishing2["icon"] = "succeeded";
        finishing2["finishedAt"] = finishing2["startedAt"]!.DeepClone();
        finishing2["actions"]!["cancel"]!["visible"] = false;
        await SendAsync(intoFinished, "the job finishes into an empty Finished list");
        var finishedFromEmpty = emptyFinishedBefore && emptyHeld && rows.TryGetValue((JobList.Finished, id), out var emptyFinishedRow) && ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), emptyFinishedRow);
        await SendAsync(edit, "detail status");
        row = rows[(JobList.Running, id)];

        var noRunning = System.Text.Json.Nodes.JsonNode.Parse(edit.ToJsonString())!.AsObject();
        noRunning["jobs"]!.AsArray().Remove(noRunning["jobs"]!.AsArray().First(j => (int)j!["id"]! == id));
        await SendAsync(noRunning, "nothing running");
        var emptyRunningBefore = running.Items.Count == 0;
        var starter = rows[(JobList.Waiting, 102)];
        _ = starter.StartButton.Focus(FocusState.Programmatic);
        var starterHeld = FocusIsIn(starter);
        var starting = System.Text.Json.Nodes.JsonNode.Parse(noRunning.ToJsonString())!.AsObject();
        var startedNode = starting["jobs"]!.AsArray().First(j => (int)j!["id"]! == 102)!;
        startedNode["list"] = "running";
        startedNode["state"] = "running";
        startedNode["queuePosition"] = null;
        startedNode["statusWord"] = "Running";
        startedNode["tone"] = "positive";
        startedNode["icon"] = "running";
        await SendAsync(starting, "a waiting job starts into an empty Running list");
        var startedIntoEmpty = emptyRunningBefore && starterHeld && rows.TryGetValue((JobList.Running, 102), out var startedRow) && FocusIsIn(startedRow);
        await SendAsync(edit, "detail status");
        row = rows[(JobList.Running, id)];

        // The monitor reorders two waiting jobs: nothing is detached, so the keyboard stays on the very button it was on.
        var reorderEdit = System.Text.Json.Nodes.JsonNode.Parse(edit.ToJsonString())!.AsObject();
        var reorderJobs = reorderEdit["jobs"]!.AsArray();
        var (first, second) = (reorderJobs.First(j => (int)j!["id"]! == 102)!, reorderJobs.First(j => (int)j!["id"]! == 103)!);
        var (firstAt, secondAt, firstPosition, secondPosition) = (reorderJobs.IndexOf(first), reorderJobs.IndexOf(second), first["queuePosition"]!.DeepClone(), second["queuePosition"]!.DeepClone());
        reorderJobs.Remove(first);
        reorderJobs.Remove(second);
        first["queuePosition"] = secondPosition;
        second["queuePosition"] = firstPosition;
        reorderJobs.Insert(Math.Min(firstAt, secondAt), second);
        reorderJobs.Insert(Math.Max(firstAt, secondAt), first);
        var lowerRow = rows[(JobList.Waiting, 103)];
        _ = lowerRow.FocusFirstButton();
        var heldButton = FocusManager.GetFocusedElement(XamlRoot);
        await SendAsync(reorderEdit, "reordered status");
        var reorderKept = heldButton is not null && ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), heldButton) && waiting.Items[0].Job.Id == 103;
        await SendAsync(edit, "detail status");

        // The fold hides the focused job: the keyboard goes to the fold's toggle.
        var foldEdit = System.Text.Json.Nodes.JsonNode.Parse(edit.ToJsonString())!.AsObject();
        var foldJobs = foldEdit["jobs"]!.AsArray();
        var template = foldJobs.First(j => (int)j!["id"]! == 103)!;
        for (var extra = 1; extra <= 4; extra++)
        {
            var more = template.DeepClone();
            more["id"] = 200 + extra;
            more["title"] = $"Fixture waiting job {extra}";
            more["queuePosition"] = 2 + extra;
            foldJobs.Add(more);
        }
        await SendAsync(foldEdit, "six waiting jobs");
        // The fifth job is the last the list shows; an update moves it behind the sixth, past the fold, while it holds the keyboard.
        var fifth = rows[(JobList.Waiting, 203)];
        _ = fifth.FocusFirstButton();
        var pushed = System.Text.Json.Nodes.JsonNode.Parse(foldEdit.ToJsonString())!.AsObject();
        var pushedJobs = pushed["jobs"]!.AsArray();
        var pushedNode = pushedJobs.First(j => (int)j!["id"]! == 203)!;
        pushedJobs.Remove(pushedNode);
        pushedJobs.Add(pushedNode);
        await SendAsync(pushed, "an update pushes the focused job past the fold");
        var foldToggle = !rows.ContainsKey((JobList.Waiting, 203)) && ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), waiting.Fold);
        await SendAsync(edit, "detail status");

        // A confirmation is open while the daemon finishes the job; declined, the keyboard goes to the job's new row, not wherever WinUI's
        // own fallback put it.
        var declinedKept = await ConfirmationProofAsync(rows[(JobList.Running, id)], finishEdit, id, accept: false);
        var declinedFallback = confirmationFallback;
        await SendAsync(edit, "detail status");
        var acceptedKept = await ConfirmationProofAsync(rows[(JobList.Running, id)], finishEdit, id, accept: true);
        var acceptedFallback = confirmationFallback;
        await SendAsync(edit, "detail status");

        var question = await QuestionFollowsProofAsync(edit);
        await SendAsync(edit, "detail status");
        var resuming = await ResumingProofAsync(edit);
        await SendAsync(edit, "detail status");
        var chevronRow = rows[(JobList.Running, id)];
        var chevronAndHover = chevronRow.ShowsChevron && HoverShows(chevronRow, chevronRow.Card, chevronRow.PointerOver);
        // The status, the controls and the meters are not in what scrolls.
        var inSight = !IsInside(statusWord, lists) && !IsInside(controls, lists) && !IsInside(hostMeters, lists) && IsInside(finished.Root, lists);
        var shortPage = await ShortPageProofAsync();

        // A row's open menu when the job finishes (the row moves) and when the job leaves the queue: the menu closes and the keyboard is on
        // the new row (the neighbour), read once the menu has said it closed.
        var menuRow = rows[(JobList.Running, id)];
        var menuMoved = await MenuProofAsync(menuRow, finishEdit, () => rows.TryGetValue((JobList.Finished, id), out var movedTo) ? movedTo : null, "the job finishes with its menu open");
        await SendAsync(edit, "detail status");
        var menuGoneEdit = System.Text.Json.Nodes.JsonNode.Parse(edit.ToJsonString())!.AsObject();
        menuGoneEdit["jobs"]!.AsArray().Remove(menuGoneEdit["jobs"]!.AsArray().First(j => (int)j!["id"]! == 102));
        var menuGone = await MenuProofAsync(rows[(JobList.Waiting, 102)], menuGoneEdit, () => rows.TryGetValue((JobList.Waiting, 103), out var neighbour) ? neighbour : null, "the job leaves with its menu open");
        await SendAsync(edit, "detail status");

        // A button that holds the keyboard is hidden by the update (Go hides Run next for the first waiting job) or disabled (the queue
        // cannot be reached): the keyboard goes to the row instead of the next tab stop.
        var hideEdit = System.Text.Json.Nodes.JsonNode.Parse(edit.ToJsonString())!.AsObject();
        hideEdit["jobs"]!.AsArray().Remove(hideEdit["jobs"]!.AsArray().First(j => (int)j!["id"]! == 102));
        var firstWaiting = hideEdit["jobs"]!.AsArray().First(j => (int)j!["id"]! == 103)!;
        firstWaiting["queuePosition"] = 1;
        firstWaiting["actions"]!["next"]!["visible"] = false;
        var hidingRow = rows[(JobList.Waiting, 103)];
        _ = hidingRow.FocusFirstButton();
        var hiddenHeld = hidingRow.FocusedPart(FocusManager.GetFocusedElement(XamlRoot)) == "next" && FocusIsIn(hidingRow);
        await SendAsync(hideEdit, "the focused job's Run next is hidden");
        var hiddenKept = hiddenHeld && ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), hidingRow);
        await SendAsync(edit, "detail status");
        var disablingRow = rows[(JobList.Waiting, 102)];
        _ = disablingRow.StartButton.Focus(FocusState.Programmatic);
        var disabledHeld = ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), disablingRow.StartButton);
        fixture.FailNextStatus = true;
        await Bounded(monitor.RefreshAsync(), "a read that fails with a button focused");
        UpdateLayout();
        await Task.Yield();
        var disabledKept = disabledHeld && monitor.Error is not null && ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), disablingRow);
        await Bounded(monitor.RefreshAsync(), "a read that recovers");

        // "Last change" moves when the queue's content changes: not on a repeated read, and not when a failed read recovers to the same queue.
        var changes = monitor.ChangeCount;
        await Bounded(monitor.RefreshAsync(), "a repeated read");
        fixture.FailNextStatus = true;
        await Bounded(monitor.RefreshAsync(), "a read that fails");
        var failedShown = monitor.Error is not null;
        await Bounded(monitor.RefreshAsync(), "a read that recovers");
        var lastChangeStill = monitor.ChangeCount == changes && failedShown && monitor.Error is null;

        // The menu, against a list written out for this job: a running job with resources and a log.
        var expected = new[] { RowWords.ShowDetails, RowWords.OpenLearning, RowWords.OpenLog }.Concat(job.Actions.Pause.Visible ? new[] { RowWords.PauseMenu } : Array.Empty<string>()).Append(RowWords.CancelMenu).ToArray();
        var labels = row.MenuItems.Select(i => i.Text).ToArray();
        // Show details, Open learned workload and Open log are never disabled; Cancel is enabled as Go says (and not while the queue is unreachable).
        var menuEnabled = row.MenuItems.All(i => i.Text == RowWords.CancelMenu ? i.IsEnabled == (monitor.Error is null && job.Actions.Cancel.Enabled) : i.IsEnabled);

        // Copy, with nothing running or waiting so the command is really on offer.
        var copyEdit = System.Text.Json.Nodes.JsonNode.Parse(edit.ToJsonString())!.AsObject();
        var kept = copyEdit["jobs"]!.AsArray().Where(j => (string?)j!["list"] == "finished").Select(j => j!.DeepClone()).ToList();
        copyEdit["jobs"] = new System.Text.Json.Nodes.JsonArray([.. kept]);
        await SendAsync(copyEdit, "empty status");
        new ButtonAutomationPeer(running.CopySnippet).Invoke();
        await Bounded(desktop.WhenAsync(3), "Copy to reach the desktop");
        var copied = desktop.Requests.Count >= 3 && desktop.Requests[2] == ("copy", "agent-heavy run -- <command>");
        // The first job arrives while Copy holds the keyboard: it goes to that job's row, before the empty state goes away.
        var copyHeld = running.CopySnippet.Focus(FocusState.Programmatic) && ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), running.CopySnippet);
        await SendAsync(edit, "the first job arrives");
        var copyHanded = copyHeld && rows.TryGetValue((JobList.Running, id), out var arrived) && FocusIsIn(arrived);

        // Put the recorded queue back, and nothing of the proof on screen for the captures that follow.
        desktop.Requests.Clear();
        Open(notice, false);
        await SendAsync(original, "put the recorded queue back");
        var clean = inspectorHost.Visibility == Visibility.Collapsed;
        return new DetailProof(tapOnButton, click, enter, space, buttonKeyLeftAlone, invoked, selectionItem, menuOpens, onDone, escaped, returned, rowsShown, link, output,
            output == "Sample output. A fixture run reads no log file.", openedLog, rowFocusKept, neighbourFocus, focusAfterRemoval, preconditionHolds, lastRowGone, finishedFromEmpty, startedIntoEmpty, followed, moveReport, reorderKept, foldToggle, narrowFlow, closingFound, lastChangeStill, enabledWhileReading, oneRead, worksAfterNoLog, staleIgnored, refreshKeptFocus, keptOutput, reopenReads, finishedOpens, copied, declinedKept, declinedFallback, acceptedKept, acceptedFallback, menuMoved, menuGone, hiddenKept, disabledKept, copyHanded, fits, fitDetail, compact, asPage, question.Follows, question.Seen, resuming, chevronAndHover, inSight, shortPage.Scrolls, shortPage.Seen,
            string.Join(" | ", labels), string.Join(" | ", expected), menuEnabled && labels.SequenceEqual(expected), clean && !notice.IsOpen);
    }

#if TEST_HOOKS
    // A confirmation is open on a row's Cancel while the daemon moves the job; it is declined or accepted, and the keyboard must be on
    // the job's new row. The fallback (where WinUI put the keyboard before the restore) is kept in confirmationFallback for the report.
    private async Task<bool> ConfirmationProofAsync(JobRowView row, System.Text.Json.Nodes.JsonObject moved, int id, bool accept)
    {
        _ = row.CancelButton.Focus(FocusState.Programmatic);
        var held = FocusIsIn(row);
        confirmationFallback = "no confirmation";
        var change = RequestChangeAsync(row.Job, "cancel", row.Job.Actions.Cancel, true);
        for (var pass = 0; pass < 50 && confirming is not { IsLoaded: true }; pass++) await Bounded(NextLayoutAsync(), "the confirmation to open");
        var dialog = confirming;
        var open = dialog is { IsLoaded: true };
        await SendAsync(moved, "the job moves while its confirmation is open");
        if (dialog is not null)
        {
            if (accept && FindButton(dialog, dialog.PrimaryButtonText) is { } primary) new ButtonAutomationPeer(primary).Invoke();
            else dialog.Hide();
        }
        await Bounded(change, "the confirmation to finish");
        return held && open && rows.TryGetValue((JobList.Finished, id), out var after) && FocusIsIn(after);
    }

    // A waiting job's Cancel asks, and the job changes under the question: it starts (Go words the action anew), finishes, is replaced and leaves.
    private async Task<(bool Follows, string Seen)> QuestionFollowsProofAsync(System.Text.Json.Nodes.JsonObject before)
    {
        System.Text.Json.Nodes.JsonObject Edit(System.Text.Json.Nodes.JsonObject from, Action<System.Text.Json.Nodes.JsonArray> edit)
        {
            var status = System.Text.Json.Nodes.JsonNode.Parse(from.ToJsonString())!.AsObject();
            edit(status["jobs"]!.AsArray());
            return status;
        }
        System.Text.Json.Nodes.JsonObject Of(System.Text.Json.Nodes.JsonArray jobs, int job) => jobs.First(j => (int)j!["id"]! == job)!.AsObject();
        const int id = 102;
        const string Running = "This stops the running command and its managed child processes. Work already written to disk remains.";
        var started = Edit(before, jobs =>
        {
            var job = Of(jobs, id);
            (job["list"], job["state"], job["statusWord"], job["icon"]) = ("running", "running", "Running", "running");
            job["queuePosition"] = null;
            job["actions"]!["cancel"]!["confirm"]!["body"] = Running;
        });
        var change = RequestChangeAsync(rows[(JobList.Waiting, id)].Job, "cancel", rows[(JobList.Waiting, id)].Job.Actions.Cancel, true);
        for (var pass = 0; pass < 50 && confirming is not { IsLoaded: true }; pass++) await Bounded(NextLayoutAsync(), "the confirmation to open");
        if (confirming is not { IsLoaded: true } dialog) return (false, "no dialog");
        bool On() => dialog.IsPrimaryButtonEnabled && ConfirmDialog.Says(dialog).Why.Length == 0;
        bool OnSafeButton() => FocusManager.GetFocusedElement(XamlRoot) is Button { Content: var content } && Equals(content, dialog.CloseButtonText);
        bool Primary() => Ui.FindPart(dialog, "PrimaryButton") is Button button && button.Focus(FocusState.Keyboard);
        var waitingWords = On() && ConfirmDialog.Says(dialog).Status.EndsWith("Waiting", StringComparison.Ordinal);
        var held = Primary();
        // A press begins on the waiting words, as a pointer going down would, and is let go only after the job has started.
        ConfirmDialog.PressBegins(dialog);
        var said = Announce.Log.Count;
        await SendAsync(started, "the job starts under its question");
        var says = ConfirmDialog.Says(dialog);
        var spoken = Announce.Log.Skip(said).Count(m => m.Contains(Running, StringComparison.Ordinal));
        // Each fact by itself, so that a report says which is not so.
        var facts = new (string Name, bool Holds)[]
        {
            ("on", On()), ("body", says.Body == Running), ($"status '{says.Status}'", says.Status == $"Job #{id} · Running"),
            ("held", held), ("safe", OnSafeButton()), ($"said {spoken}", spoken == 1),
        };
        var reworded = facts.All(f => f.Holds);
        // The button is let go: the click reaches the dialog, which stays open and sends nothing.
        var clicked = new TaskCompletionSource<bool>(TaskCreationOptions.RunContinuationsAsynchronously);
        void Clicked(ContentDialog sender, ContentDialogButtonClickEventArgs args) => clicked.TrySetResult(args.Cancel);
        dialog.PrimaryButtonClick += Clicked;
        new ButtonAutomationPeer((Button)Ui.FindPart(dialog, "PrimaryButton")!).Invoke();
        await Bounded(clicked.Task, "the click on the reworded question");
        var refused = await clicked.Task;
        dialog.PrimaryButtonClick -= Clicked;
        await Task.Yield();
        var dropped = refused && dialog.IsLoaded && !change.IsCompleted;
        held = Primary();
        said = Announce.Log.Count;
        var finished = Edit(started, jobs =>
        {
            var job = Of(jobs, id);
            (job["list"], job["state"], job["statusWord"], job["icon"]) = ("finished", "cancelled", "Cancelled", "stopped");
            var cancel = job["actions"]!["cancel"]!.AsObject();
            (cancel["visible"], cancel["enabled"], cancel["reason"]) = (false, false, "This job has ended.");
            cancel.Remove("confirm");
        });
        await SendAsync(finished, "the job finishes under its question");
        var ended = !dialog.IsPrimaryButtonEnabled && ConfirmDialog.Says(dialog) is { Why: "This job has ended.", Body: Running } && held && OnSafeButton()
            && Announce.Log.Skip(said).Count(m => m == "This job has ended.") == 1;
        await SendAsync(before, "the job waits again under its question");
        var back = On();

        // A read fails under the question: the state is unknown, so the button is off and says why, once. The next good read gives it back in the words of then.
        var fixture = (FixtureBackend)monitor.Backend;
        held = Primary();
        said = Announce.Log.Count;
        fixture.FailNextStatus = true;
        await Bounded(monitor.RefreshAsync(), "a read that fails under the question");
        var failure = monitor.Error ?? "";
        fixture.FailNextStatus = true;
        await Bounded(monitor.RefreshAsync(), "the next read that fails");
        var unknown = failure.Length > 0 && !dialog.IsPrimaryButtonEnabled && ConfirmDialog.Says(dialog).Why == failure && held && OnSafeButton()
            && Announce.Log.Skip(said).Count(m => m == failure) == 1;
        // The job started meanwhile.
        await SendAsync(started, "the queue answers again under the question");
        var recovered = On() && ConfirmDialog.Says(dialog).Body == Running;
        await SendAsync(before, "the job waits again after the outage");
        await SendAsync(Edit(before, jobs => Of(jobs, id)["submittedAt"] = "2030-01-01T00:00:00Z"), "another job takes its number");
        var replaced = !dialog.IsPrimaryButtonEnabled && ConfirmDialog.Says(dialog).Why == OpenQuestion.JobLeft;
        await SendAsync(Edit(before, jobs => jobs.Remove(Of(jobs, id))), "the job leaves under its question");
        var left = !dialog.IsPrimaryButtonEnabled && ConfirmDialog.Says(dialog).Why == OpenQuestion.JobLeft;
        dialog.Hide();
        await Bounded(change, "the confirmation to finish");
        return (waitingWords && reworded && dropped && ended && back && unknown && recovered && replaced && left, $"waiting {waitingWords}, started {reworded} ({string.Join(", ", facts.Select(f => $"{f.Name} {f.Holds}"))}), old press dropped {dropped}, finished {ended}, back {back}, unknown {unknown}, recovered {recovered}, replaced {replaced}, left {left}");
    }

    // The row under the pointer is drawn differently from the row at rest in each theme, by the colours themselves; in a contrast theme by the resources, which
    // only the system can switch to.
    internal static bool HoverShows(FrameworkElement row, Border card, Action<bool> pointer)
    {
        static (string Fill, string Outline) Drawn(Border card) => (((SolidColorBrush)card.Background).Color.ToString(CultureInfo.InvariantCulture), ((SolidColorBrush)card.BorderBrush).Color.ToString(CultureInfo.InvariantCulture));
        var differs = true;
        var theme = row.RequestedTheme;
        foreach (var each in new[] { ElementTheme.Light, ElementTheme.Dark })
        {
            row.RequestedTheme = each;
            row.UpdateLayout();
            var rest = Drawn(card);
            pointer(true);
            row.UpdateLayout();
            var over = Drawn(card);
            pointer(false);
            differs &= rest.Fill != over.Fill && rest.Outline != over.Outline;
        }
        row.RequestedTheme = theme;
        var contrast = ProofKit.ThemeBrush(Ui.Resources, "HighContrast", "AqRowPointerStrokeBrush");
        return differs && contrast is not null && contrast.Color != ProofKit.ThemeBrush(Ui.Resources, "HighContrast", "AqMeterOutlineBrush")!.Color;
    }

    // In a page too short for the controls and two rows, the controls scroll with the lists, and the lists still have room.
    private async Task<(bool Scrolls, string Seen)> ShortPageProofAsync()
    {
        var height = Height;
        async Task SizedAsync(double value, Func<bool> done)
        {
            Height = value;
            for (var pass = 0; pass < 50 && !done(); pass++) await Bounded(NextLayoutAsync(), "the page to be laid out at its new height");
        }
        await SizedAsync(360, () => body.Children.Contains(head));
        var inside = body.Children.Contains(head) && lists.ActualHeight >= SmallestLists;
        var seen = $"page {ActualHeight:0}, head {head.ActualHeight:0}, lists {lists.ActualHeight:0}";
        await SizedAsync(height, () => pane.Children.Contains(head));
        return (inside && pane.Children.Contains(head), seen);
    }

    // While Resume is on its way the button says so (the Mac's word), and has its help before.
    private async Task<bool> ResumingProofAsync(System.Text.Json.Nodes.JsonObject before)
    {
        var paused = System.Text.Json.Nodes.JsonNode.Parse(before.ToJsonString())!.AsObject();
        var action = paused["queue"]!["actions"]!["resume"]!.AsObject();
        (action["visible"], action["enabled"]) = (true, true);
        action.Remove("reason");
        action.Remove("confirm");
        await SendAsync(paused, "a paused queue");
        var help = AutomationProperties.GetHelpText(resume) == ResumeHelp;
        var fixture = (FixtureBackend)monitor.Backend;
        var held = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        fixture.HoldChange = held;
        new ButtonAutomationPeer(resume).Invoke();
        for (var pass = 0; pass < 50 && resume.Content is not "Resuming…"; pass++) await Bounded(NextLayoutAsync(), "Resume to say it is resuming");
        var said = resume.Content is "Resuming…";
        held.SetResult();
        for (var pass = 0; pass < 50 && (changing || resume.Content is not "Resume queue"); pass++) await Bounded(NextLayoutAsync(), "the resume to end");
        fixture.HoldChange = null;
        return help && said && resume.Content is "Resume queue";
    }

    private static Button? FindButton(DependencyObject root, string label)
    {
        for (var i = 0; i < VisualTreeHelper.GetChildrenCount(root); i++)
        {
            var child = VisualTreeHelper.GetChild(root, i);
            if (child is Button { Content: string text } button && text == label) return button;
            if (FindButton(child, label) is { } found) return found;
        }
        return null;
    }

    // Opens the row's context menu, sends a status that makes the row leave (moved to another list, or gone from the queue), waits for the
    // menu to say it closed, and says whether the keyboard is on the row the job (or its neighbour) has now.
    private async Task<bool> MenuProofAsync(JobRowView leaving, System.Text.Json.Nodes.JsonObject status, Func<JobRowView?> destination, string step)
    {
        leaving.ShowMenu();
        for (var pass = 0; pass < 50 && !leaving.MenuIsOpen; pass++) await Bounded(NextLayoutAsync(), "the menu to open: " + step);
        var opened = leaving.MenuIsOpen;
        var closed = leaving.NextMenuClosed();
        await SendAsync(status, step);
        await Bounded(closed, "the menu to close: " + step);
        await Task.Yield();
        var target = destination();
        var focused = FocusManager.GetFocusedElement(XamlRoot);
        // The old row is gone from the page (it was held until the hand-off, then released), and the menu was really open when the status came.
        return opened && !leaving.MenuIsOpen && VisualTreeHelper.GetParent(leaving) is null && target is not null && FocusIsIn(target) && !ReferenceEquals(RowContaining(focused as DependencyObject), leaving);
    }

#endif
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
        public SectionView(string title, string subtitle, string emptyTitle, string emptyMessage, string? snippet = null)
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
            // The command an agent runs, with Copy: shown only when nothing runs and nothing waits.
            SnippetText = snippet ?? "";
            SnippetRow = Ui.Row(Ui.Space(2));
            SnippetRow.Visibility = Visibility.Collapsed;
            var code = new TextBlock { Text = SnippetText, FontFamily = new FontFamily("Cascadia Mono, Consolas"), IsTextSelectionEnabled = true, VerticalAlignment = VerticalAlignment.Center };
            SnippetRow.Children.Add(new Border { Child = code, Padding = new Thickness(Ui.Space(3), Ui.Space(1), Ui.Space(3), Ui.Space(1)), CornerRadius = Ui.Radius("S"), Style = Ui.Style("AqCodeStyle") });
            CopySnippet = Ui.IconButton("\uE8C8", "Copy");
            AutomationProperties.SetName(CopySnippet, RowWords.CopyCommand);
            SnippetRow.Children.Add(CopySnippet);
            if (snippet is not null) Empty.Children.Add(SnippetRow);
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
        public StackPanel SnippetRow { get; }
        public Button CopySnippet { get; }
        public string SnippetText { get; }
        public JobListPanel Rows { get; }
        public HyperlinkButton Fold { get; }
        public List<JobRowView> Items { get; } = [];
    }
}
