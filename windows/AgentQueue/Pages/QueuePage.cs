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
/// words. Every word, tone and action state is Go's; this page only lays them out. A row has no click action yet
/// (the inspector arrives with the job detail port); its actions are trailing buttons and a context menu, as
/// ADR 0008 requires, with the Mac's labels.
/// </summary>
internal sealed class QueuePage : UserControl
{
    private const int WaitingPreview = 5;
    private static readonly AppDestination Destination = AppDestination.All[0];
    private readonly QueueMonitor monitor;
    private readonly StackPanel body = Ui.Column(Ui.Space(3));
    private readonly InfoBar notice = new() { IsClosable = true, IsOpen = false };
    private readonly string? confirmationToShow;
    private bool confirmationShown, changing, showsAllWaiting, listening;
    private int renderedRows;

    /// <summary>How many times the page has been shown, whether it is listening to the monitor now, and what it drew; the launch check reports them.</summary>
    public int Loads { get; private set; }
    public bool IsListening => listening;
    public int RenderedRows => renderedRows;
    public bool ShowsError => monitor.Error is not null || (notice.IsOpen && notice.Severity == InfoBarSeverity.Error);

    public QueuePage(QueueMonitor monitor, string? confirmationToShow)
    {
        this.monitor = monitor;
        this.confirmationToShow = confirmationToShow;
        body.Padding = new Thickness(Ui.Space(5));
        Content = new ScrollViewer { Content = body, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };
        // The window caches this page, so it listens while it is on screen and draws what it missed when it returns.
        Loaded += (_, _) =>
        {
            monitor.Changed += Rebuild;
            listening = true;
            Loads++;
            Rebuild();
        };
        Unloaded += (_, _) =>
        {
            monitor.Changed -= Rebuild;
            listening = false;
        };
    }

    private void Rebuild()
    {
        try
        {
            var focused = FocusedKey();
            body.Children.Clear();
            renderedRows = 0;
            RebuildContent();
            RestoreFocus(focused);
        }
        catch (ContractException error)
        {
            ShowNotice(InfoBarSeverity.Error, error.Message);
        }
    }

    // A redraw keeps the keyboard where it was: controls with a Tag are found again by it.
    private string? FocusedKey() => XamlRoot is null ? null : (FocusManager.GetFocusedElement(XamlRoot) as FrameworkElement)?.Tag as string;

    private void RestoreFocus(string? key)
    {
        if (key is null) return;
        var found = Find(body, key);
        _ = found?.Focus(FocusState.Programmatic);
    }

    private static Control? Find(DependencyObject root, string key)
    {
        for (var i = 0; i < VisualTreeHelper.GetChildrenCount(root); i++)
        {
            var child = VisualTreeHelper.GetChild(root, i);
            if (child is Control { Tag: string tag } control && tag == key) return control;
            if (Find(child, key) is { } nested) return nested;
        }
        return null;
    }

    private void RebuildContent()
    {
        var snapshot = monitor.Latest;
        var refresh = Ui.Named(new Button { Content = "Refresh", Tag = "refresh" }, "Refresh the queue");
        refresh.Click += (_, _) => Fault.Run(monitor.RefreshAsync);
        body.Children.Add(PageScaffold.Header(Destination, refresh));
        body.Children.Add(notice);
        if (monitor.Error is { } error)
        {
            body.Children.Add(new InfoBar
            {
                Severity = InfoBarSeverity.Error,
                IsOpen = true,
                IsClosable = false,
                Title = snapshot is null ? "Cannot load the queue" : "Showing the last received queue. Actions are disabled.",
                Message = error,
            });
        }
        if (snapshot is null)
        {
            var waiting = Ui.Column(Ui.Space(2));
            waiting.Children.Add(Ui.Text(monitor.HasOutcome ? "Cannot load the queue" : "Connecting to queue", "SubtitleTextBlockStyle"));
            waiting.Children.Add(Ui.Secondary("Use Refresh to reconnect to agent-heavy.", caption: false));
            body.Children.Add(waiting);
            return;
        }

        var actionsEnabled = monitor.Error is null && !changing;
        body.Children.Add(Summary(snapshot.Queue, actionsEnabled));
        if (snapshot.Queue.PausedText is { Length: > 0 } paused)
            body.Children.Add(new InfoBar { Severity = InfoBarSeverity.Warning, IsOpen = true, IsClosable = false, Message = paused });
        if (snapshot.Queue.DrainError is { Length: > 0 } drainError) body.Children.Add(DrainErrorBar(drainError, snapshot.Queue.Actions?.Undrain, actionsEnabled));

        var running = snapshot.Jobs.Where(j => j.List == JobList.Running).ToList();
        var waitingJobs = snapshot.Jobs.Where(j => j.List == JobList.Waiting).ToList();
        var finished = snapshot.Jobs.Where(j => j.List == JobList.Finished).ToList();
        var paused2 = snapshot.Queue.Status == "paused";

        Section("Running", "", running, actionsEnabled,
            paused2 ? "Queue paused" : "Nothing running",
            paused2 ? "Resume the queue to start waiting jobs."
                : waitingJobs.Count == 0 ? "Agents add heavy commands by running them through the queue: agent-heavy run -- <command>"
                : "Waiting jobs start when the queue has room.");
        Section("Waiting", "In start order", waitingJobs, actionsEnabled, "Nothing waiting", "Jobs wait here while the queue is full or paused.");
        Section("Finished", "Newest first", finished, actionsEnabled, "Nothing finished yet", "Jobs appear here with their outcome once they end.");
        ShowRequestedConfirmation(snapshot);
    }

    private Grid Summary(QueueSummary queue, bool actionsEnabled)
    {
        var grid = new Grid { ColumnSpacing = Ui.Space(3) };
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var line = Ui.Row(Ui.Space(2));
        line.Children.Add(Ui.Text(queue.StatusWord, tone: Ui.ToneStyle(queue.Tone, strong: true)));
        line.Children.Add(Ui.Secondary(queue.ActiveText, caption: false));
        grid.Children.Add(line);
        if (queue.Actions?.Resume is { Visible: true } resume)
        {
            var button = Ui.Named(new Button { Content = "Resume queue", IsEnabled = actionsEnabled && resume.Enabled, Style = Ui.Style("AccentButtonStyle"), Tag = "resume" }, "Resume queue");
            ReasonFor(button, resume);
            button.Click += (_, _) => Fault.Run(() => ChangeAsync(QueueCommand.Resume, resume));
            Grid.SetColumn(button, 1);
            grid.Children.Add(button);
        }
        return grid;
    }

    private InfoBar DrainErrorBar(string message, ActionState? undrain, bool actionsEnabled)
    {
        var bar = new InfoBar { Severity = InfoBarSeverity.Error, IsOpen = true, IsClosable = false, Message = message };
        if (undrain is { Visible: true })
        {
            var button = Ui.Named(new Button { Content = "Stop draining", IsEnabled = actionsEnabled && undrain.Enabled, Tag = "undrain" }, "Stop draining");
            ReasonFor(button, undrain);
            button.Click += (_, _) => Fault.Run(() => ChangeAsync(QueueCommand.UndrainKeepPaused, undrain));
            bar.ActionButton = button;
        }
        return bar;
    }

    // Go's reason a visible action is unavailable. A disabled button takes no focus and shows no tooltip, so the
    // reason is also its help text, and the row prints it where it can be read.
    private static void ReasonFor(Button button, ActionState state)
    {
        if (!state.Enabled && state.Reason is { Length: > 0 } reason)
        {
            AutomationProperties.SetHelpText(button, reason);
            ToolTipService.SetToolTip(button, reason);
        }
    }

    private void Section(string title, string subtitle, List<Job> jobs, bool actionsEnabled, string emptyTitle, string emptyMessage)
    {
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
        var count = Ui.Secondary(jobs.Count.ToString(CultureInfo.InvariantCulture));
        Grid.SetColumn(count, 2);
        header.Children.Add(count);
        body.Children.Add(header);
        if (jobs.Count == 0)
        {
            var empty = Ui.Column(Ui.Space(1));
            empty.Children.Add(Ui.Text(emptyTitle, "BodyStrongTextBlockStyle"));
            empty.Children.Add(Ui.Secondary(emptyMessage, caption: false));
            body.Children.Add(empty);
            return;
        }
        // Past a few waiting jobs the rest fold away, so Finished and its failures stay in reach (the Mac's rule).
        var shown = title == "Waiting" && !showsAllWaiting ? jobs.Take(WaitingPreview) : jobs;
        foreach (var job in shown)
        {
            body.Children.Add(JobRow(job, actionsEnabled));
            renderedRows++;
        }
        if (title == "Waiting" && jobs.Count > WaitingPreview)
        {
            var fold = new HyperlinkButton { Content = showsAllWaiting ? Words.ShowFewer : Words.MoreWaiting(jobs.Count - WaitingPreview), Tag = "fold" };
            fold.Click += (_, _) =>
            {
                showsAllWaiting = !showsAllWaiting;
                Rebuild();
            };
            body.Children.Add(fold);
        }
    }

    private Border JobRow(Job job, bool actionsEnabled)
    {
        var grid = new Grid { ColumnSpacing = Ui.Space(3) };
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(Ui.Space(5)) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });

        // The position of a waiting job, else the state's glyph; the status word carries the state, never the color alone.
        UIElement lead = job.List == JobList.Waiting && job.QueuePosition is { } position
            ? Ui.Named(Ui.Secondary(position.ToString(CultureInfo.InvariantCulture), caption: false), $"Position {position}")
            : Glyph(job);
        grid.Children.Add(lead);

        var text = Ui.Column(Ui.Space(1));
        text.Children.Add(Ui.Text(job.Title, "BodyStrongTextBlockStyle"));
        text.Children.Add(DetailLine(job));
        if (job.Tags.Count > 0) text.Children.Add(Tags(job));
        foreach (var (label, state) in RowActions(job))
        {
            if (state is { Visible: true, Enabled: false, Reason: { Length: > 0 } reason }) text.Children.Add(Ui.Secondary($"{label}: {reason}"));
        }
        Grid.SetColumn(text, 1);
        grid.Children.Add(text);

        var buttons = Ui.Row(Ui.Space(2));
        buttons.VerticalAlignment = VerticalAlignment.Center;
        AddButton(buttons, job, "next", "Run next", job.Actions.Next, actionsEnabled, destructive: false);
        AddButton(buttons, job, "start", "Start now", job.Actions.Start, actionsEnabled, destructive: false);
        AddButton(buttons, job, "cancel", "Cancel", job.Actions.Cancel, actionsEnabled, destructive: true);
        Grid.SetColumn(buttons, 2);
        grid.Children.Add(buttons);

        return new Border
        {
            Child = grid,
            Padding = new Thickness(Ui.Space(3)),
            CornerRadius = Ui.Radius("M"),
            BorderThickness = new Thickness(1),
            Background = (Brush)Ui.Resources["CardBackgroundFillColorDefaultBrush"],
            BorderBrush = (Brush)Ui.Resources["CardStrokeColorDefaultBrush"],
            ContextFlyout = RowMenu(job, actionsEnabled),
        };
    }

    private static TextBlock Glyph(Job job)
    {
        var glyph = job.Icon switch
        {
            JobIcon.Running => "\uE768",
            JobIcon.Paused => "\uE769",
            JobIcon.Waiting => "\uE916",
            JobIcon.Failed => "\uE783",
            JobIcon.Succeeded => "\uE73E",
            JobIcon.Stopped => "\uE711",
            _ => throw new ContractException($"The queue sent the icon {job.Icon}, which the page cannot draw."),
        };
        var block = new TextBlock { Text = glyph, FontFamily = new FontFamily("Segoe Fluent Icons"), Style = Ui.ToneStyle(job.Tone), VerticalAlignment = VerticalAlignment.Top };
        AutomationProperties.SetAccessibilityView(block, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Raw);
        return block;
    }

    // What the Mac's detail line says per section: the elapsed time and memory against the estimate for a running
    // job, why a waiting job waits, and the outcome with how long it ran and when it finished.
    private static StackPanel DetailLine(Job job)
    {
        var line = Ui.Row(Ui.Space(1));
        var prediction = job.Resources?.Prediction;
        void Plain(string text) => line.Children.Add(Ui.Secondary(text));
        void Word() => line.Children.Add(Ui.Text(job.StatusWord, tone: Ui.ToneStyle(job.Tone)));
        switch (job.List)
        {
            case JobList.Running:
                var word = job.State != "running";
                if (word) Word();
                if (Parse(job.StartedAt) is { } start)
                {
                    if (word) Plain("·");
                    var elapsed = Math.Max(0, (DateTimeOffset.Now - start).TotalSeconds);
                    if (prediction?.DurationSeconds is { } expected && elapsed > expected)
                        line.Children.Add(Ui.Text($"{Words.Duration(elapsed)}, over ~{Words.Duration(expected)}", tone: Ui.ToneStyle(Tone.Caution)));
                    else
                        Plain(Words.Duration(elapsed) + (prediction?.DurationSeconds is { } of ? $" of ~{Words.Duration(of)}" : ""));
                }
                if (job.Resources?.Observed is { } observed)
                {
                    if (word || job.StartedAt is not null) Plain("·");
                    Plain(Words.Gibibytes(observed.MemoryBytes) + (prediction is null ? "" : $" of est. {Words.Gibibytes(prediction.MemoryBytes)}"));
                }
                break;
            case JobList.Waiting:
                Word();
                Plain(job.WaitInline ? job.WaitDetail : "· " + job.WaitDetail);
                if (prediction is not null) Plain($"· est. {Words.Gibibytes(prediction.MemoryBytes)}");
                break;
            default:
                Word();
                if (Parse(job.StartedAt) is { } began && Parse(job.FinishedAt) is { } ended) Plain($"· ran {Words.Duration(Math.Max(0, (ended - began).TotalSeconds))}");
                if (Parse(job.FinishedAt) is { } at)
                {
                    var local = at.ToLocalTime();
                    Plain("· finished " + (local.Date == DateTime.Today ? local.ToString("t", CultureInfo.CurrentCulture) : local.ToString("d MMM, t", CultureInfo.CurrentCulture)));
                }
                break;
        }
        return line;
    }

    private static DateTimeOffset? Parse(string? text) =>
        text is not null && DateTimeOffset.TryParse(text, CultureInfo.InvariantCulture, DateTimeStyles.None, out var value) ? value : null;

    private static StackPanel Tags(Job job)
    {
        var tags = Ui.Row(Ui.Space(1));
        foreach (var tag in job.Tags)
        {
            var label = Ui.Text(tag.Text);
            label.FontSize = 12;
            label.Foreground = (Brush)Ui.Resources[tag.Accent ? "TextOnAccentFillColorPrimaryBrush" : "TextFillColorPrimaryBrush"];
            tags.Children.Add(new Border
            {
                Child = label,
                Padding = new Thickness(Ui.Space(2), 2, Ui.Space(2), 2),
                CornerRadius = Ui.Radius("S"),
                Background = (Brush)Ui.Resources[tag.Accent ? "AccentFillColorDefaultBrush" : "ControlFillColorDefaultBrush"],
            });
        }
        return tags;
    }

    private static IEnumerable<(string Label, ActionState State)> RowActions(Job job) =>
    [
        ("Run next", job.Actions.Next),
        ("Move to end", job.Actions.Last),
        ("Start now…", job.Actions.Start),
        ("Cancel job…", job.Actions.Cancel),
    ];

    // The Mac's row context menu (a right click, Shift+F10 or the Menu key): every visible action, its confirmation words intact.
    private MenuFlyout RowMenu(Job job, bool actionsEnabled)
    {
        var menu = new MenuFlyout();
        foreach (var (label, state, name, destructive) in new[]
        {
            ("Run next", job.Actions.Next, "next", false),
            ("Move to end", job.Actions.Last, "last", false),
            ("Start now…", job.Actions.Start, "start", false),
            ("Cancel job…", job.Actions.Cancel, "cancel", true),
        })
        {
            if (!state.Visible) continue;
            var item = new MenuFlyoutItem { Text = label, IsEnabled = actionsEnabled && state.Enabled };
            item.Click += (_, _) => Fault.Run(() => ChangeAsync(QueueCommand.JobAction(name, job.Id), state, destructive));
            menu.Items.Add(item);
        }
        return menu;
    }

    // Visibility, enablement, the reason and the confirmation all come from Go; the page offers nothing else.
    // There is no Pause: a running job cannot be paused on Windows (spec section 4).
    private void AddButton(StackPanel into, Job job, string name, string label, ActionState state, bool actionsEnabled, bool destructive)
    {
        if (!state.Visible) return;
        var button = Ui.Named(new Button { Content = label, IsEnabled = actionsEnabled && state.Enabled, Tag = $"{job.Id}:{name}" }, $"{label}, job {job.Id}");
        if (destructive) Ui.MakeDestructive(button);
        ReasonFor(button, state);
        button.Click += (_, _) => Fault.Run(() => ChangeAsync(QueueCommand.JobAction(name, job.Id), state, destructive));
        into.Children.Add(button);
    }

    private async Task ChangeAsync(QueueCommand command, ActionState state, bool destructive = false)
    {
        if (changing) return;
        if (state.Confirm is { } confirm && !await ConfirmAsync(confirm, destructive)) return;
        changing = true;
        Rebuild(); // the buttons are disabled while a change runs, so it cannot be sent twice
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
        Rebuild();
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
}
