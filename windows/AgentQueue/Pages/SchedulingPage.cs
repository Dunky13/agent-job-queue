using System.Globalization;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Pages;

/// <summary>
/// Settings > Scheduling, in the Mac's order and words (<c>SchedulingSettings</c> in <c>QueueSettings.swift</c>): Parallel jobs (the limit), Mode
/// (Fixed or Adaptive) and Headroom (the memory and CPU kept free when Adaptive adds jobs), then the over-headroom notice and what failed or
/// was saved. Go decides every value it can (ADR 0014): the choices and whether each is allowed come from the queue's <c>actions</c>, the
/// headroom, its range and the sentences that refuse a value from <c>settings get</c>; the page lays them out in Windows 11 cards and sends each
/// change through the same <c>agent-heavy</c> commands the Mac uses. A value outside Go's range is refused with Go's sentence and never sent.
/// The headroom is read when the page opens and on Refresh, not with each poll.
/// </summary>
internal sealed partial class SchedulingPage : UserControl
{
    private static readonly AppDestination Destination = AppDestination.All.First(d => d.Id == "scheduling");

    private readonly QueueMonitor monitor;
    private readonly Button refresh;
    private readonly StatusFooter footer = new();

    private readonly Card parallel = new(SchedulingWords.Parallel.Title), mode = new(SchedulingWords.Mode.Title), headroom = new(SchedulingWords.Headroom.Title);
    private readonly ComboBox limitBox = Ui.Named(new ComboBox { MinWidth = 160 }, SchedulingWords.PickerLimitName);
    private readonly ComboBox modeBox = Ui.Named(new ComboBox { MinWidth = 160 }, SchedulingWords.PickerMode);
    private readonly NumberBox memoryBox = HeadroomBox(SchedulingWords.Headroom.Memory), cpuBox = HeadroomBox(SchedulingWords.Headroom.Cpu);
    private readonly StackPanel headroomRows = Ui.Column(Ui.Space(3));
    private readonly TextBlock headroomState = Ui.Secondary("", caption: false), headroomCaption = Ui.Secondary("");
    private readonly NoticeLine overHeadroom = new(), error = new(), notice = new();

    private readonly ScrollViewer scroller;
    private ResourceSettings? settings;
    private ChoiceAction<int>? limitState;
    private ChoiceAction<string>? modeState;
    private string limitKey = "", modeKey = "";
    private int? pendingLimit;
    private string? pendingMode;
    private readonly Dictionary<HeadroomKey, int> unsent = [];
    private readonly Dictionary<FrameworkElement, string> invalid = [];
    private bool reading, changing, saving, listening, updating, readAgain;
    // Counts the starts and ends of headroom writes: a read that began before a write ended may carry the value from before it, and is dropped.
    private int writes;
    // The headroom being sent: its box keeps the person's value until the save settles, whoever redraws the page meanwhile (Refresh, a poll).
    private HeadroomKey? sending;

    public SchedulingPage(QueueMonitor monitor)
    {
        this.monitor = monitor;
        refresh = Ui.Refresh("Refresh");
        refresh.Click += (_, _) => Fault.Run(RefreshNowAsync);

        parallel.Subtitle.Text = SchedulingWords.Parallel.Subtitle;
        parallel.Body.Children.Add(Row(SchedulingWords.Parallel.Row, Framed(limitBox)));
        parallel.Body.Children.Add(Ui.Secondary(Words.Platform(SchedulingWords.Parallel.Caption)));
        mode.Subtitle.Text = SchedulingWords.Mode.Subtitle;
        mode.Body.Children.Add(Row(SchedulingWords.Mode.Row, Framed(modeBox)));
        mode.Body.Children.Add(Ui.Secondary(Words.Platform(SchedulingWords.Mode.Caption)));
        headroom.Subtitle.Text = SchedulingWords.Headroom.Subtitle;
        headroomRows.Children.Add(Row(SchedulingWords.Headroom.Memory, Percent(Framed(memoryBox))));
        headroomRows.Children.Add(Row(SchedulingWords.Headroom.Cpu, Percent(Framed(cpuBox))));
        headroom.Body.Children.Add(headroomState);
        headroom.Body.Children.Add(headroomRows);
        headroom.Body.Children.Add(headroomCaption);

        limitBox.SelectionChanged += (_, _) =>
        {
            if (updating || limitBox.SelectedItem is not ComboBoxItem { Tag: int value } || limitState is null) return;
            Fault.Run(() => ChangeAsync(QueueCommand.Limit(value), limitBox, value, null));
        };
        modeBox.SelectionChanged += (_, _) =>
        {
            if (updating || modeBox.SelectedItem is not ComboBoxItem { Tag: string value } || modeState is null) return;
            Fault.Run(() => ChangeAsync(QueueCommand.Scheduling(value), modeBox, null, value));
        };
        memoryBox.ValueChanged += (_, args) => OnHeadroomEdited(HeadroomKey.Memory, memoryBox, args.NewValue);
        cpuBox.ValueChanged += (_, args) => OnHeadroomEdited(HeadroomKey.Cpu, cpuBox, args.NewValue);

        var body = Ui.Column(Ui.Space(3));
        body.Padding = new Thickness(Ui.Space(5));
        body.MaxWidth = (double)Ui.Resources["AqContentWidth"];
        body.HorizontalAlignment = HorizontalAlignment.Left;
        foreach (UIElement item in new UIElement[] { PageScaffold.Header(Destination, refresh), parallel.Root, mode.Root, headroom.Root, overHeadroom, error, notice }) body.Children.Add(item);

        var page = new Grid();
        page.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        page.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        scroller = new ScrollViewer { Content = body, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };
        page.Children.Add(scroller);
        Grid.SetRow(footer, 1);
        page.Children.Add(footer);
        Content = page;

        // The window caches this page, so it listens while it is on screen, draws what it missed when it returns, and reads the headroom again.
        Loaded += (_, _) =>
        {
            monitor.Changed += Apply;
            listening = true;
            Apply();
            Fault.Run(ReadSettingsAsync);
        };
        Unloaded += (_, _) =>
        {
            monitor.Changed -= Apply;
            listening = false;
        };
    }

    public bool IsListening => listening;

    private static NumberBox HeadroomBox(string title) => Ui.NameParts(Ui.Named(new NumberBox
    {
        SpinButtonPlacementMode = NumberBoxSpinButtonPlacementMode.Inline,
        SmallChange = 1,
        LargeChange = 5,
        // The page checks the value against Go's range and refuses it with Go's sentence; the control does not quietly clamp what was typed.
        ValidationMode = NumberBoxValidationMode.Disabled,
        MinWidth = 140,
    }, SchedulingWords.NameOf(title)), ("UpSpinButton", SchedulingWords.IncreaseOf(title)), ("DownSpinButton", SchedulingWords.DecreaseOf(title)), ("PopupUpSpinButton", SchedulingWords.IncreaseOf(title)), ("PopupDownSpinButton", SchedulingWords.DecreaseOf(title)));

    // A headroom is a whole percent, so the unit follows the box; the box's own name and value carry the meaning, and the sign is hidden from the control view.
    private static StackPanel Percent(Border box)
    {
        var unit = Ui.Secondary("%", caption: false);
        unit.VerticalAlignment = VerticalAlignment.Center;
        AutomationProperties.SetAccessibilityView(unit, AccessibilityView.Raw);
        var row = Ui.Row(Ui.Space(1));
        row.HorizontalAlignment = HorizontalAlignment.Right;
        row.Children.Add(box);
        row.Children.Add(unit);
        return row;
    }

    // A frame that is drawn only while its control is refused: the platform's controls have no invalid look of their own, and a resource set on them
    // after their template loaded is not looked up again. The frame is always as thick, so marking it moves nothing.
    private static Border Framed(FrameworkElement control) => new()
    {
        Child = control,
        BorderThickness = new Thickness(2),
        CornerRadius = Ui.Radius("S"),
        HorizontalAlignment = HorizontalAlignment.Right,
    };

    // One control row, the Windows settings way: the label at the start and its control at the end.
    private static Grid Row(string label, UIElement control)
    {
        var row = new Grid { ColumnSpacing = Ui.Space(3) };
        row.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        row.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var text = Ui.Text(label);
        text.VerticalAlignment = VerticalAlignment.Center;
        // The control carries the name; the label beside it is not read a second time.
        AutomationProperties.SetAccessibilityView(text, AccessibilityView.Raw);
        row.Children.Add(text);
        Grid.SetColumn((FrameworkElement)control, 1);
        row.Children.Add(control);
        return row;
    }

    // Refresh reads the queue and the headroom again, and takes back what the person typed that was refused; a press during a read is dropped, not queued.
    internal async Task RefreshNowAsync()
    {
        ClearMessages();
        unsent.Clear();
        var pending = ReadSettingsAsync();
        await monitor.RefreshAsync();
        await pending;
    }

    private async Task ReadSettingsAsync()
    {
        if (reading)
        {
            // Asked for while another read is in flight: run when that one is over, so it is not lost if that one is dropped.
            readAgain = true;
            return;
        }
        reading = true;
        ShowHeadroom();
        string? problem = null;
        var began = writes;
        try
        {
            var read = await monitor.Backend.ReadSettingsAsync(CancellationToken.None);
            // A save that began or ended meanwhile reads the headroom itself; this older answer must not overwrite it.
            if (began == writes && !saving) settings = read;
        }
        catch (Exception failure) when (failure is ClientException or ContractException or IOException or UnauthorizedAccessException)
        {
            // The headroom read before stays on screen; the failure is told, and announced as the outcome of opening or refreshing.
            problem = failure.Message;
        }
        finally
        {
            reading = false;
        }
        ShowHeadroom();
        if (problem is not null) Fail(Words.Fill(SchedulingWords.ReadFailed, problem), invalidate: null);
        if (readAgain)
        {
            readAgain = false;
            Fault.Run(ReadSettingsAsync);
        }
#if TEST_HOOKS
        firstRead.TrySetResult();
#endif
    }

    private void Apply()
    {
        footer.Show(monitor, busy: changing || saving);
        var snapshot = monitor.Latest;
        var actions = snapshot?.Queue.Actions;
        var online = snapshot is not null && monitor.Error is null;

        // Parallel jobs: Go's choices, the queue's own value. While a change is on its way the person's value stays, so the menu never snaps back.
        limitState = actions?.Limit;
        updating = true;
        try
        {
            var limits = actions?.Limit.Choices ?? [];
            var key = string.Join("|", limits.Select(c => $"{c.Value}:{c.Label}:{c.Enabled}"));
            if (key != limitKey)
            {
                limitBox.Items.Clear();
                foreach (var choice in limits) limitBox.Items.Add(new ComboBoxItem { Content = choice.Label, Tag = choice.Value, IsEnabled = choice.Enabled });
                limitKey = key;
            }
            var shownLimit = pendingLimit ?? snapshot?.Queue.Limit ?? 1;
            limitBox.SelectedItem = limitBox.Items.OfType<ComboBoxItem>().FirstOrDefault(i => i.Tag is int v && v == shownLimit);
            limitBox.IsEnabled = online && actions?.Limit.Enabled == true;
            var help = SchedulingWords.LimitHelp(limits);
            ToolTipService.SetToolTip(limitBox, help);
            AutomationProperties.SetHelpText(limitBox, help);

            // Mode: hidden when Go says the picker is not offered (no scheduler), as the Mac hides it.
            modeState = actions?.Scheduling;
            mode.Root.Visibility = actions is null || actions.Scheduling.Visible ? Visibility.Visible : Visibility.Collapsed;
            var modes = actions?.Scheduling.Choices ?? [];
            var modeChoices = string.Join("|", modes.Select(c => $"{c.Value}:{c.Label}:{c.Enabled}"));
            if (modeChoices != modeKey)
            {
                modeBox.Items.Clear();
                foreach (var choice in modes) modeBox.Items.Add(new ComboBoxItem { Content = choice.Label, Tag = choice.Value, IsEnabled = choice.Enabled });
                modeKey = modeChoices;
            }
            var reported = snapshot?.Scheduler?.Mode.Wire();
            var shownMode = pendingMode ?? reported;
            modeBox.SelectedItem = modeBox.Items.OfType<ComboBoxItem>().FirstOrDefault(i => i.Tag is string v && v == shownMode);
            modeBox.IsEnabled = online && actions?.Scheduling.Enabled == true;
            ToolTipService.SetToolTip(modeBox, Words.Platform(SchedulingWords.PickerModeHelp));
            AutomationProperties.SetHelpText(modeBox, Words.Platform(SchedulingWords.PickerModeHelp));
        }
        finally
        {
            updating = false;
        }

        var template = snapshot?.Scheduler?.OverHeadroomText;
        if (template is null) overHeadroom.Hide();
        else overHeadroom.Show(SystemWords.OverHeadroomNotice(template, snapshot!.Scheduler!.OverHeadroomValues, CultureInfo.CurrentCulture));
        ShowHeadroom();
    }

    private void ShowHeadroom()
    {
        headroomCaption.Text = SchedulingWords.HeadroomCaptionText(settings?.Range);
        headroomState.Text = reading ? SchedulingWords.Reading : SchedulingWords.Unreadable;
        headroomState.Visibility = settings is null ? Visibility.Visible : Visibility.Collapsed;
        headroomRows.Visibility = settings is null ? Visibility.Collapsed : Visibility.Visible;
        if (settings is null) return;
        updating = true;
        try
        {
            foreach (var (key, box, value) in new[] { (HeadroomKey.Memory, memoryBox, settings.HeadroomMemory), (HeadroomKey.Cpu, cpuBox, settings.HeadroomCpu) })
            {
                // Go's range bounds the control; a value somebody typed that was refused stays until it is mended or Refresh takes it back.
                box.Minimum = settings.Range.Min;
                box.Maximum = settings.Range.Max;
                AutomationProperties.SetHelpText(box, settings.Range.Text);
                if (!invalid.ContainsKey(box) && !unsent.ContainsKey(key) && sending != key && (double.IsNaN(box.Value) || (int)box.Value != value)) box.Value = value;
            }
        }
        finally
        {
            updating = false;
        }
    }

    // What the person did to a headroom box: a value inside Go's range is saved, anything else is refused with Go's own sentence and never sent.
    private void OnHeadroomEdited(HeadroomKey key, NumberBox box, double value)
    {
        if (updating || settings is null) return;
        var range = settings.Range;
        if (double.IsNaN(value) || value != Math.Floor(value) || value < range.Min || value > range.Max)
        {
            Fail(SchedulingWords.Refusal(range, key), invalidate: box);
            return;
        }
        ClearMessages();
        Fault.Run(() => SaveAsync(key, (int)value));
    }

    // One write at a time; a newer value for a headroom replaces one that was not sent yet, so holding the stepper is not a queue of writes.
    private async Task SaveAsync(HeadroomKey key, int percent)
    {
        unsent[key] = percent;
        if (saving) return;
        saving = true;
        footer.Show(monitor, busy: true);
        try
        {
            while (unsent.Count > 0)
            {
                var (next, value) = unsent.First();
                unsent.Remove(next);
                await SaveOneAsync(next, value);
                // Once the save has settled its box is drawn like any other: what the page holds now, unless a newer value waits to be sent.
                ShowHeadroom();
            }
        }
        finally
        {
            saving = false;
            footer.Show(monitor, busy: changing);
#if TEST_HOOKS
            done?.TrySetResult();
#endif
        }
    }

    private async Task SaveOneAsync(HeadroomKey key, int percent)
    {
        var box = key == HeadroomKey.Memory ? memoryBox : cpuBox;
        writes++;
        sending = key;
        try
        {
            string sentence;
            try
            {
                sentence = await monitor.Backend.ChangeAsync(QueueCommand.Headroom(key, percent), CancellationToken.None);
            }
            catch (Exception failure) when (failure is ClientException or ContractException or IOException or UnauthorizedAccessException)
            {
                // Go refused it: Go's value shows again, with the failure in the Mac's words.
                unsent.Remove(key);
                updating = true;
                box.Value = key == HeadroomKey.Memory ? settings!.HeadroomMemory : settings!.HeadroomCpu;
                updating = false;
                Fail(Words.Fill(SchedulingWords.SaveFailed, failure.Message), invalidate: box);
                return;
            }
            // Go accepted it. Reading it back is a separate step: its failure is a failed read, not a failed save, and the box keeps the value that was sent.
            Saved(sentence);
            settings = new ResourceSettings
            {
                HeadroomMemory = key == HeadroomKey.Memory ? percent : settings!.HeadroomMemory,
                HeadroomCpu = key == HeadroomKey.Cpu ? percent : settings!.HeadroomCpu,
                Range = settings!.Range,
            };
            try
            {
                settings = await monitor.Backend.ReadSettingsAsync(CancellationToken.None);
            }
            catch (Exception failure) when (failure is ClientException or ContractException or IOException or UnauthorizedAccessException)
            {
                // The save stands and its sentence stays beside this one.
                Fail(Words.Fill(SchedulingWords.ReadFailed, failure.Message), invalidate: null, keepNotice: true);
            }
            ShowHeadroom();
        }
        finally
        {
            writes++;
            sending = null;
        }
    }

    private async Task ChangeAsync(QueueCommand command, FrameworkElement control, int? limit, string? modeValue)
    {
        if (changing)
        {
            // One change at a time; the menu goes back to the queue's value and the person is told why.
            Fail(SchedulingWords.StillApplying, invalidate: null);
            Apply();
            return;
        }
        ClearMessages();
        changing = true;
        pendingLimit = limit ?? pendingLimit;
        pendingMode = modeValue ?? pendingMode;
        footer.Show(monitor, busy: true);
        try
        {
            Saved(await monitor.Backend.ChangeAsync(command, CancellationToken.None));
        }
        catch (Exception failure) when (failure is ClientException or ContractException or IOException or UnauthorizedAccessException)
        {
            Fail(failure.Message, invalidate: control);
        }
        finally
        {
            changing = false;
            pendingLimit = null;
            pendingMode = null;
        }
        await monitor.RefreshAsync();
        Apply();
#if TEST_HOOKS
        done?.TrySetResult();
#endif
    }

    // What went wrong, in one line, and said to a screen reader as the outcome of what was just done; the control it is about is marked invalid.
    private void Fail(string sentence, FrameworkElement? invalidate, bool keepNotice = false)
    {
        if (!keepNotice) notice.Hide();
        error.Show(sentence);
        error.Say(refusal: true);
        // The window can be short: a refusal below the fold is brought into view.
        error.StartBringIntoView(new BringIntoViewOptions { AnimationDesired = false });
        if (invalidate is not null)
        {
            invalid[invalidate] = sentence;
            Mark(invalidate, sentence);
        }
    }

    private void Saved(string sentence)
    {
        error.Hide();
        notice.Show(sentence, Tone.Neutral, NoticeLine.Done);
        notice.Say(refusal: false);
    }

    private void ClearMessages()
    {
        error.Hide();
        notice.Hide();
        foreach (var control in invalid.Keys.ToList()) Mark(control, null);
        invalid.Clear();
    }

    // UI Automation's own words for it: the control's data is not valid, and its status says why. Its frame takes the caution color, the one the sentence is in.
    private static void Mark(FrameworkElement control, string? sentence)
    {
        AutomationProperties.SetIsDataValidForForm(control, sentence is null);
        AutomationProperties.SetItemStatus(control, sentence ?? "");
        // The frame's brush comes from a style whose setter is a theme resource, so it follows the theme the window is in, not the one it started in.
        if (control.Parent is Border frame) frame.Style = sentence is null ? null : Ui.Style("AqInvalidFrameStyle");
    }
}
