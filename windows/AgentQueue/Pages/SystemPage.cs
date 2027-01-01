using System.Globalization;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;
using Microsoft.UI.Xaml.Media;

namespace AgentQueue.Pages;

/// <summary>
/// The System page: this computer's resources as the scheduler sees them, in the Mac's order and words (<c>SystemSection.swift</c>): Resources
/// (the memory and CPU meters with the headroom mark, the swap brake, the swap line), the over-headroom notice with its link to Scheduling,
/// Using the most (the apps taking the memory or CPU, with Go's suggestions) and Queue advice. Go decides every word, tone, share and
/// suggestion (ADR 0014); the page only lays them out, in Windows 11 cards over the page's column. It is built once and updated in place, and
/// listens to the monitor while it is on screen. The advice is read when the page opens and on Refresh, not with each poll.
/// </summary>
internal sealed partial class SystemPage : UserControl
{
    private static readonly AppDestination Destination = AppDestination.All.First(d => d.Id == "system");

    private readonly QueueMonitor monitor;
    private readonly Action openScheduling;
    private readonly Button refresh, askAgent;
    private readonly AssistSession assist;
    private AssistDialog? assistDialog;
    private bool openAssistOnLoad;
#if TEST_HOOKS
    private bool sendAssistOnOpen;
#endif
    private readonly StatusFooter footer = new();

    private readonly StackPanel unavailable = Ui.Column(Ui.Space(1));
    private readonly TextBlock unavailableMessage = Ui.Secondary("", caption: false);
    private readonly StackPanel content = Ui.Column(Ui.Space(3));

    private readonly Card resources = new(SystemWords.Resources);
    private readonly MeterBlock memory = new(SystemWords.Memory), cpu = new(SystemWords.Cpu);
    private readonly StackPanel host = Ui.Column(Ui.Space(3));
    private readonly TextBlock hostUnavailable = Ui.Secondary(SystemWords.HostUnavailable, caption: false);
    private readonly AccessibleGroup brakeGroup = new() { Spacing = 0 };
    private readonly TextBlock brakeLabel = Ui.Text(SystemWords.SwapBrake, "BodyStrongTextBlockStyle"), brakeWord = Ui.Text(""), brakeDetail = Ui.Secondary("", caption: false);
    private readonly TextBlock swapLine = Ui.Secondary("");
    private readonly AccessibleGroup schedulerNowGroup = new() { Spacing = 0 };
    private readonly TextBlock schedulerNowLabel = Ui.Text(SystemWords.SchedulerNow, "BodyStrongTextBlockStyle"), schedulerNowReason = Ui.Text("", tone: Ui.ToneStyle(Tone.Caution));

    private readonly InfoBar overHeadroom = new() { Severity = InfoBarSeverity.Warning, IsClosable = false, IsOpen = false, Visibility = Visibility.Collapsed };
    private readonly HyperlinkButton overHeadroomLink = new() { Content = SystemWords.OverHeadroomLink };

    private readonly Card hogs = new(SystemWords.HogsTitle);
    private readonly AccessibleList hogList = new() { Spacing = 0 };
    private readonly StackPanel hogEmpty = Ui.Column(Ui.Space(1));
    private readonly TextBlock hogEmptyTitle = Ui.Text("", "BodyStrongTextBlockStyle"), hogEmptyMessage = Ui.Secondary("", caption: false);

    private readonly Card adviceCard = new(SystemWords.AdviceTitle);
    private readonly AccessibleGroup adviceHeadline = new() { Spacing = 0 };
    private readonly TextBlock adviceWord = Ui.Text(""), adviceReason = Ui.Text(""), adviceSignals = Ui.Secondary(""), adviceOther = Ui.Secondary(Words.Platform(SystemWords.AdviceOtherApps)), adviceNone = Ui.Secondary("", caption: false);
    private readonly StackPanel adviceFoot = Ui.Row(Ui.Space(1));
    private readonly HyperlinkButton adviceLink = new() { Content = SystemWords.AdviceLink };
    private readonly InfoBar statusError = new() { Severity = InfoBarSeverity.Error, IsClosable = false, IsOpen = false, Visibility = Visibility.Collapsed };
    private readonly InfoBar adviceError = new() { Severity = InfoBarSeverity.Error, IsClosable = false, IsOpen = false, Visibility = Visibility.Collapsed };

    private readonly ScrollViewer scroller;
    private Advice? advice;
    private string? adviceProblem;
    private bool reading, listening;
    private string hogsKey = "";
    private Tone? brakeTone, adviceTone;

    public SystemPage(QueueMonitor monitor, Action openScheduling, AssistSession assist, bool openAssist = false, bool sendAssist = false)
    {
        this.monitor = monitor;
        this.openScheduling = openScheduling;
        this.assist = assist;
        openAssistOnLoad = openAssist;
#if TEST_HOOKS
        sendAssistOnOpen = sendAssist;
#endif
        refresh = Ui.Refresh("Refresh");
        refresh.Click += (_, _) => Fault.Run(RefreshNowAsync);
        // Ask agent sits in the System section's header, before Refresh (the Mac puts its button in the section's toolbar).
        askAgent = Ui.Named(new Button { Content = AssistWords.Title }, AssistWords.Title);
        ToolTipService.SetToolTip(askAgent, AssistWords.Help);
        AutomationProperties.SetHelpText(askAgent, AssistWords.Help);
        askAgent.Click += (_, _) => OpenAssist();
        var actions = Ui.Row(Ui.Space(2));
        actions.Children.Add(askAgent);
        actions.Children.Add(refresh);

        var empty = Ui.Row(Ui.Space(3));
        empty.Children.Add(new FontIcon { Glyph = "\uE7F4", FontSize = 24, VerticalAlignment = VerticalAlignment.Top });
        var emptyText = Ui.Column(Ui.Space(1));
        emptyText.Children.Add(Ui.Text(SystemWords.Unavailable.Title, "BodyStrongTextBlockStyle"));
        emptyText.Children.Add(unavailableMessage);
        empty.Children.Add(emptyText);
        unavailable.Children.Add(empty);

        // Resources.
        host.Children.Add(memory.Root);
        host.Children.Add(cpu.Root);
        brakeGroup.Children.Add(Flow(brakeLabel, brakeWord, brakeDetail));
        host.Children.Add(brakeGroup);
        host.Children.Add(swapLine);
        resources.Body.Children.Add(host);
        resources.Body.Children.Add(hostUnavailable);
        schedulerNowGroup.Children.Add(Flow(schedulerNowLabel, schedulerNowReason));
        resources.Body.Children.Add(schedulerNowGroup);

        overHeadroomLink.Click += (_, _) => this.openScheduling();
        AutomationProperties.SetName(overHeadroomLink, SystemWords.OverHeadroomLink);
        overHeadroom.ActionButton = overHeadroomLink;

        // Using the most.
        hogs.Subtitle.Text = Words.Platform(SystemWords.HogsSubtitle);
        AutomationProperties.SetName(hogList, SystemWords.HogsTitle);
        var hogIcon = Ui.Row(Ui.Space(2));
        hogIcon.Children.Add(new FontIcon { Glyph = "\uE73E", FontSize = 20, VerticalAlignment = VerticalAlignment.Top });
        var hogText = Ui.Column(Ui.Space(1));
        hogText.Children.Add(hogEmptyTitle);
        hogText.Children.Add(hogEmptyMessage);
        hogIcon.Children.Add(hogText);
        hogEmpty.Children.Add(hogIcon);
        hogs.Body.Children.Add(hogList);
        hogs.Body.Children.Add(hogEmpty);

        // Queue advice.
        adviceCard.Subtitle.Text = SystemWords.AdviceSubtitle;
        adviceHeadline.Children.Add(Flow(adviceWord, adviceReason));
        adviceLink.Click += (_, _) => this.openScheduling();
        AutomationProperties.SetName(adviceLink, SystemWords.AdviceLink);
        adviceFoot.Children.Add(Ui.Secondary(SystemWords.AdviceOnly));
        adviceFoot.Children.Add(adviceLink);
        adviceFoot.VerticalAlignment = VerticalAlignment.Center;
        foreach (UIElement item in new UIElement[] { adviceHeadline, adviceSignals, adviceOther, adviceFoot, adviceNone }) adviceCard.Body.Children.Add(item);

        foreach (var text in new TextBlock[] { brakeLabel, brakeWord, brakeDetail, schedulerNowLabel, schedulerNowReason, adviceWord, adviceReason })
            AutomationProperties.SetAccessibilityView(text, AccessibilityView.Raw);

        foreach (UIElement item in new UIElement[] { resources.Root, overHeadroom, hogs.Root, adviceCard.Root }) content.Children.Add(item);
        var body = Ui.Column(Ui.Space(3));
        body.Padding = new Thickness(Ui.Space(5));
        body.MaxWidth = (double)Ui.Resources["AqContentWidth"];
        body.HorizontalAlignment = HorizontalAlignment.Left;
        foreach (UIElement item in new UIElement[] { PageScaffold.Header(Destination, actions), statusError, unavailable, content, adviceError }) body.Children.Add(item);

        var page = new Grid();
        page.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        page.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        scroller = new ScrollViewer { Content = body, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };
        page.Children.Add(scroller);
        Grid.SetRow(footer, 1);
        page.Children.Add(footer);
        Content = page;

        // The window caches this page, so it listens while it is on screen, draws what it missed when it returns, and reads the advice again.
        Loaded += (_, _) =>
        {
            monitor.Changed += Apply;
            listening = true;
            Apply();
            Fault.Run(ReadAdviceAsync);
            // A recorded run opens Ask agent as a person would, once the page is on screen.
            if (openAssistOnLoad)
            {
                openAssistOnLoad = false;
                OpenAssist();
            }
        };
        Unloaded += (_, _) =>
        {
            monitor.Changed -= Apply;
            listening = false;
        };
    }

    public bool IsListening => listening;

    // One dialog at a time; it asks Go for the report as it opens, and nothing is run until its Send.
    private void OpenAssist()
    {
        if (assistDialog is not null || XamlRoot is null || DialogGate.IsOpen(XamlRoot)) return;
        var opened = new AssistDialog(assist, XamlRoot);
        assistDialog = opened;
#if TEST_HOOKS
        // A recorded run that sends does it as the person does, once the report is on screen.
        if (sendAssistOnOpen)
        {
            sendAssistOnOpen = false;
            Fault.Run(opened.SendWhenReadyAsync);
        }
#endif
        Fault.Run(async () =>
        {
            try
            {
                await opened.ShowAsync();
            }
            finally
            {
                assistDialog = null;
            }
        });
    }

    /// <summary>The open Ask agent dialog, if there is one; the launch check reads and drives it.</summary>
    internal AssistDialog? Assistance => assistDialog;

    // Refresh reads the queue and the advice again; a press during a read is dropped, not queued, and the button stays enabled so the keyboard keeps it.
    internal async Task RefreshNowAsync()
    {
        var advicePending = ReadAdviceAsync();
        await monitor.RefreshAsync();
        await advicePending;
    }

    private async Task ReadAdviceAsync()
    {
        if (reading) return;
        reading = true;
        ShowAdvice();
        try
        {
            advice = await monitor.Backend.ReadAdviceAsync(CancellationToken.None);
            adviceProblem = null;
        }
        catch (Exception error) when (error is ClientException or ContractException or IOException or UnauthorizedAccessException)
        {
            // The advice read before stays on screen; the failure is told at the foot of the page.
            adviceProblem = Words.Fill(SchedulingWords.AdviceReadFailed, error.Message); // the Mac's words for it (schedulingPage.readFailed)
        }
        finally
        {
            reading = false;
        }
        ShowAdvice();
#if TEST_HOOKS
        firstAdvice.TrySetResult();
#endif
    }

    private void Apply()
    {
        try
        {
            Apply(monitor.Latest);
        }
        catch (ContractException error)
        {
            // What the queue sent could not be drawn: that is the queue's problem, told on its own, and a good advice read does not clear it.
            statusError.Message = error.Message;
            statusError.IsOpen = true;
            statusError.Visibility = Visibility.Visible;
            return;
        }
        statusError.IsOpen = false;
        statusError.Visibility = Visibility.Collapsed;
    }

    private void Apply(Snapshot? snapshot)
    {
        footer.Show(monitor, busy: false);
        var scheduler = snapshot?.Scheduler;
        unavailable.Visibility = scheduler is null ? Visibility.Visible : Visibility.Collapsed;
        content.Visibility = scheduler is null ? Visibility.Collapsed : Visibility.Visible;
        // The Mac's two reasons: the queue cannot be read, or its controller is too old to report resources.
        unavailableMessage.Text = snapshot is null ? SystemWords.Unavailable.NoQueue : SystemWords.Unavailable.OldController;
        if (snapshot is null || scheduler is null) return;

        var culture = CultureInfo.CurrentCulture;
        resources.Subtitle.Text = scheduler.Summary;
        resources.Subtitle.Visibility = scheduler.Summary.Length > 0 ? Visibility.Visible : Visibility.Collapsed;
        if (scheduler.Host is { } measured)
        {
            host.Visibility = Visibility.Visible;
            hostUnavailable.Visibility = Visibility.Collapsed;
            memory.Show(SystemMeters.Memory(snapshot, scheduler, measured, culture));
            cpu.Show(SystemMeters.Cpu(snapshot, scheduler, measured, culture));
            ShowBrake(scheduler.BrakeState);
            swapLine.Text = SystemWords.SwapText(measured, culture);
        }
        else
        {
            host.Visibility = Visibility.Collapsed;
            hostUnavailable.Visibility = Visibility.Visible;
        }
        // Only while the controller is unavailable or still collecting: otherwise the brake and the notice say it.
        var now = !scheduler.Available && scheduler.Reason.Length > 0;
        schedulerNowGroup.Visibility = now ? Visibility.Visible : Visibility.Collapsed;
        if (now)
        {
            schedulerNowReason.Text = scheduler.Reason;
            AutomationProperties.SetName(schedulerNowGroup, schedulerNowLabel.Text + ". " + scheduler.Reason);
        }

        var notice = scheduler.OverHeadroomText is { } template ? SystemWords.OverHeadroomNotice(template, scheduler.OverHeadroomValues, culture) : null;
        overHeadroom.Message = notice ?? "";
        overHeadroom.IsOpen = notice is not null;
        overHeadroom.Visibility = notice is not null ? Visibility.Visible : Visibility.Collapsed;

        ShowHogs(scheduler.Hogs, culture);
        ShowAdvice();
    }

    // The brake in plain words, with the tone Go gave it. A controller that sends none has nothing to say, so no row stands in for it.
    private void ShowBrake(BrakeState? state)
    {
        brakeGroup.Visibility = state is null ? Visibility.Collapsed : Visibility.Visible;
        if (state is null) return;
        brakeWord.Text = state.Word;
        brakeDetail.Text = state.Detail;
        if (brakeTone != state.Tone)
        {
            brakeWord.Style = Ui.ToneStyle(state.Tone, strong: true);
            brakeTone = state.Tone;
        }
        AutomationProperties.SetName(brakeGroup, string.Join(". ", new[] { SystemWords.SwapBrake, state.Word, state.Detail }.Where(part => part.Length > 0)));
    }

    // The hog rows are rebuilt only when what they show changed, so an update that moves nothing here keeps a selection inside one.
    private void ShowHogs(List<Hog>? list, CultureInfo culture)
    {
        var key = list is null ? "none" : string.Join("\u001e", list.Select(h => $"{h.Category}|{h.Name}|{h.MemoryBytes}|{h.CpuCores}|{h.Processes}|{h.Suggestion}"));
        var empty = list is null || list.Count == 0;
        hogList.Visibility = empty ? Visibility.Collapsed : Visibility.Visible;
        hogEmpty.Visibility = empty ? Visibility.Visible : Visibility.Collapsed;
        var words = list is null ? SystemWords.HogsNone : SystemWords.HogsUnnamed;
        hogEmptyTitle.Text = words.Title;
        hogEmptyMessage.Text = Words.Platform(words.Message);
        if (key == hogsKey) return;
        hogsKey = key;
        hogList.Children.Clear();
        if (list is null) return;
        for (var i = 0; i < list.Count; i++)
        {
            if (i > 0) hogList.Children.Add(new Border { Style = Ui.Style("AqDividerStyle") });
            hogList.Children.Add(HogRow(list[i], i + 1, list.Count, culture));
        }
    }

    // An app or category using much of this computer, with what to do about it. A row opens nothing, so it is not a button; to a screen reader it is
    // one item named for what it shows, and the suggestion's text can be selected and copied.
    private static AccessibleItem HogRow(Hog hog, int position, int size, CultureInfo culture)
    {
        var row = new AccessibleItem { Padding = new Thickness(0, Ui.Space(2), 0, Ui.Space(2)), RowSpacing = Ui.Space(1) };
        row.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        row.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        row.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        row.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var name = Ui.Text(hog.Name, "BodyStrongTextBlockStyle");
        var category = SystemWords.Category(hog.Category);
        var chip = Ui.Chip(category);
        var detail = Ui.Secondary(SystemWords.HogDetailText(hog, culture));
        detail.TextWrapping = TextWrapping.NoWrap;
        detail.VerticalAlignment = VerticalAlignment.Center;
        var title = new FlowPanel { Spacing = Ui.Space(2) };
        title.Children.Add(name);
        title.Children.Add(chip);
        row.Children.Add(title);
        Grid.SetColumn(detail, 1);
        row.Children.Add(detail);
        if (hog.Suggestion is { Length: > 0 } suggestion)
        {
            var text = Ui.Secondary(suggestion);
            text.IsTextSelectionEnabled = true;
            Grid.SetRow(text, 1);
            Grid.SetColumnSpan(text, 2);
            row.Children.Add(text);
        }
        // A Border has no peer to hide, so its label is what is hidden: the category is in the row's name already.
        foreach (var part in new UIElement[] { name, chip.Child, detail }) AutomationProperties.SetAccessibilityView(part, AccessibilityView.Raw);
        var named = $"{hog.Name}, {category}, {SystemWords.HogDetailText(hog, culture)}";
        // The suggestion is the row's own child, selectable and read once there; the name carries what the other parts say.
        AutomationProperties.SetName(row, named);
        AutomationProperties.SetPositionInSet(row, position);
        AutomationProperties.SetSizeOfSet(row, size);
        return row;
    }

    private void ShowAdvice()
    {
        var culture = CultureInfo.CurrentCulture;
        if (advice is { } current)
        {
            adviceWord.Text = current.Word;
            adviceReason.Text = current.Reason;
            if (adviceTone != current.Tone)
            {
                adviceWord.Style = Ui.ToneStyle(current.Tone, strong: true);
                adviceTone = current.Tone;
            }
            adviceSignals.Text = SystemWords.AdviceSignalsText(current.Signals, culture);
            AutomationProperties.SetName(adviceHeadline, current.Word + ". " + current.Reason);
        }
        adviceHeadline.Visibility = adviceSignals.Visibility = adviceFoot.Visibility = advice is null ? Visibility.Collapsed : Visibility.Visible;
        adviceOther.Visibility = advice is { OtherAppsPressure: true } ? Visibility.Visible : Visibility.Collapsed;
        adviceNone.Visibility = advice is null ? Visibility.Visible : Visibility.Collapsed;
        adviceNone.Text = reading ? SystemWords.AdviceReading : SystemWords.AdviceNone;
        adviceError.Message = adviceProblem ?? "";
        adviceError.IsOpen = adviceProblem is not null;
        adviceError.Visibility = adviceProblem is not null ? Visibility.Visible : Visibility.Collapsed;
    }

#if TEST_HOOKS
    /// <summary>What the launch check reads back: each named check and what the page showed for it.</summary>
    internal sealed record SystemProof(Dictionary<string, bool> Checks, Dictionary<string, string> Seen, string? Error);

    private readonly TaskCompletionSource firstAdvice = new(TaskCreationOptions.RunContinuationsAsynchronously);

    private static async Task Bounded(Task task, string step)
    {
        try
        {
            await task.WaitAsync(TimeSpan.FromSeconds(10));
        }
        catch (TimeoutException)
        {
            throw new TimeoutException($"the System proof gave up waiting for: {step}");
        }
    }

    // A change as the daemon makes it: the recorded queue is replaced and read, and the page has drawn what it announced when this returns.
    private async Task ReplaceAsync(System.Text.Json.Nodes.JsonObject status)
    {
        var fixture = (FixtureBackend)monitor.Backend;
        var announced = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void Announce() => announced.TrySetResult();
        monitor.Changed += Announce;
        try
        {
            fixture.Replace(status.ToJsonString());
            _ = monitor.RefreshAsync();
            await Bounded(announced.Task, "the monitor to announce a replaced status");
        }
        finally
        {
            monitor.Changed -= Announce;
        }
        UpdateLayout();
        await Task.Yield();
    }

    private static System.Text.Json.Nodes.JsonObject Edit(string raw, Action<System.Text.Json.Nodes.JsonObject> edit)
    {
        var root = System.Text.Json.Nodes.JsonNode.Parse(raw)!.AsObject();
        edit(root);
        return root;
    }

    private static string Describe(object? element) => element switch
    {
        null => "nothing",
        Button button => "button " + AutomationProperties.GetName(button),
        HyperlinkButton link => "link " + AutomationProperties.GetName(link),
        TextBlock text => "text " + text.Text[..Math.Min(24, text.Text.Length)],
        FrameworkElement other => other.GetType().Name,
        _ => element.GetType().Name,
    };

    private static string Names(Panel list) => string.Join(" | ", list.Children.OfType<AccessibleItem>().Select(row => AutomationProperties.GetName(row)));

    /// <summary>
    /// The page's proof, through its real controls and UI Automation providers: the meters are progress bars with a name and a read-only
    /// value, the rows are list items in Go's order, the keyboard reaches Refresh, the notice's link, the suggestions and the advice's link in
    /// that order, Refresh reads the advice again and an update does not, a failed read is told, and every state the Mac has (no hogs, none
    /// large enough to name, no pressure, no host, no notice, no controller) is drawn in its words.
    /// </summary>
    internal async Task<SystemProof> ProveAsync()
    {
        var checks = new Dictionary<string, bool>();
        var seen = new Dictionary<string, string>();
        string? error = null;
        try
        {
            await ProveStepsAsync(checks, seen);
        }
        catch (Exception failure)
        {
            // What had passed stays in the report with the failure, so a first run shows how far the page got.
            error = failure.ToString();
        }
        return new SystemProof(checks, seen, error);
    }

    private async Task ProveStepsAsync(Dictionary<string, bool> checks, Dictionary<string, string> seen)
    {
        var fixture = (FixtureBackend)monitor.Backend;
        void Check(string what, bool ok) => checks[what] = ok;
        var original = monitor.LatestRaw ?? throw new InvalidOperationException("The System proof needs a recorded status.");
        var scheduler = monitor.Latest!.Scheduler!;
        await Bounded(firstAdvice.Task, "the advice to be read once");
        UpdateLayout();

        // The meters, as UI Automation reads them.
        foreach (var (name, block, expectedValue, mark) in new[] { (SystemWords.Memory, memory, 0.925, true), (SystemWords.Cpu, cpu, 0.3125, true) })
        {
            var peer = FrameworkElementAutomationPeer.CreatePeerForElement(block.Bar);
            var range = peer.GetPattern(PatternInterface.RangeValue) as Microsoft.UI.Xaml.Automation.Provider.IRangeValueProvider;
            seen[name + " meter"] = $"{peer.GetAutomationControlType()}, '{peer.GetName()}', value {range?.Value}";
            Check($"{name} is a progress bar to UI Automation", peer.GetAutomationControlType() == AutomationControlType.ProgressBar);
            Check($"{name} has its name, the state, the legend and the headroom", peer.GetName().StartsWith(name + ". ", StringComparison.Ordinal) && peer.GetName().EndsWith(". Headroom 10%", StringComparison.Ordinal));
            Check($"{name} exposes a read-only value from 0 to 1", range is { IsReadOnly: true, Minimum: 0, Maximum: 1 } && Math.Abs(range.Value - expectedValue) < 0.001);
            Check($"{name} draws the headroom mark", block.Bar.MarkShown == mark);
        }
        Check("the memory meter says Go's pressure word", memory.Shown.State == "Pressure high");
        Check("the memory legend is the Mac's with this computer's numbers", memory.Shown.Legend == "Queue jobs 1 GiB · other apps 13.8 GiB · 1.2 GiB free of 16 GiB");
        Check("the CPU legend is the Mac's", cpu.Shown.Legend == "Queue jobs 1.5 CPU cores · other apps 1 CPU core · 8 cores");
        Check("the swap brake is Go's word and detail", brakeGroup.Visibility == Visibility.Visible && brakeWord.Text == scheduler.BrakeState!.Word && brakeDetail.Text == scheduler.BrakeState.Detail);
        Check("the swap line is the Mac's, collecting rates", swapLine.Text == "Swap 1 GiB used · disk 20 GiB free · collecting rates");
        Check("the over-headroom notice has its numbers and its link", overHeadroom.IsOpen && overHeadroom.Message.Contains("1.2 GiB of memory is free (7%)", StringComparison.Ordinal) && overHeadroomLink.Visibility == Visibility.Visible);
        Check("the subtitle of Using the most names this computer", hogs.Subtitle.Text == "Listed while the computer is short of memory or CPU");
        var rows = hogList.Children.OfType<AccessibleItem>().ToList();
        seen["hog rows"] = Names(hogList);
        Check("the hogs are Go's list, in Go's order", rows.Count == scheduler.Hogs!.Count && rows.Select((row, i) => AutomationProperties.GetName(row).StartsWith(scheduler.Hogs[i].Name + ", ", StringComparison.Ordinal)).All(ok => ok));
        Check("each hog row is a list item with its place in the set", rows.Select((row, i) => FrameworkElementAutomationPeer.CreatePeerForElement(row) is { } peer
            && peer.GetAutomationControlType() == AutomationControlType.ListItem && peer.GetPositionInSet() == i + 1 && peer.GetSizeOfSet() == rows.Count).All(ok => ok));
        Check("the chips are the Mac's category words", string.Join(",", rows.Select(row => AutomationProperties.GetName(row).Split(", ")[1])) == "Containers,Browsers,App,Queue jobs");
        // Read once: the suggestion is the row's selectable child and is not repeated in the row's name.
        var suggestionText = rows[0].Children.OfType<TextBlock>().Where(text => text.IsTextSelectionEnabled).Select(text => text.Text).SingleOrDefault();
        Check("a hog's row carries Go's suggestion as its own text", suggestionText == scheduler.Hogs[0].Suggestion);
        Check("a chip's label is hidden from the control view, so the category is read once", rows.All(row => row.Children.OfType<FlowPanel>().Single().Children.OfType<Border>().Single().Child is UIElement label && AutomationProperties.GetAccessibilityView(label) == AccessibilityView.Raw));
        Check("the suggestion is not read twice", !AutomationProperties.GetName(rows[0]).Contains(scheduler.Hogs[0].Suggestion!, StringComparison.Ordinal));
        Check("the hog list is a list to UI Automation", FrameworkElementAutomationPeer.CreatePeerForElement(hogList).GetAutomationControlType() == AutomationControlType.List);
        Check("the advice is Go's word and reason", advice is not null && adviceWord.Text == advice.Word && adviceReason.Text == advice.Reason && adviceSignals.Text == "40 finished jobs · at the limit 15% of the time · 5m waiting · 0 kills");
        Check("the footer says the last change", footer.Text.StartsWith("Last change ", StringComparison.Ordinal));
        Check("the page is listening to the monitor", listening);

        // The meter's parts can be told apart in this theme: each brush resolved as the theme gives it and laid over what is under it, as the bar is,
        // over the page and over the page with the navigation view's layer (the window is Mica, which these two bracket). WCAG 1.4.11 asks 3:1 of
        // the parts of a graphic against what touches them, so every pair is held to that, except the queue's share against other apps' share: those
        // are the same lightness for some accents in every theme, so the bar puts a gap between them (checked here) and the legend and name carry the
        // numbers; the ratio is reported, not required. Accents are the user's, so the queue's share is also tried in fixed accents of both ends of the range.
        var parts = memory.Bar.Parts;
        var dark = Application.Current.RequestedTheme == ApplicationTheme.Dark;
        var fixedAccents = dark ? new[] { new Rgba(0x60, 0xCD, 0xFF), new Rgba(0xFF, 0xB9, 0x00), new Rgba(0xC9, 0xA3, 0xF0), new Rgba(0x9A, 0xE6, 0x9A) }
            : new[] { new Rgba(0x00, 0x5A, 0x9E), new Rgba(0xC4, 0x2B, 0x1C), new Rgba(0x7A, 0x2B, 0xA3), new Rgba(0x8E, 0x6A, 0x00) };
        var page = Resolve((SolidColorBrush)Ui.Resources["SolidBackgroundFillColorBaseBrush"], 1, new Rgba(0, 0, 0));
        var shares = memory.Bar.Shares;
        var markAt = 1 - scheduler.Headroom!.MemoryShare;
        double Ratio(Rgba a, Rgba b) => Contrast.Ratio(a, b);
        foreach (var (backdrop, under) in new[] { ("page", page), ("page and layer", Resolve((SolidColorBrush)Ui.Resources["LayerFillColorDefaultBrush"], 1, page)) })
        {
            var card = Resolve((SolidColorBrush)Ui.Resources["CardBackgroundFillColorDefaultBrush"], 1, under);
            var track = Resolve(parts.Track.Background, parts.Track.Opacity, card);
            var outline = Resolve(parts.Track.BorderBrush, parts.Track.Opacity, card);
            var (queuePart, otherPart) = (Resolve(parts.Queue.Background, parts.Queue.Opacity, track), Resolve(parts.Other.Background, parts.Other.Opacity, track));
            var (markFill, markEdge) = (Resolve(parts.Mark.Fill, 1, track), Resolve(parts.Mark.Stroke, 1, track));
            var beneath = markAt < shares.Queue ? queuePart : markAt < shares.Queue + shares.Other ? otherPart : track;
            seen["meter contrast over " + backdrop] = FormattableString.Invariant($"queue/other {Ratio(queuePart, otherPart):0.00} (not required), other/free {Ratio(otherPart, track):0.00}, queue/free {Ratio(queuePart, track):0.00}, outline/card {Ratio(outline, card):0.00}, mark/beneath {Ratio(markFill, beneath):0.00} with edge {Ratio(markEdge, beneath):0.00}, mark/card {Ratio(markFill, card):0.00} with edge {Ratio(markEdge, card):0.00}; accents {string.Join(", ", fixedAccents.Select(accent => Ratio(accent, track).ToString("0.00", CultureInfo.InvariantCulture)))}");
            Check($"other apps' share shows against the free part, at least 3:1 (over the {backdrop})", Ratio(otherPart, track) >= 3);
            Check($"the queue's share shows against the free part, at least 3:1 (over the {backdrop})", Ratio(queuePart, track) >= 3);
            Check($"every fixed accent shows against the free part, at least 3:1 (over the {backdrop})", fixedAccents.All(accent => Ratio(accent, track) >= 3));
            Check($"the bar's outline shows its extent against the card, at least 3:1 (over the {backdrop})", Ratio(outline, card) >= 3);
            Check($"the headroom mark shows against the part it sits on, by its fill or its edge, at least 3:1 (over the {backdrop})", Math.Max(Ratio(markFill, beneath), Ratio(markEdge, beneath)) >= 3);
            Check($"the headroom mark shows against the card where it stands out of the bar, at least 3:1 (over the {backdrop})", Math.Max(Ratio(markFill, card), Ratio(markEdge, card)) >= 3);
        }
        Check("the queue's share and other apps' share are separated by a gap, not by color alone", parts.Queue.Visibility == Visibility.Visible && parts.Other.Margin.Left >= CapacityMeterView.Gap);
        // A contrast theme is the platform's to switch on, which the launch check cannot; its mapping is owned here and has to exist (a test holds it to the system colors' contrast).
        var contrastKeys = new[] { "AqMeterQueueBrush", "AqMeterOtherBrush", "AqMeterTrackBrush", "AqMeterOutlineBrush", "AqMeterMarkBrush", "AqMeterMarkOutlineBrush" };
        Check("the meter has its own contrast-theme colors", contrastKeys.All(key => HasHighContrast(Application.Current.Resources, key)));

        // The keyboard: Tab from Refresh.
        _ = refresh.Focus(FocusState.Keyboard);
        var order = new List<string> { Describe(FocusManager.GetFocusedElement(XamlRoot)) };
        // The overloads without options need a CoreWindow, which WinUI desktop has none of: the search is scoped to this window's content.
        var scope = new FindNextElementOptions { SearchRoot = XamlRoot.Content };
        for (var i = 0; i < 24 && FocusManager.FindNextElement(FocusNavigationDirection.Next, scope) is UIElement next && IsInside(next); i++)
        {
            _ = next.Focus(FocusState.Keyboard);
            order.Add(Describe(next));
        }
        seen["tab order"] = string.Join(" > ", order);
        // The exact order, nothing more: a suggestion is selectable text, which WinUI does not make a tab stop (the Mac's is selectable the same way, by
        // pointer); it is reached by pointer and by a screen reader through its list item.
        Check("Tab walks Refresh, the notice's link and the advice's link, in that order and no further", order.SequenceEqual(new[] { "button Refresh", "link " + SystemWords.OverHeadroomLink, "link " + SystemWords.AdviceLink }));

        // The advice is read when the page opens and on Refresh, and the poll does not read it.
        var before = fixture.AdviceReads;
        await monitor.RefreshAsync();
        await monitor.RefreshAsync();
        Check("an update of the queue does not read the advice again", fixture.AdviceReads == before);
        await RefreshNowAsync();
        Check("Refresh reads the advice again", fixture.AdviceReads == before + 1);
        fixture.FailNextAdvice = true;
        await RefreshNowAsync();
        Check("a failed advice read is told at the foot of the page", adviceError.IsOpen && adviceError.Message == "Could not read the queue advice. The recorded queue did not answer the advice.");
        Check("the advice read before stays on screen", adviceWord.Text == advice!.Word && adviceHeadline.Visibility == Visibility.Visible);
        await RefreshNowAsync();
        Check("the next successful read clears the failure", !adviceError.IsOpen);

        // The Mac's states, each in its words.
        await ReplaceAsync(Edit(original, root => root["scheduler"]!.AsObject().Remove("hogs")));
        Check("no hogs published: nothing to point at, and the computer is not the Mac", hogEmpty.Visibility == Visibility.Visible && hogEmptyTitle.Text == "Nothing to point at" && hogEmptyMessage.Text == "The computer has room, so no app is named." && hogList.Visibility == Visibility.Collapsed);
        await ReplaceAsync(Edit(original, root => root["scheduler"]!.AsObject()["hogs"] = new System.Text.Json.Nodes.JsonArray()));
        Check("no hog large enough to name", hogEmptyTitle.Text == "No single app stands out" && hogEmptyMessage.Text == "The computer is short, but no one app is large enough to name.");
        await ReplaceAsync(Edit(original, root => root["scheduler"]!.AsObject().Remove("pressure")));
        Check("no pressure from Go is said visibly", memory.Shown.State == "Pressure unknown" && memory.Shown.Name.Contains("Pressure unknown", StringComparison.Ordinal));
        await ReplaceAsync(Edit(original, root => root["scheduler"]!.AsObject().Remove("overHeadroomText")));
        Check("no over-headroom text: no notice", !overHeadroom.IsOpen && overHeadroom.Visibility == Visibility.Collapsed);
        await ReplaceAsync(Edit(original, root => root["scheduler"]!.AsObject()["host"] = null));
        Check("no host: the Mac's sentence, no meters and no swap brake", hostUnavailable.Visibility == Visibility.Visible && host.Visibility == Visibility.Collapsed);
        await ReplaceAsync(Edit(original, root =>
        {
            var controller = root["scheduler"]!.AsObject();
            controller["available"] = false;
            controller["reason"] = "Collecting the first samples";
        }));
        Check("an unavailable controller is labelled so it is not read as the advice", schedulerNowGroup.Visibility == Visibility.Visible && schedulerNowReason.Text == "Collecting the first samples");
        await ReplaceAsync(Edit(original, root => root.Remove("scheduler")));
        Check("no scheduler: the Mac's two sentences and no cards", content.Visibility == Visibility.Collapsed && unavailable.Visibility == Visibility.Visible && unavailableMessage.Text == "Update the queue controller to enable resource monitoring.");
        await ReplaceAsync(System.Text.Json.Nodes.JsonNode.Parse(original)!.AsObject());
        Check("the recorded host comes back as it was", content.Visibility == Visibility.Visible && memory.Shown.State == "Pressure high" && hogList.Children.OfType<AccessibleItem>().Count() == rows.Count && overHeadroom.IsOpen && schedulerNowGroup.Visibility == Visibility.Collapsed);
        fixture.FailNextStatus = true;
        await monitor.RefreshAsync();
        UpdateLayout();
        Check("a read that fails leaves the last host on screen and the footer's dot says so", monitor.Error is not null && content.Visibility == Visibility.Visible && memory.Shown.State == "Pressure high");
        await monitor.RefreshAsync();
        Check("the next read recovers", monitor.Error is null);
        // The keyboard goes back where it started without a focus rectangle, so the capture after the proof shows the page as it opens.
        _ = refresh.Focus(FocusState.Programmatic);
        // Walking the keyboard to the advice's link scrolled the page down; the capture after the proof shows it as it opens, from the top.
        _ = scroller.ChangeView(0, 0, null, disableAnimation: true);
        UpdateLayout();
    }

    private static Rgba Resolve(Brush? brush, double opacity, Rgba under) =>
        brush is SolidColorBrush solid
            ? new Rgba(solid.Color.R, solid.Color.G, solid.Color.B, solid.Color.A / 255.0 * solid.Opacity * opacity).Over(under)
            : throw new InvalidOperationException($"A meter part is painted with {brush?.GetType().Name ?? "nothing"}, which the contrast proof cannot resolve.");

    private static bool HasHighContrast(ResourceDictionary dictionary, string key) =>
        (dictionary.ThemeDictionaries.TryGetValue("HighContrast", out var contrast) && contrast is ResourceDictionary theme && theme.ContainsKey(key))
        || dictionary.MergedDictionaries.Any(merged => HasHighContrast(merged, key));

    private bool IsInside(DependencyObject element)
    {
        for (var parent = element; parent is not null; parent = Microsoft.UI.Xaml.Media.VisualTreeHelper.GetParent(parent))
        {
            if (ReferenceEquals(parent, this)) return true;
        }
        return false;
    }

    /// <summary>What the page shows, for the report.</summary>
    internal Dictionary<string, string> Shown() => new()
    {
        ["memory"] = memory.Shown.Name,
        ["cpu"] = cpu.Shown.Name,
        ["brake"] = brakeWord.Text,
        ["swap"] = swapLine.Text,
        ["notice"] = overHeadroom.Message,
        ["hogs"] = Names(hogList),
        ["advice"] = adviceWord.Text + ". " + adviceReason.Text,
        ["footer"] = footer.Text,
    };
#endif

    private static FlowPanel Flow(params UIElement[] parts)
    {
        var flow = new FlowPanel { Spacing = Ui.Space(2) };
        foreach (var part in parts) flow.Children.Add(part);
        return flow;
    }

    /// <summary>One resource: its name, Go's word for it, the headroom label, the bar and the legend under it.</summary>
    private sealed class MeterBlock
    {
        private readonly TextBlock title, state = Ui.Secondary(""), headroom = Ui.Secondary(""), legend = Ui.Secondary("");
        private Tone? shown;

        public MeterBlock(string name)
        {
            title = Ui.Text(name, "BodyStrongTextBlockStyle");
            var header = new Grid { ColumnSpacing = Ui.Space(2) };
            foreach (var width in new[] { GridLength.Auto, GridLength.Auto, new GridLength(1, GridUnitType.Star), GridLength.Auto }) header.ColumnDefinitions.Add(new ColumnDefinition { Width = width });
            header.Children.Add(title);
            Grid.SetColumn(state, 1);
            header.Children.Add(state);
            Grid.SetColumn(headroom, 3);
            header.Children.Add(headroom);
            Root = Ui.Column(Ui.Space(1));
            Root.Children.Add(header);
            Root.Children.Add(Bar);
            Root.Children.Add(legend);
            foreach (var text in new[] { title, state, headroom, legend }) AutomationProperties.SetAccessibilityView(text, AccessibilityView.Raw);
        }

        public StackPanel Root { get; }
        public CapacityMeterView Bar { get; } = new(8);

        public void Show(CapacityMeter meter)
        {
            state.Text = meter.StateWord ?? "";
            state.Visibility = meter.StateWord is null ? Visibility.Collapsed : Visibility.Visible;
            if (shown != meter.StateTone)
            {
                state.Style = Ui.ToneCaptionStyle(meter.StateTone);
                shown = meter.StateTone;
            }
            headroom.Text = meter.HeadroomLabel ?? "";
            legend.Text = meter.Legend;
            Bar.Show(meter.Queue, meter.Other, meter.HeadroomShare, null, meter.AccessibleName);
        }

        public (string Name, string State, string Headroom, string Legend) Shown => (AutomationProperties.GetName(Bar), state.Visibility == Visibility.Visible ? state.Text : "", headroom.Text, legend.Text);
    }
}
