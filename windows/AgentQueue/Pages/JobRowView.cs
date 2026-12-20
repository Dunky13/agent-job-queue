using System.Globalization;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Media;

namespace AgentQueue.Pages;

/// <summary>
/// One job's row, created once and then updated in place as statuses arrive: its text, state glyph, buttons and
/// menu change, the elements do not. That keeps the keyboard focus and Narrator's place in the list. The words, the
/// tone and each action's visibility, enablement, reason and confirmation are Go's.
/// </summary>
internal sealed record RowCommands(Func<Job, string, ActionState, bool, Task> Request, Action<Job> Show, Action<Job> OpenLog, Action<Job> OpenLearning);

internal sealed class JobRowView : UserControl
{
    private readonly RowCommands commands;
    private readonly Border card;
    private readonly TextBlock position = new(), glyph = new() { FontFamily = new FontFamily("Segoe Fluent Icons"), VerticalAlignment = VerticalAlignment.Top };
    private readonly TextBlock title = Ui.Text("", "BodyStrongTextBlockStyle");
    private readonly StackPanel detail = Ui.Row(Ui.Space(1)), tags = Ui.Row(Ui.Space(1)), reasons = Ui.Column(Ui.Space(1));
    private readonly Button next, start, cancel, openLogButton;
    private readonly MenuFlyoutItem menuShow = new() { Text = "Show details" }, menuLearning = new() { Text = "Open learned workload" }, menuLog = new() { Text = "Open log" };
    private readonly MenuFlyoutItem menuNext = new() { Text = "Run next" }, menuLast = new() { Text = "Move to end" }, menuStart = new() { Text = "Start now…" }, menuCancel = new() { Text = "Cancel job…" };
    private string detailKey = "", tagsKey = "", reasonsKey = "", glyphKey = "";
    private TextBlock? elapsedBlock;
    private Tone elapsedTone;

    public JobRowView(RowCommands commands)
    {
        this.commands = commands;
        Job = null!;
        next = RowButton("Run next", "next", destructive: false);
        start = RowButton("Start now", "start", destructive: false);
        cancel = RowButton("Cancel", "cancel", destructive: true);
        openLogButton = new Button { Content = "Open log" };
        openLogButton.Click += (_, _) => Fault.Run(() =>
        {
            commands.OpenLog(Job);
            return Task.CompletedTask;
        });

        var grid = new Grid { ColumnSpacing = Ui.Space(3) };
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(Ui.Space(5)) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        // The position of a waiting job, else the state's glyph; the status word carries the state, never the color alone.
        AutomationProperties.SetAccessibilityView(glyph, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Raw);
        position.Style = Ui.Style("AqToneNeutralText");
        grid.Children.Add(position);
        grid.Children.Add(glyph);

        var text = Ui.Column(Ui.Space(1));
        text.Children.Add(title);
        text.Children.Add(detail);
        text.Children.Add(tags);
        text.Children.Add(reasons);
        Grid.SetColumn(text, 1);
        grid.Children.Add(text);

        var buttons = Ui.Row(Ui.Space(2));
        buttons.VerticalAlignment = VerticalAlignment.Center;
        buttons.Children.Add(next);
        buttons.Children.Add(start);
        buttons.Children.Add(cancel);
        buttons.Children.Add(openLogButton);
        Grid.SetColumn(buttons, 2);
        grid.Children.Add(buttons);

        // Border is sealed in WinUI, so the card is hosted in the control.
        Content = card = new Border
        {
            Child = grid,
            Padding = new Thickness(Ui.Space(3)),
            CornerRadius = Ui.Radius("M"),
            BorderThickness = new Thickness(1),
            Background = (Brush)Ui.Resources["CardBackgroundFillColorDefaultBrush"],
            BorderBrush = (Brush)Ui.Resources["CardStrokeColorDefaultBrush"],
        };
        // A click, or Enter or Space on the row itself, shows the job's detail beside the page; the buttons keep their own.
        IsTabStop = true;
        UseSystemFocusVisuals = true;
        HorizontalContentAlignment = HorizontalAlignment.Stretch;
        Tapped += (_, args) =>
        {
            if (!InsideButton(args.OriginalSource as DependencyObject)) commands.Show(Job);
        };
        KeyDown += (_, args) =>
        {
            if (args.Key is not (Windows.System.VirtualKey.Enter or Windows.System.VirtualKey.Space) || !ReferenceEquals(args.OriginalSource, this)) return;
            args.Handled = true;
            commands.Show(Job);
        };

        // The Mac's row context menu (a right click, Shift+F10 or the Menu key): every visible action.
        var menu = new MenuFlyout();
        menuShow.Click += (_, _) => commands.Show(Job);
        menuLearning.Click += (_, _) => commands.OpenLearning(Job);
        menuLog.Click += (_, _) => commands.OpenLog(Job);
        menu.Items.Add(menuShow);
        menu.Items.Add(menuLearning);
        menu.Items.Add(menuLog);
        menu.Items.Add(new MenuFlyoutSeparator());
        foreach (var (item, name, destructive) in new[] { (menuNext, "next", false), (menuLast, "last", false), (menuStart, "start", false), (menuCancel, "cancel", true) })
        {
            item.Click += (_, _) => Fault.Run(() => Invoke(name, destructive));
            menu.Items.Add(item);
        }
        ContextFlyout = menu;
    }

    public Job Job { get; private set; }

    protected override AutomationPeer OnCreateAutomationPeer() => new JobRowPeer(this);

    /// <summary>The row's detail line as text, which the launch check compares across an update.</summary>
    public string DetailText => string.Concat(detail.Children.OfType<TextBlock>().Select(b => b.Text + " "));

    /// <summary>
    /// Advances a running job's elapsed time, which the page calls every second while it is shown (the Mac's row
    /// ticks the same way). Only that text, and its tone when the job passes its estimate, changes.
    /// </summary>
    public void Tick()
    {
        if (elapsedBlock is null || Job is null) return;
        var part = DetailParts(Job).FirstOrDefault(p => p.Elapsed);
        if (part.Text is null) return;
        elapsedBlock.Text = part.Text;
        var tone = part.Tone ?? Tone.Neutral;
        if (tone != elapsedTone)
        {
            elapsedBlock.Style = Ui.Style(part.Tone is null ? "AqToneNeutralCaptionText" : $"AqTone{tone}Text");
            elapsedTone = tone;
        }
    }

    private Button RowButton(string label, string name, bool destructive)
    {
        var button = new Button { Content = label };
        if (destructive) Ui.MakeDestructive(button);
        button.Click += (_, _) => Fault.Run(() => Invoke(name, destructive));
        return button;
    }

    private ActionState StateOf(string name) => name switch
    {
        "next" => Job.Actions.Next,
        "last" => Job.Actions.Last,
        "start" => Job.Actions.Start,
        _ => Job.Actions.Cancel,
    };

    private Task Invoke(string name, bool destructive) => commands.Request(Job, name, StateOf(name), destructive);

    private static bool InsideButton(DependencyObject? element)
    {
        for (; element is not null; element = Microsoft.UI.Xaml.Media.VisualTreeHelper.GetParent(element))
        {
            if (element is Microsoft.UI.Xaml.Controls.Primitives.ButtonBase) return true;
        }
        return false;
    }

    /// <summary>Marks the row whose detail is open: an accent outline, and the state in its accessible description.</summary>
    public bool IsSelected { get; private set; }

    public bool OpenLogVisible => openLogButton.Visibility == Visibility.Visible;

    public void SetSelected(bool selected)
    {
        IsSelected = selected;
        card.BorderBrush = (Brush)Ui.Resources[selected ? "AccentFillColorDefaultBrush" : "CardStrokeColorDefaultBrush"];
        card.BorderThickness = new Thickness(selected ? 2 : 1);
        AutomationProperties.SetFullDescription(this, selected ? "Showing details" : "");
    }

    /// <summary>
    /// Names the row for assistive technology and places it in its list: Narrator hears the name, the status word
    /// (never the color alone) and "item x of y".
    /// </summary>
    public void SetPosition(int index, int count)
    {
        AutomationProperties.SetName(this, $"{Job.Title}, {Job.StatusWord}");
        AutomationProperties.SetPositionInSet(this, index);
        AutomationProperties.SetSizeOfSet(this, count);
    }

    public string AccessibleName => AutomationProperties.GetName(this);

    /// <summary>Puts the keyboard on the row's first available button; false when it has none to take it.</summary>
    public bool FocusFirstButton() =>
        new[] { next, start, cancel, openLogButton }.FirstOrDefault(b => b.Visibility == Visibility.Visible && b.IsEnabled)?.Focus(FocusState.Programmatic) ?? false;

    public void Update(Job job, bool actionsEnabled)
    {
        Job = job;
        title.Text = job.Title;
        var waiting = job.List == JobList.Waiting && job.QueuePosition is not null;
        position.Visibility = waiting ? Visibility.Visible : Visibility.Collapsed;
        glyph.Visibility = waiting ? Visibility.Collapsed : Visibility.Visible;
        if (waiting)
        {
            position.Text = job.QueuePosition!.Value.ToString(CultureInfo.InvariantCulture);
            AutomationProperties.SetName(position, $"Position {position.Text}");
        }
        var key = $"{job.Icon}/{job.Tone}";
        if (key != glyphKey)
        {
            glyph.Text = Glyph(job.Icon);
            glyph.Style = Ui.ToneStyle(job.Tone);
            glyphKey = key;
        }

        var line = DetailKey(job);
        if (line != detailKey)
        {
            detail.Children.Clear();
            elapsedBlock = null;
            foreach (var part in DetailParts(job))
            {
                var block = part.Tone is null ? Ui.Secondary(part.Text) : Ui.Text(part.Text, tone: Ui.ToneStyle(part.Tone.Value));
                if (part.Elapsed) (elapsedBlock, elapsedTone) = (block, part.Tone ?? Tone.Neutral);
                detail.Children.Add(block);
            }
            detailKey = line;
        }
        Tick();
        var tagKey = string.Join("\n", job.Tags.Select(t => (t.Accent ? "+" : "-") + t.Text));
        if (tagKey != tagsKey)
        {
            tags.Children.Clear();
            foreach (var tag in job.Tags) tags.Children.Add(Chip(tag));
            tags.Visibility = job.Tags.Count > 0 ? Visibility.Visible : Visibility.Collapsed;
            tagsKey = tagKey;
        }

        Set(next, menuNext, job.Actions.Next, actionsEnabled, $"Run next, job {job.Id}");
        Set(start, menuStart, job.Actions.Start, actionsEnabled, $"Start now, job {job.Id}");
        Set(cancel, menuCancel, job.Actions.Cancel, actionsEnabled, $"Cancel, job {job.Id}");
        // Open log is for a job that has ended; the menu has it for any job with a log, as on the Mac.
        var hasLog = job.LogPath.Length > 0;
        openLogButton.Visibility = job.List == JobList.Finished && hasLog ? Visibility.Visible : Visibility.Collapsed;
        AutomationProperties.SetName(openLogButton, $"Open the log of job {job.Id}");
        menuLog.Visibility = hasLog ? Visibility.Visible : Visibility.Collapsed;
        menuLearning.Visibility = job.Resources?.Learning is null ? Visibility.Collapsed : Visibility.Visible;
        menuLast.Visibility = job.Actions.Last.Visible ? Visibility.Visible : Visibility.Collapsed;
        menuLast.IsEnabled = actionsEnabled && job.Actions.Last.Enabled;

        // A disabled button takes no focus and shows no tooltip, so Go's reason for it is printed on the row.
        var reasonLines = new[] { ("Run next", job.Actions.Next), ("Move to end", job.Actions.Last), ("Start now", job.Actions.Start), ("Cancel", job.Actions.Cancel) }
            .Where(a => a.Item2 is { Visible: true, Enabled: false, Reason: { Length: > 0 } })
            .Select(a => $"{a.Item1}: {a.Item2.Reason}").ToList();
        var reasonText = string.Join("\n", reasonLines);
        if (reasonText != reasonsKey)
        {
            reasons.Children.Clear();
            foreach (var reasonLine in reasonLines) reasons.Children.Add(Ui.Secondary(reasonLine));
            reasonsKey = reasonText;
        }
    }

    private static void Set(Button button, MenuFlyoutItem item, ActionState state, bool actionsEnabled, string name)
    {
        var visibility = state.Visible ? Visibility.Visible : Visibility.Collapsed;
        button.Visibility = item.Visibility = visibility;
        button.IsEnabled = item.IsEnabled = actionsEnabled && state.Enabled;
        AutomationProperties.SetName(button, name);
        QueuePage.ReasonFor(button, state);
    }

    private static string Glyph(JobIcon icon) => icon switch
    {
        JobIcon.Running => "\uE768",
        JobIcon.Paused => "\uE769",
        JobIcon.Waiting => "\uE916",
        JobIcon.Failed => "\uE783",
        JobIcon.Succeeded => "\uE73E",
        JobIcon.Stopped => "\uE711",
        _ => throw new ContractException($"The queue sent the icon {icon}, which the page cannot draw."),
    };

    private static Border Chip(Tag tag)
    {
        var label = Ui.Text(tag.Text, "CaptionTextBlockStyle");
        label.Foreground = (Brush)Ui.Resources[tag.Accent ? "TextOnAccentFillColorPrimaryBrush" : "TextFillColorPrimaryBrush"];
        return new Border
        {
            Child = label,
            Padding = new Thickness(Ui.Space(2), Ui.Space(1) / 2, Ui.Space(2), Ui.Space(1) / 2),
            CornerRadius = Ui.Radius("S"),
            Background = (Brush)Ui.Resources[tag.Accent ? "AccentFillColorDefaultBrush" : "ControlFillColorDefaultBrush"],
        };
    }

    // The elapsed time is not part of the key: it changes every second and is updated in place by Tick.
    private static string DetailKey(Job job) => string.Join("\u001f", DetailParts(job).Select(p => (p.Elapsed ? "elapsed" : p.Text) + "|" + p.Tone));

    // What the Mac's detail line says per section: the elapsed time and memory against the estimate for a running
    // job, why a waiting job waits, and the outcome with how long it ran and when it finished.
    private readonly record struct Part(string Text, Tone? Tone, bool Elapsed = false);

    private static List<Part> DetailParts(Job job)
    {
        var parts = new List<Part>();
        var prediction = job.Resources?.Prediction;
        void Plain(string text) => parts.Add(new Part(text, null));
        void Word() => parts.Add(new Part(job.StatusWord, job.Tone));
        switch (job.List)
        {
            case JobList.Running:
                var showWord = job.State != "running";
                if (showWord) Word();
                if (Parse(job.StartedAt) is { } began)
                {
                    if (showWord) Plain("·");
                    var elapsed = Math.Max(0, (Clock.Now() - began).TotalSeconds);
                    if (prediction?.DurationSeconds is { } expected && elapsed > expected)
                        parts.Add(new Part($"{Words.Duration(elapsed)}, over ~{Words.Duration(expected)}", Tone.Caution, Elapsed: true));
                    else
                        parts.Add(new Part(Words.Duration(elapsed) + (prediction?.DurationSeconds is { } of ? $" of ~{Words.Duration(of)}" : ""), null, Elapsed: true));
                }
                if (job.Resources?.Observed is { } observed)
                {
                    if (showWord || job.StartedAt is not null) Plain("·");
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
                if (Parse(job.StartedAt) is { } from && Parse(job.FinishedAt) is { } to) Plain($"· ran {Words.Duration(Math.Max(0, (to - from).TotalSeconds))}");
                if (Parse(job.FinishedAt) is { } at) Plain("· " + Words.FinishedAt(at, Clock.Now().LocalDateTime, CultureInfo.CurrentCulture));
                break;
        }
        return parts;
    }

    private static DateTimeOffset? Parse(string? text) =>
        text is not null && DateTimeOffset.TryParse(text, CultureInfo.InvariantCulture, DateTimeStyles.None, out var value) ? value : null;
}
