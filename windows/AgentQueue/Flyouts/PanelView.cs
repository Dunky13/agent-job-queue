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
internal sealed record PanelActions(Action OpenWindow, Action Settings, Action<int> OpenJob, Action OpenQueue, Action OpenSystem, Action Retry, Action? InstallUpdate = null);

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
    private readonly HyperlinkButton notes = new() { Visibility = Visibility.Collapsed, Padding = new Thickness(Ui.Space(1), 0, Ui.Space(1), 0), MinHeight = 0, HorizontalContentAlignment = HorizontalAlignment.Left };
    private readonly TextBlock notesText = new() { TextWrapping = TextWrapping.Wrap, Style = Ui.ToneStyle(Tone.Caution, strong: true) };
    private readonly HostMetersView meters = new();
    // What Go refused (Resume, Stop draining) or what could not be done (Copy): its whole sentence in the critical tone, wrapping, at the top of the body until a change goes through.
    // A plain line, not an InfoBar: an InfoBar tells a screen reader itself when it opens, and the refusal is said once, by the panel.
    private readonly NoticeLine refusal = new();
    private readonly ScrollViewer scroller = new() { VerticalScrollBarVisibility = ScrollBarVisibility.Auto, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled, MaxHeight = 400 };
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
    private readonly Grid notice = new() { ColumnSpacing = Ui.Space(2) };
    private readonly TextBlock noticeText = Ui.Secondary("");
    private readonly Button open;
    private readonly Button installUpdate = new() { Visibility = Visibility.Collapsed, HorizontalAlignment = HorizontalAlignment.Left };
    private readonly TextBlock installUpdateText = new() { TextWrapping = TextWrapping.Wrap };
    private ActionState? resumeState, undrainState;
    private bool changing, attached;
    private ContentDialog? asking;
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
        // Install Update, where the Mac's panel has it, in the foot: it opens About and updates, where the update is installed (as the menu's line does).
        var installContent = Ui.Row(Ui.Space(1));
        installContent.Children.Add(new FontIcon { Glyph = "\uE896", FontSize = 14 });
        installContent.Children.Add(installUpdateText);
        installUpdate.Content = installContent;
        installUpdate.Click += (_, _) => actions.InstallUpdate?.Invoke();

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
        // A grid, so the count line shortens at its end when the panel is narrower than it (a larger text size) instead of being cut off.
        var pillRow = new Grid { ColumnSpacing = Ui.Space(2), VerticalAlignment = VerticalAlignment.Center };
        pillRow.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        pillRow.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        pillRow.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        active.TextWrapping = TextWrapping.NoWrap;
        active.TextTrimming = TextTrimming.CharacterEllipsis;
        Grid.SetColumn(word, 1);
        Grid.SetColumn(active, 2);
        pillRow.Children.Add(dot);
        pillRow.Children.Add(word);
        pillRow.Children.Add(active);
        pill.Child = pillRow;
        var notesContent = new Grid { ColumnSpacing = Ui.Space(1) };
        notesContent.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        notesContent.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var chevron = new TextBlock { Text = "\uE76C", FontFamily = Ui.Symbols, FontSize = 10, VerticalAlignment = VerticalAlignment.Center, Style = Ui.ToneStyle(Tone.Caution, strong: true) };
        AutomationProperties.SetAccessibilityView(chevron, AccessibilityView.Raw);
        Grid.SetColumn(chevron, 1);
        notesContent.Children.Add(notesText);
        notesContent.Children.Add(chevron);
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
        // A row that is its own list item hands ItemClick its content, not the item, so what a row is named by is on both.
        jobs.ItemClick += (_, args) =>
        {
            if (TagOf(args.ClickedItem) is int id) actions.OpenJob(id);
        };
        runningSection.Children.Add(runningHeader);
        runningSection.Children.Add(jobs);
        runningSection.Children.Add(more);
        runningSection.Visibility = Visibility.Collapsed;

        var body = Ui.Column(Ui.Space(2));
        body.Padding = new Thickness(Ui.Space(3), Ui.Space(2), Ui.Space(3), Ui.Space(2));
        foreach (UIElement item in new UIElement[] { refusal, failure, paused, draining, legacy, empty, runningSection }) body.Children.Add(item);
        legacy.Visibility = Visibility.Collapsed;
        // The scrolling part stops at 400 points as the Mac's does (its counts and foot stay in sight); the window's work area can cap it sooner.
        scroller.Content = body;

        // The counts under the scrolling list, so a long list never pushes them out of sight.
        Quiet(counts);
        waitingItem.Content = CountRow("\uE916", Tone.Caution, waitingText, "waiting");
        waitingItem.Tag = "waiting";
        failedItem.Content = CountRow("\uE783", Tone.Critical, failedText, "failed");
        failedItem.Tag = "failed";
        ToolTipService.SetToolTip(waitingItem, PanelWords.ShowWaiting);
        ToolTipService.SetToolTip(failedItem, PanelWords.ShowFinished);
        AutomationProperties.SetHelpText(waitingItem, PanelWords.ShowWaiting);
        AutomationProperties.SetHelpText(failedItem, PanelWords.ShowFinished);
        counts.ItemClick += (_, args) =>
        {
            if (TagOf(args.ClickedItem) is "waiting") actions.OpenWindow();
            else if (TagOf(args.ClickedItem) is "failed") actions.OpenQueue();
        };
        counts.Margin = new Thickness(Ui.Space(3), 0, Ui.Space(3), Ui.Space(2));

        // The foot: what the last change answered (with the check mark, on one line that shortens at its end, the whole sentence as its tooltip), and Open Agent Queue.
        var check = new FontIcon { Glyph = "\uE73E", FontSize = 12 };
        AutomationProperties.SetAccessibilityView(check, AccessibilityView.Raw);
        notice.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        notice.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        noticeText.TextWrapping = TextWrapping.NoWrap;
        noticeText.TextTrimming = TextTrimming.CharacterEllipsis;
        Grid.SetColumn(noticeText, 1);
        notice.Children.Add(check);
        notice.Children.Add(noticeText);
        notice.VerticalAlignment = VerticalAlignment.Center;
        notice.Visibility = Visibility.Collapsed;
        var foot = new Grid { ColumnSpacing = Ui.Space(2), Padding = new Thickness(Ui.Space(4), Ui.Space(2), Ui.Space(4), Ui.Space(3)) };
        foot.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        foot.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        foot.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        foot.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        Grid.SetColumnSpan(installUpdate, 2);
        foot.Children.Add(installUpdate);
        Grid.SetRow(notice, 1);
        foot.Children.Add(notice);
        Grid.SetRow(open, 1);
        Grid.SetColumn(open, 1);
        foot.Children.Add(open);

        for (var i = 0; i < 6; i++) layout.RowDefinitions.Add(new RowDefinition { Height = i == 2 ? new GridLength(1, GridUnitType.Star) : GridLength.Auto });
        AddRow(top, 0);
        AddRow(new Border { Style = Ui.Style("AqDividerStyle") }, 1);
        AddRow(scroller, 2);
        AddRow(counts, 3);
        AddRow(new Border { Style = Ui.Style("AqDividerStyle") }, 4);
        AddRow(foot, 5);
        Content = layout;
        // The mark takes the title's color: the theme's, and again whenever the theme changes.
        Loaded += (_, _) => PaintMark();
        ActualThemeChanged += (_, _) => PaintMark();
    }

    private void AddRow(UIElement element, int row)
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

    private static object? TagOf(object? clicked) => (clicked as FrameworkElement)?.Tag;

    private static StackPanel CountRow(string glyph, Tone tone, TextBlock text, string tag)
    {
        var icon = new TextBlock { Text = glyph, FontFamily = Ui.Symbols, FontSize = 14, VerticalAlignment = VerticalAlignment.Center, Style = Ui.ToneStyle(tone) };
        AutomationProperties.SetAccessibilityView(icon, AccessibilityView.Raw);
        var row = Ui.Row(Ui.Space(3));
        row.Tag = tag;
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

    /// <summary>Raised when what the panel shows changed its height without a new status (a refusal, a sentence in the foot), so the window follows.</summary>
    public event Action? Resized;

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

    internal Button InstallUpdateButton => installUpdate;

    /// <summary>Shows or hides Install Update in the foot. The keyboard is handed on before the button goes, as for every other button that can go.</summary>
    public void SetUpdate(AgentQueue.Core.Updates.TrayUpdateLines lines)
    {
        var held = FocusHandoff.Held(XamlRoot);
        var shows = lines.InstallTitle is not null;
        if (shows)
        {
            installUpdateText.Text = lines.InstallTitle!;
            AutomationProperties.SetName(installUpdate, lines.InstallTitle!);
            installUpdate.Visibility = Visibility.Visible;
        }
        _ = FocusHandoff.Hand(held, installUpdate, shows, () => open);
        if (!shows) installUpdate.Visibility = Visibility.Collapsed;
        Resized?.Invoke();
    }

    /// <summary>The element that holds the keyboard, which the launch check reads back.</summary>
    internal object? Focused => XamlRoot is null ? null : FocusManager.GetFocusedElement(XamlRoot);

    /// <summary>Draws the model, in place: the rows keep their views (and the keyboard) while the queue changes under them.</summary>
    public void Show(PanelModel model, Snapshot? snapshot)
    {
        shown = model;
        // Where the keyboard goes when what holds it goes, decided before anything changes (afterwards WinUI has already chosen).
        var held = FocusHandoff.Held(XamlRoot);
        var keep = held is not null && FocusHandoff.IsInside(held, this) ? NextStop(held, model) : null;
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
        // A button that holds the keyboard and is about to go hands it on first: WinUI would otherwise drop it or pick the next tab stop.
        _ = FocusHandoff.Hand(held, resume, resumeState is { Visible: true, Enabled: true } && actionable, () => open);
        resume.Visibility = resumeState is { Visible: true } ? Visibility.Visible : Visibility.Collapsed;
        if (resumeState is { Visible: true } r)
        {
            resume.IsEnabled = actionable && r.Enabled && !changing;
            QueuePage.ReasonFor(resume, r);
        }
        undrainState = queue?.Actions?.Undrain;
        var drain = undrainState is { Visible: true };
        _ = FocusHandoff.Hand(held, stopDraining, undrainState is { Visible: true, Enabled: true } && actionable, () => open);
        Open(draining, drain || queue?.DrainError is { Length: > 0 });
        draining.Severity = queue?.DrainError is null ? InfoBarSeverity.Informational : InfoBarSeverity.Warning;
        draining.Message = queue is null ? "" : Words.DrainBanner(queue, Clock.Now(), CultureInfo.CurrentCulture);
        stopDraining.Visibility = drain ? Visibility.Visible : Visibility.Collapsed;
        stopDraining.Content = queue?.DrainError is null ? "Stop draining" : "Remove drain";
        AutomationProperties.SetName(stopDraining, queue?.DrainError is null ? "Stop draining" : "Remove drain file");
        if (undrainState is { Visible: true } u)
        {
            stopDraining.IsEnabled = actionable && u.Enabled && !changing;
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
        // Only what differs is removed or added, so a count that stays keeps its place (and the keyboard) while the other appears or goes.
        foreach (var gone in counts.Items.Cast<ListViewItem>().Where(item => !wanted.Contains(item)).ToList()) counts.Items.Remove(gone);
        for (var i = 0; i < wanted.Count; i++)
        {
            if (i < counts.Items.Count && ReferenceEquals(counts.Items[i], wanted[i])) continue;
            counts.Items.Insert(i, wanted[i]);
        }
        counts.Visibility = counts.Items.Count > 0 ? Visibility.Visible : Visibility.Collapsed;
        if (keep is not null)
        {
            UpdateLayout();
            if (!keep.Focus(FocusState.Programmatic)) _ = FocusFirst(FocusState.Programmatic);
        }
#if TEST_HOOKS
        Renders++;
#endif
    }

    // The control that takes the keyboard when the one that holds it is about to go. A job's row that ends gives it to the row that takes its place (else the one before, else Open
    // Agent Queue); a count that goes gives it to the other count (else Open Agent Queue); Resume and Stop draining, when they are about to be unusable, give it to Open Agent Queue.
    // Anything that stays keeps the keyboard where it is.
    private Control? NextStop(object held, PanelModel model)
    {
        switch (held)
        {
            case PanelRow row:
                var rows = jobs.Items.Cast<PanelRow>().ToList();
                var keep = PanelKeyboard.Row([.. rows.Select(r => r.Job!.Id)], row.Job!.Id, [.. model.Running.Select(j => j.Id)]);
                return keep is { } id ? rows.First(r => r.Job!.Id == id) : open;
            case ListViewItem count when ReferenceEquals(count, waitingItem) || ReferenceEquals(count, failedItem):
                return PanelKeyboard.Count(ReferenceEquals(count, waitingItem) ? PanelStop.Waiting : PanelStop.Failed, model.Waiting > 0, model.RecentFailures > 0) switch
                {
                    PanelStop.Waiting => waitingItem,
                    PanelStop.Failed => failedItem,
                    _ => open,
                };
            default:
                return null;
        }
    }

    // The rows keep their views while their jobs are listed (a job that stays keeps its row, and with it the keyboard); rows of jobs that ended go, rows of new jobs come, in Go's order.
    private void SyncJobs(IReadOnlyList<Job> running)
    {
        var current = jobs.Items.Cast<PanelRow>().ToList();
        var next = running.Select(job => current.FirstOrDefault(r => r.Job!.Id == job.Id) ?? new PanelRow()).ToList();
        foreach (var gone in current.Where(r => !next.Contains(r))) jobs.Items.Remove(gone);
        for (var i = 0; i < next.Count; i++)
        {
            if (i < jobs.Items.Count && ReferenceEquals(jobs.Items[i], next[i])) continue;
            if (jobs.Items.Contains(next[i])) jobs.Items.Remove(next[i]);
            jobs.Items.Insert(i, next[i]);
        }
        for (var i = 0; i < next.Count; i++)
        {
            next[i].Update(running[i]);
            AutomationProperties.SetPositionInSet(next[i], i + 1);
            AutomationProperties.SetSizeOfSet(next[i], next.Count);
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

    /// <summary>The panel is on screen: what a change answers is shown and said.</summary>
    public void Attach() => attached = true;

    /// <summary>The panel is hidden: the last change's sentence and refusal are forgotten, and an answer that comes late is not shown into it.</summary>
    public void Detach()
    {
        attached = false;
        noticeText.Text = "";
        notice.Visibility = Visibility.Collapsed;
        refusal.Hide();
    }

    /// <summary>Closes the confirmation the panel is asking, which goes with the panel.</summary>
    public void CloseDialog() => asking?.Hide();

    private void SetNotice(string message)
    {
        refusal.Hide();
        noticeText.Text = message;
        ToolTipService.SetToolTip(noticeText, message);
        notice.Visibility = Visibility.Visible;
        Resized?.Invoke();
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
        // A second press while the question is open (or the change is running) is not a second question.
        if (changing || asking is not null || state is null || XamlRoot is null) return;
        if (state.Confirm is { } confirm)
        {
            var dialog = ConfirmDialog.Create(XamlRoot, confirm, destructive: false, job: null);
            (Confirming, asking) = (true, dialog);
            try
            {
                if (await DialogGate.ShowAsync(dialog) != ContentDialogResult.Primary) return;
            }
            finally
            {
                (Confirming, asking) = (false, null);
#if TEST_HOOKS
                DialogEnded?.Invoke();
#endif
            }
            // The panel went while the question was open: what was asked is not done behind its back.
            if (!attached) return;
        }
        changing = true;
        // The pressed button says what is happening and is turned off, after the keyboard has been handed on (a disabled button that held it would drop it).
        var pressed = ReferenceEquals(state, resumeState) ? resume : stopDraining;
        var label = pressed.Content;
        _ = FocusHandoff.Hand(FocusHandoff.Held(XamlRoot), pressed, staysUsable: false, () => open);
        pressed.Content = ReferenceEquals(pressed, resume) ? "Resuming…" : "Stopping…";
        pressed.IsEnabled = false;
        try
        {
            var message = await monitor.Backend.ChangeAsync(command, CancellationToken.None);
            if (attached)
            {
                SetNotice(message);
                Announce.Say(this, message, refusal: false);
            }
        }
        catch (Exception error) when (error is ClientException or ContractException)
        {
            if (attached) Fail(error.Message);
        }
        finally
        {
            changing = false;
            (pressed.Content, pressed.IsEnabled) = (label, true);
        }
        // The monitor's own read, not a second poll: it is the same one the window waits on.
        await monitor.RefreshAsync();
    }

    // A refusal is a line of its own, not the foot's check mark: it says what Go refused in as many lines as it takes, is said once, and stays until a change goes through. The panel
    // grows to hold it and shows it from its first line.
    private void Fail(string message)
    {
        refusal.Show(message, Tone.Critical);
        scroller.ChangeView(null, 0, null, disableAnimation: true);
        refusal.Say(refusal: true);
        Resized?.Invoke();
#if TEST_HOOKS
        Noticed?.Invoke();
#endif
    }
}
