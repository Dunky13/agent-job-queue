using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Media;

namespace AgentQueue.Pages;

/// <summary>
/// The Queue page: the queue's status word and counts, then Running, Waiting and Finished, in the Mac's order and
/// words. Every word, tone and action state is Go's; this page only lays them out. A row has no click action yet
/// (the inspector arrives with the job detail port); actions are trailing buttons, as ADR 0008 requires.
/// </summary>
internal sealed class QueuePage : UserControl
{
    private static readonly AppDestination Destination = AppDestination.All[0];
    private readonly QueueMonitor monitor;
    private readonly StackPanel body = Ui.Column(Ui.Space(3));
    private readonly InfoBar notice = new() { IsClosable = true, IsOpen = false };
    private bool confirmationShown;
    private readonly string? confirmationToShow;

    public QueuePage(QueueMonitor monitor, string? confirmationToShow)
    {
        this.monitor = monitor;
        this.confirmationToShow = confirmationToShow;
        body.Padding = new Thickness(Ui.Space(5));
        body.Children.Add(notice);
        Content = new ScrollViewer { Content = body, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };
        monitor.Changed += Rebuild;
        Unloaded += (_, _) => monitor.Changed -= Rebuild;
        Rebuild();
    }

    private void Rebuild()
    {
        try
        {
            RebuildContent();
        }
        catch (ContractException error)
        {
            ShowNotice(InfoBarSeverity.Error, error.Message);
        }
    }

    private void RebuildContent()
    {
        while (body.Children.Count > 1) body.Children.RemoveAt(body.Children.Count - 1);
        var snapshot = monitor.Latest;
        var refresh = Ui.Named(new Button { Content = "Refresh", IsEnabled = !monitor.IsReading }, "Refresh the queue");
        refresh.Click += async (_, _) => await monitor.RefreshAsync();
        body.Children.Add(PageScaffold.Header(Destination, refresh));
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
            waiting.Children.Add(Ui.Text(monitor.IsReading ? "Connecting to queue" : "Cannot load the queue", "SubtitleTextBlockStyle"));
            waiting.Children.Add(Ui.Secondary("Use Refresh to reconnect to agent-heavy.", caption: false));
            body.Children.Add(waiting);
            return;
        }

        var actionsEnabled = monitor.Error is null;
        body.Children.Add(Summary(snapshot.Queue, actionsEnabled));
        if (snapshot.Queue.PausedText is { Length: > 0 } paused)
            body.Children.Add(new InfoBar { Severity = InfoBarSeverity.Warning, IsOpen = true, IsClosable = false, Message = paused });
        if (snapshot.Queue.DrainError is { Length: > 0 } drainError)
            body.Children.Add(new InfoBar { Severity = InfoBarSeverity.Error, IsOpen = true, IsClosable = false, Message = drainError });

        var running = snapshot.Jobs.Where(j => j.List == "running").ToList();
        var waitingJobs = snapshot.Jobs.Where(j => j.List == "waiting").ToList();
        var finished = snapshot.Jobs.Where(j => j.List == "finished").ToList();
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

    private UIElement Summary(QueueSummary queue, bool actionsEnabled)
    {
        var grid = new Grid { ColumnSpacing = Ui.Space(3) };
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var line = Ui.Row(Ui.Space(2));
        var word = Ui.Text(queue.StatusWord, "BodyStrongTextBlockStyle", Ui.ToneStyle(queue.Tone));
        line.Children.Add(word);
        line.Children.Add(Ui.Secondary(queue.ActiveText, caption: false));
        grid.Children.Add(line);
        if (queue.Actions?.Resume is { Visible: true } resume)
        {
            var button = Ui.Named(new Button { Content = "Resume queue", IsEnabled = actionsEnabled && resume.Enabled, Style = Ui.Style("AccentButtonStyle") }, "Resume queue");
            ToolTipService.SetToolTip(button, resume.Enabled ? null : resume.Reason);
            button.Click += async (_, _) => await ChangeAsync(QueueCommand.Resume, resume);
            Grid.SetColumn(button, 1);
            grid.Children.Add(button);
        }
        return grid;
    }

    private void Section(string title, string subtitle, List<Job> jobs, bool actionsEnabled, string emptyTitle, string emptyMessage)
    {
        var header = new Grid { ColumnSpacing = Ui.Space(2), Margin = new Thickness(0, Ui.Space(3), 0, 0) };
        header.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        header.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        header.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var heading = Ui.Text(title, "BodyStrongTextBlockStyle");
        Microsoft.UI.Xaml.Automation.AutomationProperties.SetHeadingLevel(heading, Microsoft.UI.Xaml.Automation.Peers.AutomationHeadingLevel.Level2);
        header.Children.Add(heading);
        var sub = Ui.Secondary(subtitle);
        Grid.SetColumn(sub, 1);
        header.Children.Add(sub);
        var count = Ui.Secondary(jobs.Count.ToString(System.Globalization.CultureInfo.InvariantCulture));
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
        foreach (var job in jobs) body.Children.Add(JobRow(job, actionsEnabled));
    }

    private UIElement JobRow(Job job, bool actionsEnabled)
    {
        var grid = new Grid { ColumnSpacing = Ui.Space(3), MinHeight = 48 };
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });

        var text = Ui.Column(2);
        var title = job.QueuePosition is { } position ? $"{position}. {job.Title}" : job.Title;
        text.Children.Add(Ui.Text(title, "BodyStrongTextBlockStyle"));
        var detail = string.Join(" · ", new[] { job.Project, job.Branch, job.WaitInline ? job.WaitDetail : job.PhaseText }.Where(s => s.Length > 0));
        if (detail.Length > 0) text.Children.Add(Ui.Secondary(detail));
        grid.Children.Add(text);

        var word = Ui.Text(job.StatusWord, "BodyStrongTextBlockStyle", Ui.ToneStyle(job.Tone));
        word.VerticalAlignment = VerticalAlignment.Center;
        Grid.SetColumn(word, 1);
        grid.Children.Add(word);

        var buttons = Ui.Row(Ui.Space(2));
        buttons.VerticalAlignment = VerticalAlignment.Center;
        AddAction(buttons, job, "next", "Run next", job.Actions.Next, actionsEnabled, destructive: false);
        AddAction(buttons, job, "last", "Move to end", job.Actions.Last, actionsEnabled, destructive: false);
        AddAction(buttons, job, "start", "Start now…", job.Actions.Start, actionsEnabled, destructive: false);
        AddAction(buttons, job, "cancel", "Cancel job…", job.Actions.Cancel, actionsEnabled, destructive: true);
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
        };
    }

    // Visibility, enablement, the reason and the confirmation all come from Go; the page offers nothing else.
    // There is no Pause: a running job cannot be paused on Windows (spec section 4).
    private void AddAction(StackPanel into, Job job, string name, string label, ActionState state, bool actionsEnabled, bool destructive)
    {
        if (!state.Visible) return;
        var button = Ui.Named(new Button { Content = label, IsEnabled = actionsEnabled && state.Enabled }, $"{label.TrimEnd('…')}, job {job.Id}");
        if (destructive) button.Style = Ui.Style("AqDestructiveButtonStyle");
        if (!state.Enabled && state.Reason is { Length: > 0 }) ToolTipService.SetToolTip(button, state.Reason);
        button.Click += async (_, _) => await ChangeAsync(QueueCommand.JobAction(name, job.Id), state, destructive);
        into.Children.Add(button);
    }

    private async Task ChangeAsync(QueueCommand command, ActionState state, bool destructive = false)
    {
        if (state.Confirm is { } confirm && !await ConfirmAsync(confirm, destructive)) return;
        try
        {
            ShowNotice(InfoBarSeverity.Success, await monitor.Backend.ChangeAsync(command, CancellationToken.None));
        }
        catch (Exception error) when (error is ClientException or ContractException)
        {
            ShowNotice(InfoBarSeverity.Error, error.Message);
        }
        await monitor.RefreshAsync();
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
        if (destructive) dialog.PrimaryButtonStyle = Ui.Style("AqDestructiveButtonStyle");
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
