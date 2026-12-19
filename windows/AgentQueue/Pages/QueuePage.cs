using System.Collections.ObjectModel;
using System.Globalization;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;

namespace AgentQueue.Pages;

/// <summary>
/// The Queue page: the queue's status word and counts, then Running, Waiting and Finished, in the Mac's order and
/// words. Every word, tone and action state is Go's; this page only lays them out. The page is built once and
/// updated in place: each section is a <see cref="ListView"/> over an observable collection of row views keyed by
/// job, so a status update changes the rows' text and buttons and never replaces a row, and the keyboard and
/// Narrator keep their place. A row has no click action yet (the inspector arrives with the job detail port); its
/// actions are trailing buttons and a context menu, as ADR 0008 requires, with the Mac's labels.
/// </summary>
internal sealed class QueuePage : UserControl
{
    private const int WaitingPreview = 5;
    private static readonly AppDestination Destination = AppDestination.All[0];

    private readonly QueueMonitor monitor;
    private readonly string? confirmationToShow;
    private readonly StackPanel body = Ui.Column(Ui.Space(3));
    private readonly InfoBar notice = new() { IsClosable = true, IsOpen = false };
    private readonly InfoBar errorBar = new() { Severity = InfoBarSeverity.Error, IsClosable = false };
    private readonly StackPanel connecting = Ui.Column(Ui.Space(2));
    private readonly TextBlock connectingTitle = Ui.Text("Connecting to queue", "SubtitleTextBlockStyle");
    private readonly Grid summary = new() { ColumnSpacing = Ui.Space(3) };
    private readonly TextBlock statusWord = Ui.Text("");
    private readonly TextBlock activeText = Ui.Secondary("", caption: false);
    private readonly Button resume;
    private readonly InfoBar pausedBar = new() { Severity = InfoBarSeverity.Warning, IsClosable = false };
    private readonly InfoBar drainBar = new() { Severity = InfoBarSeverity.Error, IsClosable = false };
    private readonly Button stopDraining;
    private readonly SectionView running, waiting, finished;
    private readonly Dictionary<(JobList List, int Id), JobRowView> rows = [];
    private ActionState? resumeState, undrainState;
    private Tone shownTone;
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

        var refresh = Ui.Named(new Button { Content = "Refresh" }, "Refresh the queue");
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
        foreach (UIElement item in new UIElement[] { PageScaffold.Header(Destination, refresh), notice, errorBar, connecting, summary, pausedBar, drainBar, running.Root, waiting.Root, finished.Root })
            body.Children.Add(item);
        Content = new ScrollViewer { Content = body, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };

        // The window caches this page, so it listens while it is on screen and draws what it missed when it returns.
        Loaded += (_, _) =>
        {
            monitor.Changed += Apply;
            listening = true;
            Loads++;
            Apply();
        };
        Unloaded += (_, _) =>
        {
            monitor.Changed -= Apply;
            listening = false;
        };
    }

    /// <summary>How many times the page has been shown, whether it is listening to the monitor now, and what it drew; the launch check reports them.</summary>
    public int Loads { get; private set; }
    public bool IsListening => listening;
    public int RenderedRows => running.Items.Count + waiting.Items.Count + finished.Items.Count;
    public bool ShowsError => monitor.Error is not null || (notice.IsOpen && notice.Severity == InfoBarSeverity.Error);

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
        errorBar.IsOpen = monitor.Error is not null;
        errorBar.Title = snapshot is null ? "Cannot load the queue" : "Showing the last received queue. Actions are disabled.";
        errorBar.Message = monitor.Error ?? "";
        connectingTitle.Text = monitor.HasOutcome ? "Cannot load the queue" : "Connecting to queue";
        var show = snapshot is null ? Visibility.Collapsed : Visibility.Visible;
        connecting.Visibility = snapshot is null ? Visibility.Visible : Visibility.Collapsed;
        foreach (UIElement item in new UIElement[] { summary, running.Root, waiting.Root, finished.Root }) item.Visibility = show;
        if (snapshot is null)
        {
            pausedBar.IsOpen = drainBar.IsOpen = false;
            return;
        }

        var enabled = monitor.Error is null && !changing;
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
        pausedBar.IsOpen = queue.PausedText is { Length: > 0 };
        pausedBar.Message = queue.PausedText ?? "";
        undrainState = queue.Actions?.Undrain;
        drainBar.IsOpen = queue.DrainError is { Length: > 0 };
        drainBar.Message = queue.DrainError ?? "";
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
        section.List.Visibility = jobs.Count == 0 ? Visibility.Collapsed : Visibility.Visible;
        var wanted = jobs.Select(j => j.Id).ToHashSet();
        for (var i = section.Items.Count - 1; i >= 0; i--)
        {
            if (wanted.Contains(section.Items[i].Job.Id)) continue;
            rows.Remove((list, section.Items[i].Job.Id));
            section.Items.RemoveAt(i);
        }
        for (var i = 0; i < jobs.Count; i++)
        {
            var job = jobs[i];
            if (!rows.TryGetValue((list, job.Id), out var row)) rows[(list, job.Id)] = row = new JobRowView(RequestChangeAsync);
            row.Update(job, enabled);
            var at = section.Items.IndexOf(row);
            if (at == i) continue;
            if (at < 0) section.Items.Insert(i, row);
            else section.Items.Move(at, i);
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
        ChangeAsync(QueueCommand.JobAction(name, job.Id), state, destructive);

    private async Task ChangeAsync(QueueCommand command, ActionState state, bool destructive = false)
    {
        if (changing) return;
        if (state.Confirm is { } confirm && !await ConfirmAsync(confirm, destructive)) return;
        changing = true;
        Apply(); // the buttons are disabled while a change runs, so it cannot be sent twice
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
    }

    private ContentDialog Dialog(Confirm confirm, bool destructive)
    {
        var dialog = new ContentDialog
        {
            XamlRoot = XamlRoot,
            Title = confirm.Title,
            Content = Ui.Text(confirm.Body),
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

    private async Task<bool> ConfirmAsync(Confirm confirm, bool destructive) =>
        await Dialog(confirm, destructive).ShowAsync() == ContentDialogResult.Primary;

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
                _ = Dialog(confirm, confirmationToShow == "cancel").ShowAsync();
                return;
            }
        }
    }

    private void ShowNotice(InfoBarSeverity severity, string message)
    {
        notice.Severity = severity;
        notice.Message = message;
        notice.IsOpen = true;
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

            // The page scrolls, not the list; each list is the semantic container Narrator reads as "item x of y".
            var container = new Style(typeof(ListViewItem));
            container.Setters.Add(new Setter(Control.PaddingProperty, new Thickness(0)));
            container.Setters.Add(new Setter(Control.MinHeightProperty, 0d));
            container.Setters.Add(new Setter(Control.HorizontalContentAlignmentProperty, HorizontalAlignment.Stretch));
            container.Setters.Add(new Setter(FrameworkElement.MarginProperty, new Thickness(0, 0, 0, Ui.Space(2))));
            List = new ListView
            {
                SelectionMode = ListViewSelectionMode.None,
                IsItemClickEnabled = false,
                ItemsSource = Items,
                ItemContainerStyle = container,
            };
            ScrollViewer.SetVerticalScrollMode(List, ScrollMode.Disabled);
            ScrollViewer.SetVerticalScrollBarVisibility(List, ScrollBarVisibility.Disabled);
            AutomationProperties.SetName(List, title + " jobs");
            Root.Children.Add(List);

            Fold = new HyperlinkButton { Visibility = Visibility.Collapsed };
            Root.Children.Add(Fold);
        }

        public StackPanel Root { get; }
        public TextBlock Count { get; }
        public TextBlock EmptyTitle { get; }
        public TextBlock EmptyMessage { get; }
        public StackPanel Empty { get; }
        public ListView List { get; }
        public HyperlinkButton Fold { get; }
        public ObservableCollection<JobRowView> Items { get; } = [];
    }
}
