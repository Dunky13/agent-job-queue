using System.Globalization;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Pages;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;
using Microsoft.UI.Xaml.Media;
using MarkPath = Microsoft.UI.Xaml.Shapes.Path;
using Windows.Foundation;

namespace AgentQueue.Flyouts;

/// <summary>What the panel's parts ask of the app: the Mac's panel opens the window, Settings, a job, the queue's page or System, and retries the helpers.</summary>
internal sealed record PanelActions(Action OpenWindow, Action Settings, Action<int> OpenJob, Action OpenQueue, Action OpenSystem, Action Retry);

/// <summary>
/// What the quick panel shows, drawn from a <see cref="PanelModel"/> and the status behind it: the Mac's menu bar panel (<c>MenuBarPanelView</c>) in the same order, the
/// mark, the name and the gear to Settings, the status pill and the scheduler's notes, the host meters, the queue's banners (a failed read, paused with Resume, a drain
/// with Stop draining), up to five running jobs, the waiting and failed counts, and Open Agent Queue. It decides nothing: every word, count and tone is Go's, and
/// Resume and Stop draining go through the same <see cref="QueueCommand"/> and confirmation as on the Queue page.
/// </summary>
internal sealed partial class PanelView : UserControl
{
    private readonly QueueMonitor monitor;
    private readonly PanelActions actions;
    private readonly Grid layout = new();
    private readonly TextBlock title = Ui.Text(PanelWords.Title, "BodyStrongTextBlockStyle");
    private readonly List<MarkPath> markPaths = [];
    private readonly Button settings;
    private readonly InfoBar startup = new() { IsClosable = false, IsOpen = false, Visibility = Visibility.Collapsed };
    private readonly Button retry;
    private readonly Border pill = new() { Style = Ui.Style("AqChipStyle"), CornerRadius = Ui.Radius("M"), HorizontalAlignment = HorizontalAlignment.Left, Padding = new Thickness(Ui.Space(2), Ui.Space(1) / 2, Ui.Space(2), Ui.Space(1) / 2) };
    private readonly TextBlock dot = new() { Text = "\u25CF", FontSize = 10, VerticalAlignment = VerticalAlignment.Center };
    private readonly TextBlock word = Ui.Text(""), active = Ui.Secondary("");
    private readonly HyperlinkButton notes = new() { Visibility = Visibility.Collapsed, Padding = new Thickness(Ui.Space(1), 0, Ui.Space(1), 0), MinHeight = 0 };
    private readonly TextBlock notesText = new() { TextWrapping = TextWrapping.NoWrap, Style = Ui.ToneStyle(Tone.Caution, strong: true) };
    private readonly HostMetersView meters = new();
    private readonly InfoBar failure = new() { Severity = InfoBarSeverity.Warning, IsClosable = false, IsOpen = false, Visibility = Visibility.Collapsed };
    private readonly InfoBar paused = new() { Severity = InfoBarSeverity.Warning, IsClosable = false, IsOpen = false, Visibility = Visibility.Collapsed };
    private readonly InfoBar draining = new() { Severity = InfoBarSeverity.Informational, IsClosable = false, IsOpen = false, Visibility = Visibility.Collapsed };
    private readonly Button resume, stopDraining;
    private readonly TextBlock legacy = Ui.Secondary("The shared job slot has no valid owner record, so jobs cannot start. Inspect it before clearing anything.", caption: false);
    private readonly StackPanel empty = Ui.Column(Ui.Space(1));
    private readonly Button copy;
    private readonly StackPanel runningSection = Ui.Column(Ui.Space(1));
    private readonly TextBlock runningCount = Ui.Secondary("");
    private readonly ListView jobs = Ui.Named(new ListView(), "Running jobs");
    private readonly TextBlock more = Ui.Secondary("");
    private readonly ListView counts = Ui.Named(new ListView(), "Waiting and failed jobs");
    private readonly ListViewItem waitingItem = new(), failedItem = new();
    private readonly TextBlock waitingText = Ui.Text(""), failedText = Ui.Text("");
    private readonly StackPanel notice = Ui.Row(Ui.Space(2));
    private readonly TextBlock noticeText = Ui.Secondary("");
    private readonly Button open;
    private ActionState? resumeState, undrainState;
    private bool changing;
    private PanelModel? shown;

    public PanelView(QueueMonitor monitor, PanelActions actions)
    {
        this.monitor = monitor;
        this.actions = actions;
        AutomationProperties.SetName(this, PanelWords.Title);

        settings = Ui.Named(new Button { Content = new FontIcon { Glyph = "\uE713", FontSize = 14 }, Padding = new Thickness(Ui.Space(2)) }, PanelWords.Settings);
        ToolTipService.SetToolTip(settings, PanelWords.Settings);
        settings.Click += (_, _) => actions.Settings();
        retry = Ui.Named(new Button { Content = "Retry" }, "Retry");
        retry.Click += (_, _) => actions.Retry();
        startup.ActionButton = retry;
        resume = Ui.Named(new Button { Content = "Resume", Style = Ui.Style("AccentButtonStyle"), Visibility = Visibility.Collapsed }, "Resume queue");
        resume.Click += (_, _) => Fault.Run(() => ChangeAsync(QueueCommand.Resume, resumeState));
        stopDraining = Ui.Named(new Button { Content = "Stop draining", Visibility = Visibility.Collapsed }, "Stop draining");
        stopDraining.Click += (_, _) => Fault.Run(() => ChangeAsync(QueueCommand.UndrainKeepPaused, undrainState));
        paused.ActionButton = resume;
        draining.ActionButton = stopDraining;
        open = Ui.Named(new Button { Content = CommandWords.OpenWindow, Style = Ui.Style("AccentButtonStyle") }, CommandWords.OpenWindow);
        open.Click += (_, _) => actions.OpenWindow();

        // The header: the mark, the name and the gear.
        var header = new Grid { ColumnSpacing = Ui.Space(2) };
        header.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        header.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        header.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var mark = BuildMark();
        AutomationProperties.SetAccessibilityView(mark, AccessibilityView.Raw);
        header.Children.Add(mark);
        title.VerticalAlignment = VerticalAlignment.Center;
        Grid.SetColumn(title, 1);
        header.Children.Add(title);
        Grid.SetColumn(settings, 2);
        header.Children.Add(settings);

        // The status pill: the queue's dot and word and Go's count line, with the scheduler's notes beside it as the one button that opens System.
        AutomationProperties.SetAccessibilityView(dot, AccessibilityView.Raw);
        var pillRow = Ui.Row(Ui.Space(2));
        pillRow.VerticalAlignment = VerticalAlignment.Center;
        pillRow.Children.Add(dot);
        pillRow.Children.Add(word);
        pillRow.Children.Add(active);
        pill.Child = pillRow;
        var notesContent = Ui.Row(Ui.Space(1));
        notesContent.Children.Add(notesText);
        notesContent.Children.Add(new TextBlock { Text = "\uE76C", FontFamily = Ui.Symbols, FontSize = 10, VerticalAlignment = VerticalAlignment.Center, Style = Ui.ToneStyle(Tone.Caution, strong: true) });
        notes.Content = notesContent;
        notes.Click += (_, _) => actions.OpenSystem();
        var status = new FlowPanel { Spacing = Ui.Space(2) };
        status.Children.Add(pill);
        status.Children.Add(notes);

        var top = Ui.Column(Ui.Space(2));
        top.Padding = new Thickness(Ui.Space(4), Ui.Space(3), Ui.Space(4), Ui.Space(2));
        foreach (UIElement item in new UIElement[] { header, startup, status, meters }) top.Children.Add(item);

        // The empty state and the running jobs.
        empty.Children.Add(Ui.Text(RowWords.Idle.Title, "BodyStrongTextBlockStyle"));
        empty.Children.Add(Ui.Secondary(RowWords.Idle.Body, caption: false));
        copy = Ui.Named(new Button { Content = new FontIcon { Glyph = "\uE8C8", FontSize = 14 }, Padding = new Thickness(Ui.Space(2)) }, RowWords.CopyCommand);
        ToolTipService.SetToolTip(copy, RowWords.CopyCommand);
        copy.Click += (_, _) => Copy();
        var snippet = new Grid { ColumnSpacing = Ui.Space(2) };
        snippet.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        snippet.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var code = new Border { Style = Ui.Style("AqCodeStyle"), CornerRadius = Ui.Radius("S"), Padding = new Thickness(Ui.Space(2)), Child = new TextBlock { Text = RowWords.Snippet, FontFamily = new FontFamily("Cascadia Mono, Consolas"), FontSize = 12, IsTextSelectionEnabled = true, TextWrapping = TextWrapping.Wrap } };
        snippet.Children.Add(code);
        Grid.SetColumn(copy, 1);
        snippet.Children.Add(copy);
        empty.Children.Add(snippet);
        empty.Visibility = Visibility.Collapsed;

        var runningHeader = Ui.Row(Ui.Space(2));
        runningHeader.Children.Add(Ui.Text(PanelWords.Running, "BodyStrongTextBlockStyle"));
        runningHeader.Children.Add(runningCount);
        Quiet(jobs);
        jobs.ItemClick += (_, args) =>
        {
            if (args.ClickedItem is FrameworkElement { Tag: int id }) actions.OpenJob(id);
        };
        runningSection.Children.Add(runningHeader);
        runningSection.Children.Add(jobs);
        runningSection.Children.Add(more);
        runningSection.Visibility = Visibility.Collapsed;

        var body = Ui.Column(Ui.Space(2));
        body.Padding = new Thickness(Ui.Space(3), Ui.Space(2), Ui.Space(3), Ui.Space(2));
        foreach (UIElement item in new UIElement[] { failure, paused, draining, legacy, empty, runningSection }) body.Children.Add(item);
        legacy.Visibility = Visibility.Collapsed;
        var scroller = new ScrollViewer { Content = body, VerticalScrollBarVisibility = ScrollBarVisibility.Auto, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };

        // The counts under the scrolling list, so a long list never pushes them out of sight.
        Quiet(counts);
        waitingItem.Content = CountRow("\uE916", Tone.Caution, waitingText);
        waitingItem.Tag = "waiting";
        failedItem.Content = CountRow("\uE783", Tone.Critical, failedText);
        failedItem.Tag = "failed";
        ToolTipService.SetToolTip(waitingItem, PanelWords.ShowWaiting);
        ToolTipService.SetToolTip(failedItem, PanelWords.ShowFinished);
        AutomationProperties.SetHelpText(waitingItem, PanelWords.ShowWaiting);
        AutomationProperties.SetHelpText(failedItem, PanelWords.ShowFinished);
        counts.ItemClick += (_, args) =>
        {
            if (args.ClickedItem is FrameworkElement { Tag: "waiting" }) actions.OpenWindow();
            else if (args.ClickedItem is FrameworkElement { Tag: "failed" }) actions.OpenQueue();
        };
        counts.Margin = new Thickness(Ui.Space(3), 0, Ui.Space(3), Ui.Space(2));

        // The foot: the last change's sentence, and Open Agent Queue.
        var check = new FontIcon { Glyph = "\uE73E", FontSize = 12 };
        AutomationProperties.SetAccessibilityView(check, AccessibilityView.Raw);
        notice.Children.Add(check);
        notice.Children.Add(noticeText);
        notice.VerticalAlignment = VerticalAlignment.Center;
        notice.Visibility = Visibility.Collapsed;
        var foot = new Grid { ColumnSpacing = Ui.Space(2), Padding = new Thickness(Ui.Space(4), Ui.Space(2), Ui.Space(4), Ui.Space(3)) };
        foot.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        foot.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        foot.Children.Add(notice);
        Grid.SetColumn(open, 1);
        foot.Children.Add(open);

        for (var i = 0; i < 6; i++) layout.RowDefinitions.Add(new RowDefinition { Height = i == 2 ? new GridLength(1, GridUnitType.Star) : GridLength.Auto });
        Place(top, 0);
        Place(new Border { Style = Ui.Style("AqDividerStyle") }, 1);
        Place(scroller, 2);
        Place(counts, 3);
        Place(new Border { Style = Ui.Style("AqDividerStyle") }, 4);
        Place(foot, 5);
        Content = layout;
        // The mark takes the title's color: the theme's, and again whenever the theme changes.
        Loaded += (_, _) => PaintMark();
        ActualThemeChanged += (_, _) => PaintMark();
    }

    private void Place(UIElement element, int row)
    {
        Grid.SetRow((FrameworkElement)element, row);
        layout.Children.Add(element);
    }

    // The lists are for the keyboard and the screen reader (arrows move through them, each row is a list item), not for choosing: a click opens.
    private static void Quiet(ListView list)
    {
        list.SelectionMode = ListViewSelectionMode.None;
        list.IsItemClickEnabled = true;
        // The panel scrolls as a whole; a list that scrolled itself would take the wheel from it.
        ScrollViewer.SetVerticalScrollMode(list, ScrollMode.Disabled);
        ScrollViewer.SetVerticalScrollBarVisibility(list, ScrollBarVisibility.Disabled);
    }

    private static StackPanel CountRow(string glyph, Tone tone, TextBlock text)
    {
        var icon = new TextBlock { Text = glyph, FontFamily = Ui.Symbols, FontSize = 14, VerticalAlignment = VerticalAlignment.Center, Style = Ui.ToneStyle(tone) };
        AutomationProperties.SetAccessibilityView(icon, AccessibilityView.Raw);
        var row = Ui.Row(Ui.Space(3));
        row.Children.Add(icon);
        row.Children.Add(text);
        return row;
    }

    // The queue's mark, drawn from the generated shapes in the idle state (the Mac's header image is the plain mark).
    private Viewbox BuildMark()
    {
        var canvas = new Canvas { Width = AgentQueue.Core.Mark.MarkGeometry.Grid, Height = AgentQueue.Core.Mark.MarkGeometry.Grid };
        foreach (var shape in Tray.MarkIcon.Load("idle"))
        {
            var geometry = new PathGeometry { FillRule = shape.EvenOdd ? FillRule.EvenOdd : FillRule.Nonzero };
            foreach (var polygon in shape.Polygons)
            {
                var figure = new PathFigure { StartPoint = new Point(polygon[0].X, polygon[0].Y), IsClosed = true, IsFilled = true };
                var segment = new PolyLineSegment();
                foreach (var point in polygon.Skip(1)) segment.Points.Add(new Point(point.X, point.Y));
                figure.Segments.Add(segment);
                geometry.Figures.Add(figure);
            }
            var path = new MarkPath { Data = geometry };
            markPaths.Add(path);
            canvas.Children.Add(path);
        }
        return new Viewbox { Width = 16, Height = 16, Child = canvas, VerticalAlignment = VerticalAlignment.Center };
    }

    private void PaintMark()
    {
        foreach (var path in markPaths) path.Fill = title.Foreground;
    }

    /// <summary>Whether a confirmation Go asked for is on screen: Escape then belongs to it, not to the panel.</summary>
    public bool Confirming { get; private set; }

    /// <summary>The panel's own change in flight (Resume or Stop draining), which refuses a second one.</summary>
    public bool Changing => changing;

    /// <summary>The model the panel last drew.</summary>
    public PanelModel? Shown => shown;

    /// <summary>The panel's height for a given width, in device-independent pixels, which the window is sized to (the Mac's panel follows its content's height).</summary>
    public double MeasureHeight(double width)
    {
        UpdateLayout();
        Measure(new Size(width, double.PositiveInfinity));
        return Math.Ceiling(DesiredSize.Height);
    }

    /// <summary>Gives the keyboard to the first running job, or to Open Agent Queue when none runs.</summary>
    public bool FocusFirst(FocusState how)
    {
        UpdateLayout();
        return (jobs.Items.Count > 0 && jobs.Items[0] is Control first ? first.Focus(how) : open.Focus(how)) || open.Focus(how);
    }

    internal Button SettingsButton => settings;

    internal Button OpenButton => open;

    /// <summary>The element that holds the keyboard, which the launch check reads back.</summary>
    internal object? Focused => XamlRoot is null ? null : FocusManager.GetFocusedElement(XamlRoot);

    /// <summary>Draws the model, in place: the rows keep their views (and the keyboard) while the queue changes under them.</summary>
    public void Show(PanelModel model, Snapshot? snapshot)
    {
        shown = model;
        var queue = snapshot?.Queue;
        // The helpers' startup line, as the icon's menu shows it.
        var starting = model.Startup is not null;
        startup.IsOpen = starting;
        startup.Visibility = starting ? Visibility.Visible : Visibility.Collapsed;
        if (model.Startup is { } line)
        {
            startup.Message = line.Line;
            startup.Severity = line.CanRetry ? InfoBarSeverity.Error : InfoBarSeverity.Informational;
        }
        retry.Visibility = model.Startup is { CanRetry: true } ? Visibility.Visible : Visibility.Collapsed;

        // The pill: the dot and the status word in Go's tone (a running queue needs no word), then Go's count line.
        dot.Style = Ui.ToneStyle(model.StatusTone);
        word.Text = model.StatusWord;
        word.Style = Ui.ToneStyle(model.StatusTone, strong: true);
        word.Visibility = model.ShowsStatusWord ? Visibility.Visible : Visibility.Collapsed;
        active.Text = model.ActiveText ?? "";
        active.Visibility = model.ActiveText is null ? Visibility.Collapsed : Visibility.Visible;
        AutomationProperties.SetName(pill, string.Join(", ", new[] { model.ShowsStatusWord ? model.StatusWord : null, model.ActiveText }.Where(t => !string.IsNullOrEmpty(t))));
        notes.Visibility = model.Notes.Count > 0 ? Visibility.Visible : Visibility.Collapsed;
        if (model.Notes.Count > 0)
        {
            var text = string.Join(" · ", model.Notes.Select(n => n.Text));
            notesText.Text = text;
            AutomationProperties.SetName(notes, text);
            AutomationProperties.SetHelpText(notes, SystemWords.NotesHint);
            ToolTipService.SetToolTip(notes, Words.Fill(SystemWords.NotesHelp, string.Join(" ", model.Notes.Select(n => n.Detail))));
        }
        meters.Show(snapshot?.Scheduler, CultureInfo.CurrentCulture);

        // A failed read, and what Go's queue says to do about itself.
        var failed = model.ErrorTitle is not null;
        Open(failure, failed);
        if (failed)
        {
            failure.Title = model.ErrorTitle;
            failure.Message = model.ErrorMessage + (model.ErrorNote is { } note ? "\n" + note : "");
        }
        var actionable = !failed;
        resumeState = queue?.Actions?.Resume;
        Open(paused, queue?.PausedText is { Length: > 0 });
        paused.Message = queue?.PausedText ?? "";
        resume.Visibility = resumeState is { Visible: true } ? Visibility.Visible : Visibility.Collapsed;
        if (resumeState is { Visible: true } r)
        {
            resume.IsEnabled = actionable && r.Enabled;
            QueuePage.ReasonFor(resume, r);
        }
        undrainState = queue?.Actions?.Undrain;
        var drain = undrainState is { Visible: true };
        Open(draining, drain || queue?.DrainError is { Length: > 0 });
        draining.Severity = queue?.DrainError is null ? InfoBarSeverity.Informational : InfoBarSeverity.Warning;
        draining.Message = queue is null ? "" : Words.DrainBanner(queue, Clock.Now(), CultureInfo.CurrentCulture);
        stopDraining.Visibility = drain ? Visibility.Visible : Visibility.Collapsed;
        stopDraining.Content = queue?.DrainError is null ? "Stop draining" : "Remove drain";
        AutomationProperties.SetName(stopDraining, queue?.DrainError is null ? "Stop draining" : "Remove drain file");
        if (undrainState is { Visible: true } u)
        {
            stopDraining.IsEnabled = actionable && u.Enabled;
            QueuePage.ReasonFor(stopDraining, u);
        }
        legacy.Visibility = queue?.LegacyOccupied == true ? Visibility.Visible : Visibility.Collapsed;

        // The jobs.
        empty.Visibility = model.IsEmpty ? Visibility.Visible : Visibility.Collapsed;
        runningSection.Visibility = model.Running.Count > 0 ? Visibility.Visible : Visibility.Collapsed;
        runningCount.Text = (snapshot?.Jobs.Count(j => j.List == JobList.Running) ?? 0).ToString(CultureInfo.InvariantCulture);
        SyncJobs(model.Running);
        more.Text = model.MoreRunning > 0 ? PanelWords.MoreRunning(model.MoreRunning) : "";
        more.Visibility = model.MoreRunning > 0 ? Visibility.Visible : Visibility.Collapsed;

        // The counts, each a row that opens the window at it. The rows are replaced only when the set of them changes, so the keyboard stays on one while its number does.
        waitingText.Text = PanelWords.JobsWaiting(model.Waiting);
        failedText.Text = PanelWords.FailedRecently(model.RecentFailures);
        AutomationProperties.SetName(waitingItem, waitingText.Text);
        AutomationProperties.SetName(failedItem, failedText.Text);
        List<ListViewItem> wanted = [];
        if (snapshot is not null && model.Waiting > 0) wanted.Add(waitingItem);
        if (snapshot is not null && model.RecentFailures > 0) wanted.Add(failedItem);
        if (!counts.Items.Cast<ListViewItem>().SequenceEqual(wanted))
        {
            counts.Items.Clear();
            foreach (var item in wanted) counts.Items.Add(item);
        }
        counts.Visibility = counts.Items.Count > 0 ? Visibility.Visible : Visibility.Collapsed;
        open.IsEnabled = true;
#if TEST_HOOKS
        Renders++;
#endif
    }

    // The rows keep their views while the same jobs are listed; when the list differs the keyboard goes back to the job it was on.
    private void SyncJobs(IReadOnlyList<Job> running)
    {
        var same = jobs.Items.Count == running.Count && jobs.Items.Cast<PanelRow>().Select(r => r.Job!.Id).SequenceEqual(running.Select(j => j.Id));
        if (!same)
        {
            var held = Focused is PanelRow { Tag: int id } ? id : (int?)null;
            jobs.Items.Clear();
            foreach (var job in running) jobs.Items.Add(new PanelRow());
            for (var i = 0; i < running.Count; i++) ((PanelRow)jobs.Items[i]).Update(running[i]);
            if (held is { } keep && jobs.Items.Cast<PanelRow>().FirstOrDefault(r => r.Job!.Id == keep) is { } row) _ = row.Focus(FocusState.Programmatic);
        }
        else
        {
            for (var i = 0; i < running.Count; i++) ((PanelRow)jobs.Items[i]).Update(running[i]);
        }
        for (var i = 0; i < jobs.Items.Count; i++)
        {
            AutomationProperties.SetPositionInSet((PanelRow)jobs.Items[i], i + 1);
            AutomationProperties.SetSizeOfSet((PanelRow)jobs.Items[i], jobs.Items.Count);
        }
    }

    /// <summary>Advances every running job's elapsed time; the panel calls it every second while it is open.</summary>
    public void Tick()
    {
        foreach (var row in jobs.Items.Cast<PanelRow>()) row.Tick();
#if TEST_HOOKS
        Ticks++;
#endif
    }

    /// <summary>Forgets the last change's sentence, which the panel shows until it closes.</summary>
    public void ClearNotice()
    {
        noticeText.Text = "";
        notice.Visibility = Visibility.Collapsed;
    }

    private void SetNotice(string message)
    {
        noticeText.Text = message;
        notice.Visibility = Visibility.Visible;
#if TEST_HOOKS
        Noticed?.Invoke();
#endif
    }

    private static void Open(InfoBar bar, bool open)
    {
        bar.IsOpen = open;
        bar.Visibility = open ? Visibility.Visible : Visibility.Collapsed;
    }

    private void Copy()
    {
        try
        {
            monitor.Backend.Desktop.Copy(RowWords.Snippet);
        }
        catch (Exception error) when (error is System.ComponentModel.Win32Exception or IOException or InvalidOperationException or System.Runtime.InteropServices.COMException)
        {
            Fail($"Cannot copy the command: {error.Message}");
        }
    }

    // Resume and Stop draining through the Queue page's own path: Go's confirmation first when it asks for one, then the command, then Go's sentence.
    private async Task ChangeAsync(QueueCommand command, ActionState? state)
    {
        if (changing || state is null || XamlRoot is null) return;
        if (state.Confirm is { } confirm)
        {
            Confirming = true;
            try
            {
                if (await ConfirmDialog.Create(XamlRoot, confirm, destructive: false, job: null).ShowAsync() != ContentDialogResult.Primary) return;
            }
            finally
            {
                Confirming = false;
            }
        }
        changing = true;
        try
        {
            var message = await monitor.Backend.ChangeAsync(command, CancellationToken.None);
            SetNotice(message);
            Announce.Say(this, message, refusal: false);
        }
        catch (Exception error) when (error is ClientException or ContractException)
        {
            Fail(error.Message);
        }
        finally
        {
            changing = false;
        }
        // The monitor's own read, not a second poll: it is the same one the window waits on.
        await monitor.RefreshAsync();
    }

    // A failure stays in the foot and is said at once; the panel shows the last received queue meanwhile.
    private void Fail(string message)
    {
        SetNotice(message);
        Announce.Say(this, message, refusal: true);
    }
}
