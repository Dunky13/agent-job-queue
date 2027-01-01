using System.Globalization;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;

namespace AgentQueue.Pages;

/// <summary>
/// A group in the inspector beside the list (the Mac's <c>LearningDetailView</c>): its name, confidence and counts, Go's controller sentence, the estimate on this
/// computer and what it rests on, the runs, each parameter's state and sentence, the workloads with their own search and paging, and the variants and recent runs.
/// Every number is Go's, worded as the Mac words it. It is drawn from the session and nowhere else, in place: a section is rebuilt only when what it says changed, so the
/// keyboard stays where the person put it.
/// </summary>
internal sealed class LearningDetailView : UserControl
{
    private readonly LearningSession session;
    private readonly Action close;
    private readonly LearningAsks asks;
    private readonly TextBlock title = Ui.Text("", "SubtitleTextBlockStyle"), confidence = new(), counts = Ui.Secondary(""), controller = Ui.Secondary("");
    private readonly FlowPanel tags = new() { Spacing = Ui.Space(1) };
    private readonly Button closeButton, reloadButton;
    private readonly NoticeLine groupError = new();
    private readonly AccessibleGroup loading = new() { Spacing = Ui.Space(2) };
    private readonly StackPanel unavailable = Ui.Column(Ui.Space(1)), content = Ui.Column(Ui.Space(5));
    private readonly Section estimate = new(LearningWords.Estimate), runs = new(LearningWords.Runs), parameters = new(LearningWords.Parameters), workloads = new(LearningWords.Workloads);
    private readonly TextBlock estimateLine = Ui.Text("", "BodyTextBlockStyle"), estimateBasis = Ui.Secondary(""), minimums = Ui.Secondary("");
    private readonly Grid runsGrid = new() { ColumnSpacing = Ui.Space(4), RowSpacing = Ui.Space(1) };
    private readonly StackPanel parameterRows = Ui.Column(Ui.Space(3)), memberRows = Ui.Column(Ui.Space(3));
    private readonly TextBox memberSearch = new() { PlaceholderText = LearningWords.FindWorkload };
    private readonly Button previousMembers = LearningPage.IconButton("\uE76B", LearningWords.PreviousWorkloads), nextMembers = LearningPage.IconButton("\uE76C", LearningWords.NextWorkloads);
    private readonly Grid memberBar = new() { ColumnSpacing = Ui.Space(2) };
    private readonly NoticeLine memberError = new();
    private readonly TextBlock noMembers = Ui.Secondary(LearningWords.NoWorkloadMatch);
    private readonly Expander variants = new() { HorizontalAlignment = HorizontalAlignment.Stretch, HorizontalContentAlignment = HorizontalAlignment.Stretch };
    private readonly Expander recent = new() { HorizontalAlignment = HorizontalAlignment.Stretch, HorizontalContentAlignment = HorizontalAlignment.Stretch };
    private readonly StackPanel variantRows = Ui.Column(Ui.Space(2)), recentRows = Ui.Column(Ui.Space(2));
    private readonly Dictionary<string, string> keys = [];
    private string syncedGroup = "", syncedQuery = "";
    private int toldGroupError, toldMemberError, syncedDraft = -1;
    private readonly Section corrections = new(LearningWords.Corrections);
    private readonly TextBox nameBox = new() { PlaceholderText = LearningWords.GroupNameField }, memoryBox = new() { PlaceholderText = LearningWords.AutomaticField }, cpuBox = new() { PlaceholderText = LearningWords.AutomaticField };
    private readonly ComboBox unitBox = Ui.Named(new ComboBox(), LearningWords.RamUnit);
    private readonly Button saveButton = new() { Content = LearningWords.Save }, resetButton = new() { Content = LearningWords.ResetButton };
    private readonly HyperlinkButton back = new() { Padding = new Thickness(0) };
    private bool syncingDraft;

    // The controls that act on the group, by what they do: the state they are in comes from the session's gates in one place, and the keyboard is kept on them through a redraw.
    private readonly Dictionary<string, Control> actions = [];
    private string? parkedKey;
    private object? parkedAt;

    public LearningDetailView(LearningSession session, Action close, LearningAsks asks)
    {
        this.session = session;
        this.close = close;
        this.asks = asks;
        closeButton = Ui.Named(new Button { Content = new FontIcon { Glyph = "\uE711", FontSize = 14 } }, LearningWords.Close);
        ToolTipService.SetToolTip(closeButton, LearningWords.Close);
        closeButton.Click += (_, _) => close();
        reloadButton = Ui.IconButton("\uE72C", LearningWords.Reload);
        ToolTipService.SetToolTip(reloadButton, LearningWords.ReloadHelp);
        reloadButton.Click += (_, _) => Fault.Run(session.ReloadGroupAsync);
        actions["close"] = closeButton;
        actions["reload"] = reloadButton;
        BuildCorrections();

        var header = new Grid { ColumnSpacing = Ui.Space(3) };
        header.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        header.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        title.IsTextSelectionEnabled = true;
        title.MaxLines = 3;
        title.TextTrimming = TextTrimming.CharacterEllipsis;
        AutomationProperties.SetHeadingLevel(title, AutomationHeadingLevel.Level1);
        header.Children.Add(title);
        Grid.SetColumn(closeButton, 1);
        header.Children.Add(closeButton);
        back.Visibility = Visibility.Collapsed;
        back.Click += (_, _) =>
        {
            if (session.UngroupedFrom is not { } from) return;
            // The group on screen is about to be replaced, and the link goes with it: the keyboard goes to Close first, which stays (and nothing moves during a change, which refuses this).
            if (!session.Changing) _ = closeButton.Focus(FocusState.Programmatic);
            Fault.Run(() => session.OpenAsync(from.Id));
        };
        var facts = Ui.Row(Ui.Space(2));
        facts.Children.Add(confidence);
        facts.Children.Add(counts);
        controller.TextWrapping = TextWrapping.WrapWholeWords;
        controller.IsTextSelectionEnabled = true;

        // Reading and unavailable, in the Mac's words, in place of the group.
        loading.Children.Add(new ProgressRing { IsActive = true, Width = 24, Height = 24, HorizontalAlignment = HorizontalAlignment.Left });
        loading.Children.Add(Ui.Secondary(LearningWords.LoadingGroup, caption: false));
        AutomationProperties.SetName(loading, LearningWords.LoadingGroup);
        Raw(loading);
        unavailable.Children.Add(Ui.Text(LearningWords.GroupUnavailableTitle, "BodyStrongTextBlockStyle"));
        unavailable.Children.Add(Ui.Secondary(LearningWords.GroupUnavailable, caption: false));

        // The estimate and what it rests on, the runs, the parameters, the workloads.
        estimateLine.IsTextSelectionEnabled = true;
        estimate.Body.Children.Add(estimateLine);
        estimate.Body.Children.Add(estimateBasis);
        estimate.Body.Children.Add(minimums);
        runs.Body.Children.Add(runsGrid);
        runsGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        runsGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        parameters.Body.Children.Add(Ui.Secondary(LearningWords.ParametersHelp));
        parameters.Body.Children.Add(parameterRows);
        BuildWorkloads();
        BuildHistory();
        content.Children.Add(estimate.Root);
        content.Children.Add(runs.Root);
        content.Children.Add(parameters.Root);
        content.Children.Add(workloads.Root);
        content.Children.Add(corrections.Root);
        content.Children.Add(variants);
        content.Children.Add(recent);
        // Reload Group is at the foot of the group, and also while the group is unavailable: it is not part of the content.
        var foot = Ui.Row(Ui.Space(2));
        foot.Children.Add(resetButton);
        foot.Children.Add(reloadButton);

        var column = Ui.Column(Ui.Space(2));
        column.Padding = new Thickness(Ui.Space(4));
        foreach (UIElement item in new UIElement[] { header, back, facts, tags, controller, groupError, loading, unavailable, content, foot }) column.Children.Add(item);
        Content = new ScrollViewer { Content = column, HorizontalScrollBarVisibility = Microsoft.UI.Xaml.Controls.ScrollBarVisibility.Disabled };
        IsTabStop = false;
        AutomationProperties.SetName(this, LearningWords.DetailName);
        // Escape closes the group beside the list, as it does on the Mac's inspector. Enter stays with the control that has the keyboard.
        Commands.Bind(this, AppCommands.Done, PressEscape);
    }

    public Button CloseButton => closeButton;

    internal TextBox NameBox => nameBox;

    internal TextBox MemoryBox => memoryBox;

    internal TextBox CpuBox => cpuBox;

    internal ComboBox UnitBox => unitBox;

    internal Button SaveButton => saveButton;

    internal Button ResetButton => resetButton;

    internal HyperlinkButton BackLink => back;

    /// <summary>A control that acts on the group by what it does ("pin:scope:all:pin", "split:FAMILY", "add:FAMILY", "save"), or null.</summary>
    internal Control? Action(string key) => actions.GetValueOrDefault(key);

    internal IReadOnlyList<string> ActionKeys => [.. actions.Keys];

    public Button ReloadButton => reloadButton;

    public TextBox MemberSearch => memberSearch;

    public Button PreviousMembers => previousMembers;

    public Button NextMembers => nextMembers;

    public Expander Variants => variants;

    public Expander RecentRuns => recent;

    public string TitleText => title.Text;

    /// <summary>Whether the group's content (not its loading or unavailable state) is drawn.</summary>
    public bool ShowsContent => content.Visibility == Visibility.Visible;

    public bool ShowsLoading => loading.Visibility == Visibility.Visible;

    public bool ShowsUnavailable => unavailable.Visibility == Visibility.Visible;

    public NoticeLine GroupError => groupError;

    public NoticeLine MemberError => memberError;

    /// <summary>What UI Automation reads as the name of each parameter.</summary>
    public IReadOnlyList<string> ParameterNames => parameterRows.Children.OfType<FrameworkElement>().Select(PeerName).ToList();

    /// <summary>What UI Automation reads as the name of each workload, which is what a screen reader says (not the property that was set).</summary>
    public IReadOnlyList<string> MemberNames => memberRows.Children.OfType<FrameworkElement>().Select(PeerName).ToList();

#if TEST_HOOKS
    internal IReadOnlyList<FrameworkElement> MemberItems => memberRows.Children.OfType<FrameworkElement>().ToList();
#endif

    /// <summary>The name UI Automation gives an element, or "nothing" when it has no peer to give one.</summary>
    internal static string PeerName(UIElement element) => FrameworkElementAutomationPeer.CreatePeerForElement(element)?.GetName() ?? "nothing";

    // A part that is part of its row's one name is hidden from the control view, so it is not read a second time.
    private static void Raw(UIElement element)
    {
        switch (element)
        {
            case TextBlock text:
                AutomationProperties.SetAccessibilityView(text, AccessibilityView.Raw);
                break;
            case Panel panel:
                foreach (var child in panel.Children) Raw(child);
                break;
            case Border { Child: { } child }:
                Raw(child);
                break;
        }
    }

    // A row UI Automation sees as one list item with one name, in a place in its list.
    private static AccessibleItem Item(StackPanel content, string name)
    {
        var item = new AccessibleItem();
        item.Children.Add(content);
        AutomationProperties.SetName(item, name);
        Raw(content);
        return item;
    }

    // A chip is cut to one line: its whole text is its tip, with what it means after it.
    private static Border Chip(string text, bool accent = false, string? help = null) => LearningRowView.Chip(text, accent, help);

    /// <summary>What Escape does: closes the group, when one is open. True when it did, so Escape elsewhere is left alone.</summary>
    internal bool PressEscape()
    {
        // A question over the window takes Escape for itself: it must not also close the group behind it.
        if (session.Selected is null || Visibility != Visibility.Visible || DialogGate.IsOpen(XamlRoot)) return false;
        close();
        Commands.Record(AppCommands.Done);
        return true;
    }

    /// <summary>Return in the workload search: the search as typed, as Go reads it, from the first page.</summary>
    internal void SubmitMembers() => Fault.Run(() => session.MembersAsync(memberSearch.Text, 0));

    public bool FocusClose() => closeButton.Focus(FocusState.Programmatic);

    // ---- Building ----

    private void BuildCorrections()
    {
        AutomationProperties.SetName(nameBox, LearningWords.Name);
        AutomationProperties.SetName(memoryBox, LearningWords.MinimumRam);
        AutomationProperties.SetName(cpuBox, LearningWords.MinimumCpu);
        foreach (var unit in Enum.GetValues<MemoryUnit>()) unitBox.Items.Add(new ComboBoxItem { Content = LearningNumbers.Name(unit), Tag = unit.ToString() });
        unitBox.SelectedIndex = 0;
        unitBox.SelectionChanged += (_, _) =>
        {
            if (syncingDraft || unitBox.SelectedItem is not ComboBoxItem { Tag: string tag }) return;
            session.SetUnit(Enum.Parse<MemoryUnit>(tag));
        };
        foreach (var box in new[] { nameBox, memoryBox, cpuBox })
        {
            box.TextChanged += (_, _) =>
            {
                if (!syncingDraft) session.SetDraft(nameBox.Text, memoryBox.Text, cpuBox.Text);
            };
        }
        var grid = new Grid { ColumnSpacing = Ui.Space(3), RowSpacing = Ui.Space(2) };
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        for (var i = 0; i < 3; i++) grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        void Row(int row, string label, UIElement field)
        {
            var name = Ui.Secondary(label, caption: false);
            name.VerticalAlignment = VerticalAlignment.Center;
            AutomationProperties.SetAccessibilityView(name, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Raw);
            Grid.SetRow(name, row);
            Grid.SetRow((FrameworkElement)field, row);
            Grid.SetColumn((FrameworkElement)field, 1);
            grid.Children.Add(name);
            grid.Children.Add(field);
        }
        var ram = new Grid { ColumnSpacing = Ui.Space(2) };
        ram.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        ram.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        ram.Children.Add(memoryBox);
        Grid.SetColumn(unitBox, 1);
        ram.Children.Add(unitBox);
        var cpu = new Grid { ColumnSpacing = Ui.Space(2) };
        cpu.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        cpu.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        cpu.Children.Add(cpuBox);
        var cores = Ui.Secondary(LearningWords.Cores);
        cores.VerticalAlignment = VerticalAlignment.Center;
        AutomationProperties.SetAccessibilityView(cores, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Raw);
        Grid.SetColumn(cores, 1);
        cpu.Children.Add(cores);
        Row(0, LearningWords.Name, nameBox);
        Row(1, LearningWords.MinimumRam, ram);
        Row(2, LearningWords.MinimumCpu, cpu);
        corrections.Body.Children.Add(grid);
        corrections.Body.Children.Add(Ui.Secondary(LearningWords.MinimumsNote));
        AutomationProperties.SetName(saveButton, LearningWords.Save);
        AutomationProperties.SetName(resetButton, LearningWords.ResetButton);
        saveButton.Click += (_, _) => Fault.Run(session.SaveAsync);
        actions["save"] = saveButton;
        corrections.Body.Children.Add(saveButton);
        Ui.MakeDestructive(resetButton);
        resetButton.Click += (_, _) =>
        {
            if (session.Detail is { } detail) asks.Reset(detail);
        };
        actions["reset"] = resetButton;
    }

    private void BuildWorkloads()
    {
        var count = workloads.Trailing;
        memberBar.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        memberBar.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        memberBar.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        AutomationProperties.SetName(memberSearch, LearningWords.FindWorkload);
        memberSearch.KeyDown += (_, args) =>
        {
            if (args.Key != Windows.System.VirtualKey.Enter) return;
            args.Handled = true;
            SubmitMembers();
        };
        previousMembers.Click += (_, _) => Fault.Run(() => session.MembersAsync(session.MemberQuery, (session.Detail?.MemberPage.Offset ?? 0) - (session.Detail?.MemberPage.Limit ?? 0)));
        nextMembers.Click += (_, _) => Fault.Run(() => session.MembersAsync(session.MemberQuery, (session.Detail?.MemberPage.Offset ?? 0) + (session.Detail?.MemberPage.Limit ?? 0)));
        Grid.SetColumn(previousMembers, 1);
        Grid.SetColumn(nextMembers, 2);
        memberBar.Children.Add(memberSearch);
        memberBar.Children.Add(previousMembers);
        memberBar.Children.Add(nextMembers);
        count.Visibility = Visibility.Visible;
        workloads.Body.Children.Add(memberBar);
        workloads.Body.Children.Add(memberError);
        workloads.Body.Children.Add(memberRows);
        noMembers.Visibility = Visibility.Collapsed;
        workloads.Body.Children.Add(noMembers);
    }

    private void BuildHistory()
    {
        variants.Content = variantRows;
        recent.Content = recentRows;
    }

    // ---- Drawing ----

    private static CultureInfo Culture => CultureInfo.CurrentCulture;

    private static TimeZoneInfo Zone => TimeZoneInfo.Local;

    // A part is rebuilt only when what it says changed.
    private bool Changed(string part, string key)
    {
        if (keys.TryGetValue(part, out var was) && was == key) return false;
        keys[part] = key;
        return true;
    }

    /// <summary>Draws the group, or why there is none, from the session.</summary>
    public void Render()
    {
        // What held the keyboard, by what it does, before anything is redrawn: rows are rebuilt and controls are turned off, and the keyboard follows them.
        var beforeElement = Held;
        var before = FocusKey();
        var detail = session.Detail;
        var open = session.Selected is not null;
        Visibility = open ? Visibility.Visible : Visibility.Collapsed;
        loading.Visibility = detail is null && session.GroupLoading ? Visibility.Visible : Visibility.Collapsed;
        unavailable.Visibility = open && detail is null && !session.GroupLoading ? Visibility.Visible : Visibility.Collapsed;
        content.Visibility = detail is null ? Visibility.Collapsed : Visibility.Visible;
        // What the group's read said, in its own place and apart from what the list's said.
        // A failed read says why whether or not a group is on screen; one that is still on screen is the group as it was, and says so.
        if (session.GroupError is { } failure) groupError.Show(detail is null ? failure : $"{failure} {LearningWords.NotRefreshed}");
        else groupError.Hide();
        if (session.GroupEvent != toldGroupError)
        {
            toldGroupError = session.GroupEvent;
            if (session.GroupError is not null) groupError.Say(refusal: true);
        }
        // Reload Group stays on while the group is read: a second press waits its turn, and the button the person pressed never takes the keyboard with it.
        reloadButton.Visibility = open ? Visibility.Visible : Visibility.Collapsed;
        if (detail is null)
        {
            title.Text = "";
            confidence.Text = counts.Text = controller.Text = "";
            tags.Children.Clear();
            keys.Clear();
            back.Visibility = Visibility.Collapsed;
            ApplyGates(before, beforeElement);
            return;
        }
        RenderHeader(detail);
        RenderEstimate(detail);
        RenderRuns(detail);
        RenderParameters(detail);
        RenderWorkloads(detail);
        RenderCorrections(detail);
        RenderHistory(detail);
        ApplyGates(before, beforeElement);
    }

    // The fields show what the session set (a group read, a change, a unit) and never what is being typed: they are copied only when the session says it set them.
    private void RenderCorrections(LearningDetail detail)
    {
        if (session.UngroupedFrom is { } from && from.Id != detail.Profile.Id)
        {
            back.Content = Words.Fill(LearningWords.Back, from.Label);
            AutomationProperties.SetName(back, (string)back.Content);
            back.Visibility = Visibility.Visible;
        }
        else
        {
            back.Visibility = Visibility.Collapsed;
        }
        var readOnly = session.Changing;
        nameBox.IsReadOnly = memoryBox.IsReadOnly = cpuBox.IsReadOnly = readOnly;
        if (session.DraftEvent == syncedDraft) return;
        syncedDraft = session.DraftEvent;
        syncingDraft = true;
        try
        {
            nameBox.Text = session.Draft.Label;
            memoryBox.Text = session.Draft.Memory;
            cpuBox.Text = session.Draft.Cpu;
            unitBox.SelectedIndex = (int)session.Draft.Unit;
        }
        finally
        {
            syncingDraft = false;
        }
    }

    // ---- The keyboard and the state of what acts on the group ----

    private object? Held => XamlRoot is null ? null : FocusManager.GetFocusedElement(XamlRoot);

    private string? FocusKey() => actions.FirstOrDefault(a => ReferenceEquals(a.Value, Held)).Key;

    // A control by what it does: exactly, or after a redraw by the same row's other control (Pin became Unpin).
    private KeyValuePair<string, Control>? Resolve(string key)
    {
        if (actions.TryGetValue(key, out var exact)) return new(key, exact);
        var at = key.LastIndexOf(':');
        if (at < 0 || !key.StartsWith("pin:", StringComparison.Ordinal)) return null;
        var row = actions.Where(a => a.Key.StartsWith(key[..(at + 1)], StringComparison.Ordinal)).Select(a => (KeyValuePair<string, Control>?)a).FirstOrDefault();
        return row;
    }

    /// <summary>
    /// What each control that acts on the group may do, from the session's gates and nowhere else, so it is right whatever order answers arrived in. A control that holds the keyboard
    /// when it is turned off hands it to Close, and gets it back when it is turned on again, unless the person has moved it meanwhile.
    /// </summary>
    internal void ApplyGates() => ApplyGates(FocusKey(), Held);

    private bool Here(object? element)
    {
        for (var node = element as DependencyObject; node is not null; node = Microsoft.UI.Xaml.Media.VisualTreeHelper.GetParent(node))
        {
            if (ReferenceEquals(node, this)) return true;
        }
        return false;
    }

    private void ApplyGates(string? before, object? beforeElement)
    {
        var gates = session.Gates;
        foreach (var (key, control) in actions)
        {
            var enabled = key switch
            {
                "close" => true,
                "reload" => gates.CanReload,
                _ when key.StartsWith("add:", StringComparison.Ordinal) => gates.CanPick,
                _ => gates.CanChange,
            };
            // A button that is about to be turned off hands the keyboard on first, to Close, which is always there, and gets it back when it is on again.
            if (!enabled && ReferenceEquals(Held, control) && !ReferenceEquals(control, closeButton))
            {
                parkedKey = key;
                parkedAt = closeButton;
                _ = closeButton.Focus(FocusState.Programmatic);
            }
            control.IsEnabled = enabled;
        }
        unitBox.IsEnabled = !session.Changing;
        var held = Held;
        // The control that held the keyboard was turned off: it goes to Close meanwhile.
        if (before is not null && Resolve(before) is { } target && !target.Value.IsEnabled)
        {
            parkedKey = target.Key;
            parkedAt = closeButton;
            _ = closeButton.Focus(FocusState.Programmatic);
            return;
        }
        // A control that was turned off is on again: it gets the keyboard back, unless the person has moved it meanwhile.
        if (parkedKey is not null)
        {
            if (!ReferenceEquals(held, parkedAt))
            {
                (parkedKey, parkedAt) = (null, null);
            }
            else if (Resolve(parkedKey) is { } again && again.Value.IsEnabled)
            {
                _ = again.Value.Focus(FocusState.Programmatic);
                (parkedKey, parkedAt) = (null, null);
            }
            else if (Resolve(parkedKey) is null && !session.Changing && !session.InFlight)
            {
                // The control it was waiting for is gone (a workload that was split out), and what was on its way has ended: a new one by that name is not the person's place.
                (parkedKey, parkedAt) = (null, null);
            }
            return;
        }
        // Rows were rebuilt under the keyboard: it goes to the same control, or to Close when that is gone (a workload that was split out).
        if (before is not null && (held is null || !Here(beforeElement))) _ = (Resolve(before)?.Value ?? closeButton).Focus(FocusState.Programmatic);
    }

    private void RenderHeader(LearningDetail detail)
    {
        var profile = detail.Profile;
        title.Text = profile.Label;
        // The name is cut after three lines, so the whole of it is its tip.
        ToolTipService.SetToolTip(title, profile.Label);
        confidence.Text = profile.ConfidenceText;
        confidence.Style = Ui.ToneCaptionStyle(profile.ConfidenceTone);
        counts.Text = LearningWords.Counts(profile, Culture);
        controller.Text = session.ControllerMessage ?? "";
        controller.Visibility = controller.Text.Length > 0 ? Visibility.Visible : Visibility.Collapsed;
        if (!Changed("tags", string.Join("\u001f", LearningWords.Tags(profile).Concat(profile.SignificantFeatures)))) return;
        tags.Children.Clear();
        foreach (var tag in LearningWords.Tags(profile)) tags.Children.Add(Chip(tag));
        foreach (var feature in profile.SignificantFeatures)
        {
            var chip = Chip(feature, accent: true, help: LearningWords.SignificantTagHelp);
            AutomationProperties.SetName((FrameworkElement)chip.Child, Words.Fill(LearningWords.SignificantParameter, feature));
            tags.Children.Add(chip);
        }
    }

    private void RenderEstimate(LearningDetail detail)
    {
        // Go's estimate for this computer, or the Mac's sentence that none is invented.
        estimateLine.Style = Ui.Style(detail.Prediction is null ? "AqToneNeutralText" : "BodyTextBlockStyle");
        if (detail.Prediction is { } prediction)
        {
            estimateLine.Text = LearningWords.EstimateLine(prediction, Culture);
            estimateBasis.Text = LearningWords.EstimateBasis(prediction.Confidence, prediction.FamilySamples, Culture);
            estimateBasis.Visibility = Visibility.Visible;
        }
        else
        {
            estimateLine.Text = LearningWords.NoEstimate;
            estimateBasis.Visibility = Visibility.Collapsed;
        }
        minimums.Text = LearningWords.MinimumsLine(detail.Profile, Culture);
    }

    private void RenderRuns(LearningDetail detail)
    {
        var profile = detail.Profile;
        var rows = new List<(string Name, string Value)>
        {
            (LearningWords.Successful, profile.SuccessCount.ToString(CultureInfo.InvariantCulture)),
            (LearningWords.Incomplete, profile.IncompleteCount.ToString(CultureInfo.InvariantCulture)),
            (LearningWords.PeakMemory, Words.Gibibytes(profile.PeakMemoryBytes, Culture)),
            (LearningWords.PeakCpu, Words.Cores(profile.PeakCpuCores, Culture)),
        };
        if (profile.LastRunAt is { } last) rows.Add((LearningWords.LastRun, Words.DayAndTime(LearningWords.Moment(last), Culture, Zone)));
        if (!Changed("runs", string.Join("\u001f", rows.Select(r => r.Name + "=" + r.Value)))) return;
        runsGrid.Children.Clear();
        runsGrid.RowDefinitions.Clear();
        for (var i = 0; i < rows.Count; i++)
        {
            runsGrid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
            var name = Ui.Secondary(rows[i].Name, caption: false);
            var value = Ui.Text(rows[i].Value, "BodyTextBlockStyle");
            value.IsTextSelectionEnabled = true;
            Grid.SetRow(name, i);
            Grid.SetRow(value, i);
            Grid.SetColumn(value, 1);
            runsGrid.Children.Add(name);
            runsGrid.Children.Add(value);
        }
    }

    private void RenderParameters(LearningDetail detail)
    {
        var findings = detail.Significance;
        var key = string.Join("\u001f", findings.Select(f => $"{f.Feature}|{f.Significant}|{f.Pinned}|{LearningWords.Finding(f, Culture)}"));
        if (!Changed("parameters", key)) return;
        Forget("pin:");
        parameterRows.Children.Clear();
        if (findings.Count == 0) parameterRows.Children.Add(Ui.Secondary(LearningWords.NoParameters));
        foreach (var finding in findings) parameterRows.Children.Add(ParameterRow(finding));
    }

    // A row with buttons beside it: one list item to UI Automation, named for what the text says, with the buttons its own controls.
    private static AccessibleItem Row(StackPanel text, StackPanel buttons, string name)
    {
        var row = new AccessibleItem { ColumnSpacing = Ui.Space(2) };
        row.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        row.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        row.Children.Add(text);
        Grid.SetColumn(buttons, 1);
        row.Children.Add(buttons);
        AutomationProperties.SetName(row, name);
        Raw(text);
        return row;
    }

    private void Forget(string prefix)
    {
        foreach (var key in actions.Keys.Where(k => k.StartsWith(prefix, StringComparison.Ordinal)).ToList()) actions.Remove(key);
    }

    // A control that acts on the group, registered by what it does so its state comes from the gates and the keyboard can be found again after a redraw.
    private Button Act(string key, string label, string name, string help, Func<Task> run, bool destructive = false)
    {
        var button = Ui.Named(new Button { Content = label }, name);
        ToolTipService.SetToolTip(button, help);
        AutomationProperties.SetHelpText(button, help);
        if (destructive) Ui.MakeDestructive(button);
        button.Click += (_, _) => Fault.Run(run);
        actions[key] = button;
        return button;
    }

    private AccessibleItem ParameterRow(LearningSignificance finding)
    {
        var word = LearningWords.FindingWord(finding);
        var sentence = LearningWords.Finding(finding, Culture);
        var line = Ui.Row(Ui.Space(2));
        line.Children.Add(Chip(finding.Feature, accent: finding.Significant));
        // A state, not a warning: primary text beside the accented chip.
        var state = Ui.Text(word, "BodyStrongTextBlockStyle");
        state.VerticalAlignment = VerticalAlignment.Center;
        line.Children.Add(state);
        var text = Ui.Column(Ui.Space(1));
        text.Children.Add(line);
        var explanation = Ui.Secondary(sentence);
        explanation.IsTextSelectionEnabled = true;
        text.Children.Add(explanation);
        // One name for the whole row to a screen reader: the parameter, its state and its sentence.
        // The Mac's buttons: pin it or ignore it, or let the measured runs decide again.
        var buttons = Ui.Row(Ui.Space(1));
        var feature = finding.Feature;
        switch (finding.Pinned)
        {
            case LearningPin.Ignored:
                buttons.Children.Add(Act($"pin:{feature}:clear", LearningWords.StopIgnoring, $"{LearningWords.StopIgnoring} {feature}", LearningWords.UnpinHelp, () => session.PinAsync(feature, null)));
                break;
            case LearningPin.Significant:
                buttons.Children.Add(Act($"pin:{feature}:clear", LearningWords.Unpin, $"{LearningWords.Unpin} {feature}", LearningWords.UnpinHelp, () => session.PinAsync(feature, null)));
                break;
            default:
                buttons.Children.Add(Act($"pin:{feature}:pin", LearningWords.PinWord, $"{LearningWords.PinWord} {feature}", LearningWords.PinHelp, () => session.PinAsync(feature, LearningPin.Significant)));
                buttons.Children.Add(Act($"pin:{feature}:ignore", LearningWords.Ignore, $"{LearningWords.Ignore} {feature}", LearningWords.IgnoreHelp, () => session.PinAsync(feature, LearningPin.Ignored)));
                break;
        }
        return Row(text, buttons, $"{finding.Feature}, {word}. {sentence}");
    }

    private void RenderWorkloads(LearningDetail detail)
    {
        workloads.Trailing.Text = LearningWords.WorkloadsCount(detail, Culture);
        var searchable = session.ShowsMemberSearch;
        memberBar.Visibility = searchable ? Visibility.Visible : Visibility.Collapsed;
        // The box shows the search the list answers, when the group or that answer changed; text the person is typing is not replaced by a redraw.
        if (syncedGroup != detail.Profile.Id || syncedQuery != session.MemberQuery)
        {
            (syncedGroup, syncedQuery) = (detail.Profile.Id, session.MemberQuery);
            memberSearch.Text = session.MemberQuery;
        }
        // The button that was just pressed goes off at the first or the last page: it hands the keyboard to the other one (or the search box) first.
        var held = FocusHandoff.Held(XamlRoot);
        FocusHandoff.Hand(held, previousMembers, session.HasPreviousMembers, () => session.HasNextMembers ? nextMembers : memberSearch);
        FocusHandoff.Hand(held, nextMembers, session.HasNextMembers, () => session.HasPreviousMembers ? previousMembers : memberSearch);
        previousMembers.IsEnabled = session.HasPreviousMembers;
        nextMembers.IsEnabled = session.HasNextMembers;
        if (session.MemberError is { } failure) memberError.Show(failure);
        else memberError.Hide();
        if (session.MemberEvent != toldMemberError)
        {
            toldMemberError = session.MemberEvent;
            if (session.MemberError is not null) memberError.Say(refusal: true);
        }
        var key = string.Join("\u001f", detail.Members.Select(m => $"{m.Family}|{m.Label}|{LearningWords.MemberWhere(m)}|{string.Join(",", m.Features)}|{LearningWords.MemberLine(m, Culture)}")) + "\u001e" + string.Join(",", detail.Profile.SignificantFeatures)
            + "\u001e" + string.Join(",", detail.Members.Select(m => session.Merge.Contains(LearningItem.Workload(m.Family, m.Label, detail.Profile.Id, detail.Revision)) + "/" + session.Merge.MovesWithItsGroup(LearningItem.Workload(m.Family, m.Label, detail.Profile.Id, detail.Revision)))) + detail.Profile.MemberCount;
        noMembers.Visibility = detail.Members.Count == 0 ? Visibility.Visible : Visibility.Collapsed;
        if (!Changed("members", key)) return;
        Forget("add:");
        Forget("split:");
        memberRows.Children.Clear();
        var significant = detail.Profile.SignificantFeatures.ToHashSet();
        foreach (var member in detail.Members) memberRows.Children.Add(MemberRow(detail, member, significant));
    }

    private AccessibleItem MemberRow(LearningDetail detail, LearningMember member, HashSet<string> significant)
    {
        var text = Ui.Column(Ui.Space(1));
        // Not selectable, as on the Mac: selectable text takes the row's Ctrl+click and right click for itself.
        var name = Ui.Text(member.Label, "BodyTextBlockStyle");
        text.Children.Add(name);
        var where = LearningWords.MemberWhere(member);
        if (where.Length > 0) text.Children.Add(Ui.Secondary(where));
        if (member.Features.Count > 0)
        {
            var features = new FlowPanel { Spacing = Ui.Space(1) };
            foreach (var feature in member.Features) features.Children.Add(Chip(feature, accent: significant.Contains(feature)));
            text.Children.Add(features);
        }
        text.Children.Add(Ui.Secondary(LearningWords.MemberLine(member, Culture)));
        var item = LearningItem.Workload(member.Family, member.Label, detail.Profile.Id, detail.Revision);
        var picked = session.Merge.Contains(item);
        var moves = session.Merge.MovesWithItsGroup(item);
        var rowName = string.Join(", ", new[] { member.Label, where }.Concat(member.Features).Append(LearningWords.MemberLine(member, Culture)).Append(moves ? LearningWords.MovesWithGroup.Trim().Trim('(', ')') : "").Where(part => part.Length > 0));
        // The Mac's buttons beside a workload: add it to the merge selection, and split it into its own group (a group of one has nothing to split).
        var buttons = Ui.Row(Ui.Space(1));
        var pick = LearningPage.IconButton(picked ? "\uE73E" : "\uE710", $"{(picked ? LearningWords.RemoveFromMerge : LearningWords.AddToMerge)}: {member.Label}");
        actions[$"add:{member.Family}"] = pick;
        // Read when it is pressed: the item and its revision are those of the group on screen then, never those from when this row was drawn.
        pick.Click += (_, _) => session.ToggleWorkload(member.Family);
        buttons.Children.Add(pick);
        if (detail.Profile.MemberCount > 1) buttons.Children.Add(Act($"split:{member.Family}", LearningWords.Split, $"{LearningWords.SplitOut}: {member.Label}", LearningWords.SplitOut, () =>
        {
            AskSplit(member.Family);
            return Task.CompletedTask;
        }));
        var row = Row(text, buttons, rowName);
        // The Mac's context menu on a workload (a right click, Shift+F10 or the Menu key on its buttons), and its Command-click, which is Ctrl+click here.
        var menu = new MenuFlyout();
        var pickItem = new MenuFlyoutItem { Text = picked ? LearningWords.RemoveItem : LearningWords.AddItem };
        var picks = false;
        pickItem.Click += (_, _) =>
        {
            picks = true;
            session.ToggleWorkload(member.Family);
        };
        menu.Items.Add(pickItem);
        // The pick rebuilds the rows, so the menu has no button to give the keyboard back to: it goes to the new row's.
        menu.Closed += (_, _) =>
        {
            if (picks && actions.TryGetValue($"add:{member.Family}", out var button)) _ = button.Focus(FocusState.Programmatic);
            picks = false;
        };
        if (detail.Profile.MemberCount > 1)
        {
            var splitItem = new MenuFlyoutItem { Text = LearningWords.SplitItem };
            splitItem.Click += (_, _) => AskSplit(member.Family);
            menu.Items.Add(splitItem);
        }
        menu.Opening += (_, _) =>
        {
            pickItem.IsEnabled = session.Gates.CanPick;
            foreach (var item in menu.Items.Skip(1).OfType<MenuFlyoutItem>()) item.IsEnabled = session.Gates.CanChange;
        };
        row.ContextFlyout = menu;
        // The whole row takes the pointer, the space between its texts included.
        row.Background = (Microsoft.UI.Xaml.Media.Brush)Ui.Resources["SubtleFillColorTransparentBrush"];
        row.Tapped += (_, args) => MemberTapped(member.Family, row, args.OriginalSource as DependencyObject,
            Microsoft.UI.Input.InputKeyboardSource.GetKeyStateForCurrentThread(Windows.System.VirtualKey.Control).HasFlag(Windows.UI.Core.CoreVirtualKeyStates.Down));
        return row;
    }

    /// <summary>A Ctrl+click on a workload, outside its buttons, picks it for a merge or puts it back.</summary>
    internal void MemberTapped(string family, DependencyObject row, DependencyObject? source, bool control)
    {
        if (!control) return;
        for (var at = source; at is not null && !ReferenceEquals(at, row); at = Microsoft.UI.Xaml.Media.VisualTreeHelper.GetParent(at))
        {
            if (at is Microsoft.UI.Xaml.Controls.Primitives.ButtonBase) return;
        }
        asks.Pick(family);
    }

    private void AskSplit(string family)
    {
        if (session.SplitCandidate(family) is { } now) asks.Split(now.Detail, now.Member);
    }

    private void RenderHistory(LearningDetail detail)
    {
        variants.Header = $"{LearningWords.Variants} ({detail.Variants.Count.ToString(CultureInfo.InvariantCulture)})";
        AutomationProperties.SetName(variants, (string)variants.Header);
        recent.Header = $"{LearningWords.RecentRuns} ({detail.Runs.Count.ToString(CultureInfo.InvariantCulture)})";
        AutomationProperties.SetName(recent, (string)recent.Header);
        if (Changed("variants", string.Join("\u001f", detail.Variants.Select(v => LearningWords.VariantLine(detail, v, Culture))) + detail.Truncated.Variants))
        {
            variantRows.Children.Clear();
            foreach (var variant in detail.Variants) variantRows.Children.Add(Ui.Secondary(LearningWords.VariantLine(detail, variant, Culture)));
            if (detail.Truncated.Variants) variantRows.Children.Add(Ui.Secondary(Words.Fill(LearningWords.Truncated, "variants")));
        }
        if (!Changed("recent", string.Join("\u001f", detail.Runs.Select(r => LearningWords.RunLines(detail, r, Culture, Zone))) + detail.Truncated.Runs)) return;
        recentRows.Children.Clear();
        foreach (var run in detail.Runs)
        {
            var (first, second) = LearningWords.RunLines(detail, run, Culture, Zone);
            var pair = Ui.Column(0);
            pair.Children.Add(Ui.Text(first, "CaptionTextBlockStyle"));
            pair.Children.Add(Ui.Secondary(second));
            recentRows.Children.Add(Item(pair, first + ", " + second));
        }
        if (detail.Runs.Count == 0) recentRows.Children.Add(Ui.Secondary(LearningWords.NoRuns));
        if (detail.Truncated.Runs) recentRows.Children.Add(Ui.Secondary(Words.Fill(LearningWords.Truncated, "runs")));
    }

    /// <summary>A heading with its content below it, and optionally words at the end of the heading's line.</summary>
    private sealed class Section
    {
        public Section(string title)
        {
            var heading = Ui.Text(title, "BodyStrongTextBlockStyle");
            AutomationProperties.SetHeadingLevel(heading, AutomationHeadingLevel.Level2);
            Trailing = Ui.Secondary("");
            Trailing.Visibility = Visibility.Collapsed;
            var line = new Grid { ColumnSpacing = Ui.Space(2) };
            line.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
            line.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
            line.Children.Add(heading);
            Grid.SetColumn(Trailing, 1);
            line.Children.Add(Trailing);
            Body = Ui.Column(Ui.Space(2));
            Root = Ui.Column(Ui.Space(2));
            Root.Children.Add(line);
            Root.Children.Add(Body);
        }

        public StackPanel Root { get; }
        public StackPanel Body { get; }
        public TextBlock Trailing { get; }
    }
}

/// <summary>What the group's buttons ask the page for: the questions that come first (a change that cannot be undone asks), which the page puts over the window, and a Ctrl+click's pick, which the page says.</summary>
internal sealed record LearningAsks(Action<LearningDetail> Reset, Action<LearningDetail, LearningMember> Split, Action<string> Pick);
