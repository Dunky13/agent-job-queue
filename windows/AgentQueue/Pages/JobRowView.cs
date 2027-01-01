using System.Globalization;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;
using Microsoft.UI.Xaml.Media;

namespace AgentQueue.Pages;

/// <summary>
/// One job's row, created once and then updated in place as statuses arrive: its text, state glyph, buttons and
/// menu change, the elements do not. That keeps the keyboard focus and Narrator's place in the list. The words, the
/// tone and each action's visibility, enablement, reason and confirmation are Go's.
/// </summary>
internal sealed record RowCommands(Func<Job, string, ActionState, bool, Task> Request, Action<Job, bool> Show, Action<Job> OpenLog, Action<Job> OpenLearning, Func<Job, Windows.System.VirtualKeyModifiers, bool> Pick, Action<Job> Anchor);

internal sealed class JobRowView : UserControl, IDetailRow
{
    private readonly RowCommands commands;
    private readonly Border card;
    private readonly TextBlock position = new(), glyph = new() { FontFamily = Ui.Symbols, VerticalAlignment = VerticalAlignment.Top };
    private readonly TextBlock title = Ui.Text("", "BodyStrongTextBlockStyle");
    private readonly FontIcon chevron = new() { Glyph = "\uE76C", FontSize = 12, VerticalAlignment = VerticalAlignment.Center };
    private bool pointerOver;
    private readonly FlowPanel detail = new() { Spacing = Ui.Space(1) };
    private readonly FlowPanel tags = new() { Spacing = Ui.Space(1) };
    private readonly StackPanel reasons = Ui.Column(Ui.Space(1));
    private readonly Button next, start, pause, resume, cancel, openLogButton;
    private readonly (Button Button, string Glyph, string Label)[] actionButtons;
    private bool compact;
    private const double LabelledActionsWidth = 560;
    private readonly MenuFlyoutItem menuShow = new() { Text = RowWords.ShowDetails }, menuLearning = new() { Text = RowWords.OpenLearning }, menuLog = new() { Text = RowWords.OpenLog };
    private readonly MenuFlyoutItem menuNext = new() { Text = RowWords.RunNext }, menuLast = new() { Text = RowWords.MoveToEnd }, menuStart = new() { Text = RowWords.StartNowMenu }, menuPause = new() { Text = RowWords.PauseMenu }, menuResume = new() { Text = RowWords.ResumeMenu }, menuCancel = new() { Text = RowWords.CancelMenu };
    // The checkbox of a waiting job that can be moved with others; its words are the Mac's.
    private readonly CheckBox picker = new() { MinWidth = 0, Padding = new Thickness(0), Margin = new Thickness(0, 0, Ui.Space(2), 0), VerticalAlignment = VerticalAlignment.Center, Visibility = Visibility.Collapsed };
    private bool picked;
    private string detailKey = "", tagsKey = "", reasonsKey = "", glyphKey = "";
    private TextBlock? elapsedBlock;
    private Tone elapsedTone;

    public JobRowView(RowCommands commands)
    {
        this.commands = commands;
        Job = null!;
        next = RowButton("next", destructive: false);
        start = RowButton("start", destructive: false);
        pause = RowButton("pause-job", destructive: false);
        resume = RowButton("resume-job", destructive: false);
        cancel = RowButton("cancel", destructive: true);
        openLogButton = new Button();
        // The Mac's symbols and short labels; a narrow row keeps the symbol and the accessible name and shows the label as a tooltip.
        actionButtons = [(next, "\uE74A", RowWords.RunNext), (start, "\uE768", RowWords.StartNow), (pause, "\uE769", RowWords.Pause), (resume, "\uE768", RowWords.Resume), (cancel, "\uE711", RowWords.Cancel), (openLogButton, "\uE8A5", RowWords.OpenLog)];
        Reshape();
        openLogButton.Click += (_, _) => Fault.Run(() =>
        {
            commands.OpenLog(Job);
            return Task.CompletedTask;
        });

        var grid = new Grid { ColumnSpacing = Ui.Space(3) };
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(Ui.Space(5)) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        // The position of a waiting job, else the state's glyph; the status word carries the state, never the color alone.
        AutomationProperties.SetAccessibilityView(glyph, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Raw);
        position.Style = Ui.Style("AqToneNeutralText");
        grid.Children.Add(position);
        grid.Children.Add(glyph);

        // One line, as the Mac's row (lineLimit 1), so a narrow row shortens the title and never hides it.
        title.TextWrapping = TextWrapping.NoWrap;
        title.MaxLines = 1;
        title.TextTrimming = TextTrimming.CharacterEllipsis;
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
        buttons.Children.Add(pause);
        buttons.Children.Add(resume);
        buttons.Children.Add(cancel);
        buttons.Children.Add(openLogButton);
        Grid.SetColumn(buttons, 2);
        grid.Children.Add(buttons);
        // A row opens: the chevron at its end says so (the Mac's), for the eye only.
        AutomationProperties.SetAccessibilityView(chevron, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Raw);
        Grid.SetColumn(chevron, 3);
        grid.Children.Add(chevron);

        ToolTipService.SetToolTip(picker, SelectionWords.CheckboxHelp);
        AutomationProperties.SetHelpText(picker, SelectionWords.CheckboxHelp);
        // Checked and Unchecked, not Click: UI Automation's Toggle raises only these.
        picker.Checked += (_, _) => OnPicker();
        picker.Unchecked += (_, _) => OnPicker();
        var host = new Grid();
        host.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        host.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        host.Children.Add(picker);
        Grid.SetColumn(grid, 1);
        host.Children.Add(grid);

        // Border is sealed in WinUI, so the card is hosted in the control.
        Content = card = new Border
        {
            Child = host,
            Padding = new Thickness(Ui.Space(3)),
            CornerRadius = Ui.Radius("M"),
            Style = Ui.Style("AqRowCardStyle"),
        };
        PointerEntered += (_, _) => PointerOver(true);
        PointerExited += (_, _) => PointerOver(false);
        PointerCanceled += (_, _) => PointerOver(false);
        // A row that moves is taken out and put back, and gets no PointerExited on the way.
        Unloaded += (_, _) => PointerOver(false);
        // A click, or Enter or Space on the row itself, shows the job's detail beside the page; the buttons keep their own.
        IsTabStop = true;
        UseSystemFocusVisuals = true;
        HorizontalContentAlignment = HorizontalAlignment.Stretch;
        Tapped += (_, args) => OnTapped(args.OriginalSource as DependencyObject, Modifiers());
        KeyDown += (_, args) => args.Handled = OnKey(args.Key, args.OriginalSource, Modifiers(), args.KeyStatus.WasKeyDown);
        SizeChanged += (_, args) =>
        {
            var narrow = args.NewSize.Width < LabelledActionsWidth;
            if (narrow == compact) return;
            compact = narrow;
            Reshape();
            ShowTips();
        };

        // The Mac's row context menu (a right click, Shift+F10 or the Menu key): every visible action.
        var menu = new MenuFlyout();
        menuShow.Click += (_, _) => Activate();
        menuLearning.Click += (_, _) => commands.OpenLearning(Job);
        menuLog.Click += (_, _) => commands.OpenLog(Job);
        menu.Items.Add(menuShow);
        menu.Items.Add(menuLearning);
        menu.Items.Add(menuLog);
        menu.Items.Add(new MenuFlyoutSeparator());
        foreach (var (item, name, destructive) in new[] { (menuNext, "next", false), (menuLast, "last", false), (menuStart, "start", false), (menuPause, "pause-job", false), (menuResume, "resume-job", false), (menuCancel, "cancel", true) })
        {
            item.Click += (_, _) => Fault.Run(() => Invoke(name, destructive));
            menu.Items.Add(item);
        }
        // A row whose menu is open holds the keyboard in the menu's popup; the page treats it as the focused row.
        menu.Opened += (_, _) => MenuIsOpen = true;
        menu.Closed += (_, _) => MenuIsOpen = false;
        ContextFlyout = menu;
    }

    /// <summary>True while the row's context menu is showing.</summary>
    internal bool MenuIsOpen { get; private set; }

    internal void HideMenu() => ((MenuFlyout)ContextFlyout).Hide();

#if TEST_HOOKS
    internal void ShowMenu() => ((MenuFlyout)ContextFlyout).ShowAt(this);

    /// <summary>Completes when the menu next closes.</summary>
    internal Task NextMenuClosed()
    {
        var closed = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var flyout = (MenuFlyout)ContextFlyout;
        void Done(object? sender, object args)
        {
            flyout.Closed -= Done;
            closed.TrySetResult();
        }
        flyout.Closed += Done;
        return closed.Task;
    }
#endif

    public Job Job { get; private set; }

    /// <summary>Which part of the row holds the keyboard ("row", or the button's name), so it can be put back on the same one.</summary>
    internal string FocusedPart(object? focused) =>
        ReferenceEquals(focused, next) ? "next" : ReferenceEquals(focused, start) ? "start" : ReferenceEquals(focused, pause) ? "pause" : ReferenceEquals(focused, resume) ? "resume" : ReferenceEquals(focused, cancel) ? "cancel" : ReferenceEquals(focused, openLogButton) ? "log" : ReferenceEquals(focused, picker) ? "select" : "row";

    /// <summary>Gives the keyboard to the same part of this row: that button when it is there, else the row itself.</summary>
    internal bool FocusPart(string part)
    {
        UpdateLayout();
        Control? target = part switch { "select" => picker, "next" => next, "start" => start, "pause" => pause, "resume" => resume, "cancel" => cancel, "log" => openLogButton, _ => null };
        return target is { Visibility: Visibility.Visible, IsEnabled: true } && target.Focus(FocusState.Programmatic) || Focus(FocusState.Programmatic);
    }

    internal Button CancelButton => cancel;

    internal Button StartButton => start;

    internal Button OpenLogRowButton => openLogButton;

    internal bool IsCompact => compact;

    /// <summary>
    /// Whether the row shows everything it has beside an open inspector: its title in full (not shortened), every visible button
    /// inside the row, and every chip and every part of the detail line arranged at the width it asked for.
    /// </summary>
    internal bool IsFullyVisible(out string why)
    {
        UpdateLayout();
        var width = ActualWidth;
        why = $"job {Job.Id}: row {ActualWidth:0}x{ActualHeight:0}, title {title.ActualWidth:0} trimmed={title.IsTextTrimmed}, compact={compact}";
        if (ActualHeight <= 0 || title.ActualWidth <= 0 || title.IsTextTrimmed) return false;
        foreach (var button in new[] { next, start, pause, resume, cancel, openLogButton }.Where(b => b.Visibility == Visibility.Visible))
        {
            var right = button.TransformToVisual(this).TransformPoint(new Windows.Foundation.Point(button.ActualWidth, 0)).X;
            why += $", button {AutomationProperties.GetName(button)} right {right:0}";
            if (button.ActualWidth <= 0 || right > width + 0.5) return false;
        }
        foreach (var panel in new Panel[] { detail, tags }.Where(p => p.Visibility == Visibility.Visible))
        {
            foreach (var child in panel.Children.OfType<FrameworkElement>())
            {
                var label = child as TextBlock ?? (child as Border)?.Child as TextBlock;
                // What the operator sees: the text is not shortened and is on one line, and the part lies inside its panel and the
                // row. (Its arranged width can be a physical pixel under the width it asked for: layout rounding, not clipping.)
                var left = child.TransformToVisual(panel).TransformPoint(new Windows.Foundation.Point(0, 0)).X;
                var rightInPanel = left + child.ActualWidth;
                var rightInRow = child.TransformToVisual(this).TransformPoint(new Windows.Foundation.Point(child.ActualWidth, 0)).X;
                var oneLine = label is null || label.ActualHeight <= label.FontSize * 2;
                why += $", part '{label?.Text}' width {child.ActualWidth:0.##} (asked {child.DesiredSize.Width:0.##}) in panel {panel.ActualWidth:0.##} trimmed={label?.IsTextTrimmed} oneLine={oneLine}";
                if (label is { IsTextTrimmed: true } || !oneLine || rightInPanel > panel.ActualWidth + 0.01 || rightInRow > width + 0.01) return false;
            }
        }
        return true;
    }

    /// <summary>Shows the job's detail: a click on the row, Enter on it (or Space where the row cannot be picked), its menu's Show details, or UI Automation's Invoke.</summary>
    public void Activate(bool moveFocus = true) => commands.Show(Job, moveFocus);

    /// <summary>
    /// A click lands here: anywhere on the row but its buttons and checkbox shows the detail. With Ctrl or Shift held, on a row that can be picked, it picks
    /// instead, as in a Windows list.
    /// </summary>
    internal void OnTapped(DependencyObject? source, Windows.System.VirtualKeyModifiers keys = default)
    {
        if (InsideButton(source)) return;
        if (keys != default && commands.Pick(Job, keys)) return;
        commands.Anchor(Job);
        Activate();
    }

    /// <summary>
    /// Enter on the row itself shows the detail. Space picks a row that can be picked (with Shift, from the last pick), and shows the detail of any other.
    /// On one of the row's buttons both are the button's. True when handled.
    /// </summary>
    internal bool OnKey(Windows.System.VirtualKey key, object? source, Windows.System.VirtualKeyModifiers keys = default, bool repeat = false)
    {
        if (key is not (Windows.System.VirtualKey.Enter or Windows.System.VirtualKey.Space) || !ReferenceEquals(source, this)) return false;
        // A held Space repeats: it must not flip the pick on and off.
        if (repeat && key == Windows.System.VirtualKey.Space) return true;
        if (key == Windows.System.VirtualKey.Enter || !commands.Pick(Job, keys)) Activate();
        return true;
    }

    private static Windows.System.VirtualKeyModifiers Modifiers()
    {
        var keys = Windows.System.VirtualKeyModifiers.None;
        if (Down(Windows.System.VirtualKey.Shift)) keys |= Windows.System.VirtualKeyModifiers.Shift;
        if (Down(Windows.System.VirtualKey.Control)) keys |= Windows.System.VirtualKeyModifiers.Control;
        return keys;

        static bool Down(Windows.System.VirtualKey key) => Microsoft.UI.Input.InputKeyboardSource.GetKeyStateForCurrentThread(key).HasFlag(Windows.UI.Core.CoreVirtualKeyStates.Down);
    }

    // A click or Space on the checkbox, or UI Automation's Toggle. Ctrl keeps the other picks, as a checkbox does; Shift extends from the last pick.
    private void OnPicker()
    {
        var wanted = picker.IsChecked == true;
        if (wanted == picked) return; // the page set it
        var shift = wanted ? Modifiers() & Windows.System.VirtualKeyModifiers.Shift : default;
        _ = commands.Pick(Job, shift | Windows.System.VirtualKeyModifiers.Control);
    }

    internal CheckBox Picker => picker;

    internal bool IsPicked => picked;

    /// <summary>Shows or hides the checkbox and whether it is checked; the page's selection model decides both.</summary>
    internal void SetPicked(bool canPick, bool isPicked)
    {
        // A checkbox that holds the keyboard and goes hands it to the row first, as the buttons do.
        var focused = XamlRoot is null ? null : FocusManager.GetFocusedElement(XamlRoot);
        _ = FocusHandoff.Hand(focused, picker, canPick, () => this);
        picker.Visibility = canPick ? Visibility.Visible : Visibility.Collapsed;
        picked = isPicked;
        picker.IsChecked = isPicked;
        AutomationProperties.SetName(picker, SelectionWords.Checkbox(Job.Id));
        Describe();
    }

    private void Describe() => AutomationProperties.SetFullDescription(this, string.Join(", ", new[] { picked ? SelectionWords.Picked : "", IsSelected ? "Showing details" : "" }.Where(s => s.Length > 0)));

    /// <summary>The visible labels of the row's context menu, in order, and a way to press one as UI Automation does (the menu itself is native and modal).</summary>
    internal IReadOnlyList<MenuFlyoutItem> MenuItems => ((MenuFlyout)ContextFlyout).Items.OfType<MenuFlyoutItem>().Where(i => i.Visibility == Visibility.Visible).ToList();

    internal void PressMenuItem(string label) =>
        new MenuFlyoutItemAutomationPeer(MenuItems.First(i => i.Text == label)).Invoke();

    protected override AutomationPeer OnCreateAutomationPeer() => new RowPeer<JobRowView>(this);

    /// <summary>How many of the detail line's parts are cut with an ellipsis; the launch check wants none at the default window size.</summary>
    public int TrimmedTexts => detail.Children.OfType<TextBlock>().Count(b => b.IsTextTrimmed);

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
        // The tip on an overrun ("Running longer than its ~X estimate"), for the pointer and a screen reader.
        if (AutomationProperties.GetHelpText(elapsedBlock) != (part.Help ?? ""))
        {
            AutomationProperties.SetHelpText(elapsedBlock, part.Help ?? "");
            ToolTipService.SetToolTip(elapsedBlock, part.Help);
        }
        var tone = part.Tone ?? Tone.Neutral;
        if (tone != elapsedTone)
        {
            elapsedBlock.Style = Ui.Style(part.Tone is null ? "AqToneNeutralCaptionText" : $"AqTone{tone}Text");
            elapsedTone = tone;
        }
    }

    private Button RowButton(string name, bool destructive)
    {
        var button = new Button();
        if (destructive) Ui.MakeDestructive(button);
        button.Click += (_, _) => Fault.Run(() => Invoke(name, destructive));
        return button;
    }

    // The buttons show the symbol and the short label, or the symbol alone in a narrow row, as the Mac's do.
    private void Reshape()
    {
        foreach (var (button, glyph, label) in actionButtons)
        {
            var icon = new FontIcon { Glyph = glyph, FontSize = 14 };
            if (compact)
            {
                button.Content = icon;
                continue;
            }
            var content = Ui.Row(Ui.Space(1));
            content.Children.Add(icon);
            content.Children.Add(new TextBlock { Text = label });
            button.Content = content;
        }
    }

    // A disabled action's tooltip is Go's reason; otherwise a narrow row's icon-only button says what it is.
    private void ShowTips()
    {
        if (Job is null) return;
        foreach (var (button, state) in new[] { (next, Job.Actions.Next), (start, Job.Actions.Start), (pause, Job.Actions.Pause), (resume, Job.Actions.Resume), (cancel, Job.Actions.Cancel), (openLogButton, Job.Actions.OpenLog) })
        {
            var reason = !state.Enabled && state.Reason is { Length: > 0 } text ? text : null;
            ToolTipService.SetToolTip(button, reason ?? (compact ? AutomationProperties.GetName(button) : null));
        }
    }

    private ActionState StateOf(string name) => name switch
    {
        "next" => Job.Actions.Next,
        "last" => Job.Actions.Last,
        "start" => Job.Actions.Start,
        "pause-job" => Job.Actions.Pause,
        "resume-job" => Job.Actions.Resume,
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

    // The card is a styled border, so a theme or high-contrast change restyles it; selecting swaps the style.
    private void ApplyBrushes() => card.Style = Ui.Style((IsSelected, pointerOver) switch
    {
        (true, true) => "AqRowCardSelectedPointerStyle",
        (true, false) => "AqRowCardSelectedStyle",
        (false, true) => "AqRowCardPointerStyle",
        _ => "AqRowCardStyle",
    });

    internal void PointerOver(bool over)
    {
        pointerOver = over;
        ApplyBrushes();
    }

#if TEST_HOOKS
    internal Style CardStyle => card.Style;

    internal bool ShowsChevron => chevron.Visibility == Visibility.Visible && chevron.ActualWidth > 0;
#endif

    public bool OpenLogVisible => openLogButton.Visibility == Visibility.Visible;

    public void SetSelected(bool selected)
    {
        var changed = IsSelected != selected;
        IsSelected = selected;
        ApplyBrushes();
        Describe();
        if (changed) FrameworkElementAutomationPeer.FromElement(this)?.RaisePropertyChangedEvent(SelectionItemPatternIdentifiers.IsSelectedProperty, !selected, selected);
    }

    /// <summary>
    /// Names the row for assistive technology and places it in its list: Narrator hears the name, the status word
    /// (never the color alone) and "item x of y".
    /// </summary>
    public void SetPosition(int index, int count)
    {
        AutomationProperties.SetName(this, JobLine.AccessibleName(Job, Clock.Now(), CultureInfo.CurrentCulture));
        AutomationProperties.SetPositionInSet(this, index);
        AutomationProperties.SetSizeOfSet(this, count);
    }

    public string AccessibleName => AutomationProperties.GetName(this);

    /// <summary>Puts the keyboard on the row's first available button; false when it has none to take it.</summary>
    public bool FocusFirstButton() =>
        new[] { next, start, pause, resume, cancel, openLogButton }.FirstOrDefault(b => b.Visibility == Visibility.Visible && b.IsEnabled)?.Focus(FocusState.Programmatic) ?? false;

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
            AutomationProperties.SetName(position, RowWords.Position(job.QueuePosition!.Value));
        }
        // The row's help, as the Mac's row has it.
        var help = RowWords.RowHelp(job.Id);
        ToolTipService.SetToolTip(this, help);
        AutomationProperties.SetHelpText(this, help);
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
                // A part stays whole and the line wraps between parts, so a row with three labelled buttons shows "est. 1 GiB" in full.
                // Only a part wider than the whole row shortens, at its end.
                block.TextWrapping = TextWrapping.NoWrap;
                block.MaxLines = 1;
                block.TextTrimming = TextTrimming.CharacterEllipsis;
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

        // A button that holds the keyboard and is about to be hidden or disabled hands it to the row first: WinUI would otherwise pick the
        // next tab stop, which can be another row.
        var focused = XamlRoot is null ? null : FocusManager.GetFocusedElement(XamlRoot);
        Set(next, menuNext, job.Actions.Next, actionsEnabled, RowWords.RunNextName(job.Id), focused, this);
        Set(start, menuStart, job.Actions.Start, actionsEnabled, RowWords.StartNowName(job.Id), focused, this);
        Set(pause, menuPause, job.Actions.Pause, actionsEnabled, RowWords.PauseName(job.Id), focused, this);
        Set(resume, menuResume, job.Actions.Resume, actionsEnabled, RowWords.ResumeName(job.Id), focused, this);
        Set(cancel, menuCancel, job.Actions.Cancel, actionsEnabled, RowWords.CancelName(job.Id), focused, this);
        // Open log is Go's action (a finished job that kept its log); the menu has it for any job with a log, as on the Mac.
        var hasLog = job.LogPath.Length > 0;
        var logButton = job.Actions.OpenLog.Visible;
        if (ReferenceEquals(focused, openLogButton) && !(logButton && job.Actions.OpenLog.Enabled)) _ = Focus(FocusState.Programmatic);
        openLogButton.Visibility = logButton ? Visibility.Visible : Visibility.Collapsed;
        openLogButton.IsEnabled = job.Actions.OpenLog.Enabled;
        QueuePage.ReasonFor(openLogButton, job.Actions.OpenLog);
        AutomationProperties.SetName(openLogButton, RowWords.OpenLogName(job.Id));
        ShowTips();
        menuLog.Visibility = hasLog ? Visibility.Visible : Visibility.Collapsed;
        menuLearning.Visibility = job.Resources?.Learning is null ? Visibility.Collapsed : Visibility.Visible;
        menuLast.Visibility = job.Actions.Last.Visible ? Visibility.Visible : Visibility.Collapsed;
        menuLast.IsEnabled = actionsEnabled && job.Actions.Last.Enabled;

        // A disabled button takes no focus and shows no tooltip, so Go's reason for it is printed on the row.
        var reasonLines = new[] { (RowWords.RunNext, job.Actions.Next), (RowWords.MoveToEnd, job.Actions.Last), (RowWords.StartNow, job.Actions.Start), (RowWords.Pause, job.Actions.Pause), (RowWords.Resume, job.Actions.Resume), (RowWords.Cancel, job.Actions.Cancel), (RowWords.OpenLog, job.Actions.OpenLog) }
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

    private static void Set(Button button, MenuFlyoutItem item, ActionState state, bool actionsEnabled, string name, object? focused, Control row)
    {
        _ = FocusHandoff.Hand(focused, button, state.Visible && actionsEnabled && state.Enabled, () => row);
        var visibility = state.Visible ? Visibility.Visible : Visibility.Collapsed;
        button.Visibility = item.Visibility = visibility;
        button.IsEnabled = item.IsEnabled = actionsEnabled && state.Enabled;
        AutomationProperties.SetName(button, name);
        QueuePage.ReasonFor(button, state);
    }

    internal static string Glyph(JobIcon icon) => icon switch
    {
        JobIcon.Running => "\uE768",
        JobIcon.Paused => "\uE769",
        JobIcon.Waiting => "\uE916",
        JobIcon.Failed => "\uE783",
        JobIcon.Succeeded => "\uE73E",
        JobIcon.Stopped => "\uE711",
        _ => throw new ContractException($"The queue sent the icon {icon}, which the page cannot draw."),
    };

    // One line that shortens at its end when the row is narrower than the chip (the Mac's chip shortens in the middle).
    private static Border Chip(Tag tag) => Ui.Chip(tag.Text, tag.Accent);

    // The elapsed time is not part of the key: it changes every second and is updated in place by Tick.
    private static string DetailKey(Job job) => string.Join("\u001f", DetailParts(job).Select(p => (p.Elapsed ? "elapsed" : p.Text) + "|" + p.Tone));

    private static List<LinePart> DetailParts(Job job) => JobLine.Parts(job, Clock.Now(), CultureInfo.CurrentCulture);
}
