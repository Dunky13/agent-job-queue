using System.Globalization;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Controls.Primitives;
using Microsoft.UI.Xaml.Input;
using Microsoft.UI.Xaml.Media;

namespace AgentQueue.Pages;

/// <summary>
/// The Learning page, in the Mac's order and words (<c>LearningSection</c> in <c>native/Learning</c>): the learned workload groups with a search, the Significant toggle and the
/// Project, Tool and Confidence menus, fifty to a page with Previous and Next, and a group in the inspector beside the list with its estimate, runs, parameters, workloads,
/// variants and recent runs. Go decides everything (ADR 0014): <c>profiles list</c> and <c>profiles show</c> publish the groups, their confidence word and tone, the estimate, the
/// limits and the refusals; the page reads them strictly, words the numbers as the Mac does and lays them out. <see cref="LearningSession"/> holds what the page may do between
/// Go's answers; this class draws from it, in place, and nowhere else: a row is a view that is updated, never replaced, so the keyboard and Narrator keep their place through a
/// refresh. The list is read when the page is shown and has none, and on Refresh; Refresh reads the list only.
/// </summary>
internal sealed partial class LearningPage : UserControl
{
    private static readonly AppDestination Destination = AppDestination.All.First(d => d.Id == "learning");

    // The Mac's inspector column, and the page width below which the group replaces the list, as the spec's narrow rule says. The width is what the page has when the
    // navigation pane is icons only, which it is while a group is open, so opening a group never changes whether the window counts as narrow.
    private const double InspectorWidth = 420, NarrowBelow = 860, CompactPane = 48;

    private readonly QueueMonitor monitor;
    private readonly LearningSession session;
    private readonly Button refresh, previous, next;
    private readonly TextBox search = new() { PlaceholderText = LearningWords.Search };
    private readonly ToggleButton significant = new() { Content = LearningWords.Significant };
    private readonly ComboBox project = new(), tool = new(), confidence = new();
    private readonly NoticeLine listError = new(), outcome = new();
    private readonly Button dismiss = Ui.Named(new Button { Content = LearningWords.Dismiss }, LearningWords.Dismiss);
    private readonly Grid selectionBar = new() { ColumnSpacing = Ui.Space(2), Visibility = Visibility.Collapsed };
    private readonly TextBlock selectionText = new() { VerticalAlignment = VerticalAlignment.Center, TextTrimming = TextTrimming.CharacterEllipsis, MaxLines = 1 };
    private readonly Button clearSelection = Ui.Named(new Button { Content = LearningWords.Clear }, LearningWords.Clear), mergeButton = Ui.Named(new Button { Content = LearningWords.MergeButton, Style = Ui.Style("AccentButtonStyle") }, LearningWords.MergeButton);
    private readonly TextBlock mergeHint = Ui.Secondary(LearningWords.MergeHint);
    private int toldOutcome;
    private readonly AccessibleList rowsHost = new() { Spacing = Ui.Space(1) };
    private readonly StackPanel status = Ui.Column(Ui.Space(2));
    private readonly TextBlock statusTitle = Ui.Text("", "BodyStrongTextBlockStyle"), statusMessage = Ui.Secondary("", caption: false), pageLabel = Ui.Secondary("");
    private readonly ProgressRing spinner = new() { IsActive = true, Width = 24, Height = 24, HorizontalAlignment = HorizontalAlignment.Left };
    private readonly Dictionary<string, LearningRowView> rows = [];
    private readonly LearningDetailView inspector;
    private readonly Border inspectorHost;
    private readonly Grid layout, pane;
    private string projectsKey = "";
    private bool syncing, listening, wasOpen, pendingFocus;
    private int toldListError;
    private string? lastOpener;
    private readonly Grid outcomeBanner;

    public LearningPage(QueueMonitor monitor)
    {
        this.monitor = monitor;
        session = new LearningSession(monitor.Backend.Learning);
        inspector = new LearningDetailView(session, CloseGroup, new LearningAsks(AskReset, AskSplit));
        refresh = Ui.Refresh("Refresh the learned workloads");
        refresh.Click += (_, _) => Fault.Run(session.RefreshAsync);
        previous = IconButton("\uE76B", LearningWords.PreviousPage);
        next = IconButton("\uE76C", LearningWords.NextPage);
        previous.Click += (_, _) => Fault.Run(() => session.StepAsync(-1));
        next.Click += (_, _) => Fault.Run(() => session.StepAsync(1));

        // The search applies on Return, as the Mac's does; the menus and the toggle apply on choice.
        AutomationProperties.SetName(search, LearningWords.Search);
        ToolTipService.SetToolTip(search, LearningWords.SearchHelp);
        AutomationProperties.SetHelpText(search, LearningWords.SearchHelp);
        search.KeyDown += (_, args) =>
        {
            if (args.Key != Windows.System.VirtualKey.Enter) return;
            args.Handled = true;
            SubmitSearch();
        };
        AutomationProperties.SetName(significant, LearningWords.SignificantName);
        ToolTipService.SetToolTip(significant, LearningWords.SignificantHelp);
        AutomationProperties.SetHelpText(significant, LearningWords.SignificantHelp);
        significant.Checked += (_, _) => FilterChosen();
        significant.Unchecked += (_, _) => FilterChosen();
        foreach (var (box, name) in new[] { (project, LearningWords.ProjectFilter), (tool, LearningWords.ToolFilter), (confidence, LearningWords.ConfidenceFilter) })
        {
            AutomationProperties.SetName(box, name);
            box.MinWidth = 150;
            box.SelectionChanged += (_, _) => FilterChosen();
        }
        Fill(tool, LearningWords.AnyTool, LearningFilter.Tools.Select(t => (LearningWords.ToolName(t), t)));
        Fill(confidence, LearningWords.AnyConfidence, LearningFilter.Confidences.Select(c => (LearningWords.Capitalized(c), c)));
        Fill(project, LearningWords.AnyProject, []);

        // Search and the filters in two rows, so every filter stays visible beside an open group; the second wraps in a narrow window.
        var searchRow = new Grid { ColumnSpacing = Ui.Space(2) };
        searchRow.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        searchRow.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        searchRow.Children.Add(search);
        Grid.SetColumn(significant, 1);
        searchRow.Children.Add(significant);
        var menus = new FlowPanel { Spacing = Ui.Space(2) };
        foreach (var box in new[] { project, tool, confidence }) menus.Children.Add(box);
        var filters = Ui.Column(Ui.Space(2));
        filters.Children.Add(searchRow);
        filters.Children.Add(menus);

        // Reading, and why there are no groups; a failed first read says so and is no empty list.
        status.Children.Add(spinner);
        status.Children.Add(statusTitle);
        status.Children.Add(statusMessage);
        AutomationProperties.SetAccessibilityView(spinner, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Raw);
        AutomationProperties.SetName(rowsHost, LearningWords.ListName);

        // The selection a merge works on: what it holds, to clear, and the way to the question.
        selectionBar.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        selectionBar.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        selectionBar.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        selectionBar.Children.Add(selectionText);
        Grid.SetColumn(clearSelection, 1);
        Grid.SetColumn(mergeButton, 2);
        selectionBar.Children.Add(clearSelection);
        selectionBar.Children.Add(mergeButton);
        ToolTipService.SetToolTip(mergeButton, LearningWords.MergeChoose);
        clearSelection.Click += (_, _) => session.ClearMerge();
        mergeButton.Click += (_, _) => Fault.Run(() => MergeQuestionAsync(null));
        var top = Ui.Column(Ui.Space(3));
        top.Padding = new Thickness(Ui.Space(5), Ui.Space(5), Ui.Space(5), Ui.Space(2));
        top.Children.Add(PageScaffold.Header(Destination, refresh));
        top.Children.Add(filters);
        top.Children.Add(selectionBar);
        top.Children.Add(listError);
        var list = Ui.Column(Ui.Space(2));
        list.Padding = new Thickness(Ui.Space(5), 0, Ui.Space(5), Ui.Space(3));
        list.Children.Add(rowsHost);
        list.Children.Add(status);
        var pager = Ui.Row(Ui.Space(2));
        pager.Padding = new Thickness(Ui.Space(5), Ui.Space(2), Ui.Space(5), Ui.Space(2));
        pageLabel.VerticalAlignment = VerticalAlignment.Center;
        pager.Children.Add(previous);
        pager.Children.Add(pageLabel);
        pager.Children.Add(next);
        mergeHint.VerticalAlignment = VerticalAlignment.Center;
        mergeHint.Margin = new Thickness(Ui.Space(3), 0, 0, 0);
        pager.Children.Add(mergeHint);

        pane = new Grid();
        pane.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        pane.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        pane.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        pane.Children.Add(top);
        var scroll = new ScrollViewer { Content = list, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };
        Grid.SetRow(scroll, 1);
        pane.Children.Add(scroll);
        Grid.SetRow(pager, 2);
        pane.Children.Add(pager);

        inspectorHost = new Border { Child = inspector, Width = InspectorWidth, Visibility = Visibility.Collapsed, Style = Ui.Style("AqInspectorStyle") };
        layout = new Grid();
        layout.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        layout.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        layout.Children.Add(pane);
        Grid.SetColumn(inspectorHost, 1);
        layout.Children.Add(inspectorHost);
        // What the last change said sits above the list and the group, so it is where the person is looking at every width, also when the group replaces the list.
        var banner = new Grid { ColumnSpacing = Ui.Space(2), Padding = new Thickness(Ui.Space(5), Ui.Space(2), Ui.Space(5), Ui.Space(2)), Visibility = Visibility.Collapsed };
        banner.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        banner.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        banner.Children.Add(outcome);
        Grid.SetColumn(dismiss, 1);
        banner.Children.Add(dismiss);
        dismiss.Click += (_, _) =>
        {
            session.DismissOutcome();
            _ = refresh.Focus(FocusState.Programmatic);
        };
        outcomeBanner = banner;
        var root = new Grid();
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        root.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        root.Children.Add(banner);
        Grid.SetRow(layout, 1);
        root.Children.Add(layout);
        Content = root;
        SizeChanged += (_, _) => Measured();

        // The window caches this page, so it listens while it is on screen, draws what it missed when it returns, and reads the list when there is none.
        Loaded += (_, _) =>
        {
            session.Changed += Render;
            listening = true;
            Measured();
            Render();
            Fault.Run(session.ArrivedAsync);
        };
        Unloaded += (_, _) =>
        {
            session.Changed -= Render;
            listening = false;
        };
    }

    /// <summary>Raised when a group opens or closes, so the window can give the page the room a group needs.</summary>
    public event Action<bool>? InspectorChanged;

    public bool IsListening => listening;

    /// <summary>True while a group is open, which the window uses to keep its navigation pane out of the way.</summary>
    public bool InspectorIsOpen => session.Selected is not null;

    /// <summary>Whether the first read of the list has an outcome (the groups, or why not); the launch check captures after it.</summary>
    public bool HasRead => session.Catalog is not null || session.ListError is not null;

    /// <summary>Whether the group the launch asked for is on screen, or has failed to be.</summary>
    public bool GroupReady => session.Selected is null || session.Detail is not null || session.GroupError is not null;

    /// <summary>Whether the group replaces the list, which the launch check reports.</summary>
    public bool InspectorIsAPage => inspectorHost.Visibility == Visibility.Visible && pane.Visibility == Visibility.Collapsed;

    internal LearningSession Session => session;

    /// <summary>Shows this group, as a job's link asks (the Mac's <c>show(.learning, profileID:)</c>): beside the list, or over it in a narrow window.</summary>
    public void OpenGroup(string id)
    {
        if (id.Length == 0) return;
        lastOpener = null;
        pendingFocus = true;
        Fault.Run(() => session.ShowAsync(id));
    }

    // ---- What the person does ----

    // A group chosen by the person: the keyboard goes into it (to Close), and back to the row when it is closed.
    private void OpenRow(string id)
    {
        lastOpener = id;
        pendingFocus = true;
        Fault.Run(() => session.OpenAsync(id));
    }

    // The group takes the keyboard (on Close) from the row that opened it, or from outside the page; never from what the person has moved to inside the page meanwhile.
    private void MoveIntoGroup()
    {
        if (!pendingFocus) return;
        pendingFocus = false;
        var held = HeldBy();
        if (IsInside(held, this) && !(lastOpener is not null && rows.TryGetValue(lastOpener, out var opener) && ReferenceEquals(held, opener))) return;
        inspectorHost.UpdateLayout();
        _ = inspector.FocusClose();
    }

    private void CloseGroup()
    {
        var inside = IsInside(HeldBy(), inspectorHost);
        var opener = session.Selected is { } id ? id : null;
        session.Close();
        Render();
        UpdateLayout();
        if (inside) GiveBackTheKeyboard(opener);
    }

    // The keyboard returns to the row that opened the group, else to the first row, else to Refresh.
    private void GiveBackTheKeyboard(string? id)
    {
        var target = (id is not null && rows.TryGetValue(id, out var row) ? row : null) ?? rows.Values.FirstOrDefault(r => r.Visibility == Visibility.Visible);
        if (target is null || !target.Focus(FocusState.Programmatic)) _ = refresh.Focus(FocusState.Programmatic);
    }

    /// <summary>Return in the search box: the search as typed, as Go reads it, from the first page.</summary>
    internal void SubmitSearch() => Fault.Run(() => session.SearchAsync(search.Text));

    // ---- The merge selection and the questions that come first ----

    private LearningItem ItemOf(LearningProfile profile) => LearningItem.Group(profile.Id, profile.Label, session.Catalog?.Revision ?? 0);

    private void Toggle(LearningProfile profile) => session.ToggleMerge(ItemOf(profile));

    private bool OthersSelected(LearningProfile profile) => session.Merge.Items.Any(item => item.Key != ItemOf(profile).Key);

    // The context menu's way into a merge: the group joins the selection first, so the question never offers a destination it cannot keep.
    private Task AddAndAskAsync(LearningProfile profile)
    {
        var item = ItemOf(profile);
        if (!session.Merge.Contains(item)) session.ToggleMerge(item);
        return session.Merge.Contains(item) ? MergeQuestionAsync(profile.Id) : Task.CompletedTask;
    }

    private ContentDialog Question(string title, UIElement content, string action, bool destructive)
    {
        var dialog = new ContentDialog
        {
            XamlRoot = XamlRoot,
            Title = title,
            Content = content,
            PrimaryButtonText = action,
            CloseButtonText = LearningWords.Cancel,
            // Cancel is the default: Enter and Escape both leave things as they are.
            DefaultButton = ContentDialogButton.Close,
        };
        if (destructive)
        {
            dialog.PrimaryButtonStyle = Ui.Style("AqDestructiveButtonStyle");
            Ui.MakeDestructive(dialog);
        }
#if TEST_HOOKS
        asking = dialog;
        answered = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
#endif
        return dialog;
    }

    /// <summary>Merge…: the selection as it is reviewed here, the group to keep, and what will happen; the merge sends what was reviewed or says why not.</summary>
    internal async Task MergeQuestionAsync(string? preset)
    {
        var reviewed = session.Merge.Items.ToList();
        var targets = session.Merge.Targets;
        var content = Ui.Column(Ui.Space(2));
        string? target = null;
        var effect = Ui.Secondary("", caption: false);
        if (targets.Count == 0)
        {
            content.Children.Add(Ui.Secondary(LearningWords.MergeNeedsTarget, caption: false));
        }
        else
        {
            target = preset is not null && targets.Any(t => t.Identity == preset) ? preset : targets[0].Identity;
            var keep = Ui.Named(new ComboBox(), LearningWords.Keep);
            foreach (var item in targets) keep.Items.Add(new ComboBoxItem { Content = item.Label, Tag = item.Identity });
            keep.SelectedItem = keep.Items.OfType<ComboBoxItem>().First(i => (string)i.Tag == target);
            var listed = Ui.Column(Ui.Space(1));
            void Show()
            {
                var kept = targets.First(t => t.Identity == target).Label;
                effect.Text = Words.Fill(LearningWords.MergeEffect, kept);
                listed.Children.Clear();
                foreach (var item in reviewed)
                {
                    var tail = item.Identity == target && item.IsGroup ? LearningWords.Kept : session.Merge.MovesWithItsGroup(item) ? LearningWords.MovesWithGroup : "";
                    listed.Children.Add(Ui.Text($"{(item.IsGroup ? LearningWords.Group : LearningWords.Workload)}: {item.Label}{tail}", "CaptionTextBlockStyle"));
                }
            }
            keep.SelectionChanged += (_, _) =>
            {
                target = (string)((ComboBoxItem)keep.SelectedItem).Tag;
                Show();
            };
            Show();
            content.Children.Add(keep);
            content.Children.Add(effect);
            content.Children.Add(new ScrollViewer { Content = listed, MaxHeight = 140 });
        }
        var title = Words.Fill(LearningWords.MergeTitle, LearningWords.Plural(reviewed.Count(i => !session.Merge.MovesWithItsGroup(i)), "item", Culture));
        var dialog = Question(title, content, LearningWords.Merge, destructive: false);
        dialog.IsPrimaryButtonEnabled = target is not null;
        // The merge sends what was reviewed, or says why it cannot.
        await AskAsync(dialog, () => target is { } kept ? session.ConfirmMergeAsync(kept, reviewed) : Task.CompletedTask);
    }

    // The question over the window; what the person confirms is done, and what they decline is left as it was.
    private async Task AskAsync(ContentDialog dialog, Func<Task> confirmed)
    {
        try
        {
            if (await dialog.ShowAsync() == ContentDialogResult.Primary) await confirmed();
        }
        finally
        {
            KeepTheKeyboard();
#if TEST_HOOKS
            answered?.TrySetResult();
#endif
        }
    }

    // A question closes over what held the keyboard, which may be gone by now (the selection a merge cleared, the workload a split moved): it is never left with nothing.
    private void KeepTheKeyboard()
    {
        if (HeldBy() is { } held && IsInside(held, this)) return;
        GiveBackTheKeyboard(session.Selected);
    }

    private void AskSplit(LearningDetail detail, LearningMember member)
    {
        var body = Ui.Text(Words.Fill(LearningWords.SplitBody, member.Label));
        var (id, revision, family) = (detail.Profile.Id, detail.Revision, member.Family);
        var dialog = Question(LearningWords.SplitTitle, body, LearningWords.Split, destructive: false);
        Fault.Run(() => AskAsync(dialog, () => session.ConfirmSplitAsync(family, id, revision)));
    }

    private void AskReset(LearningDetail detail)
    {
        var (id, revision) = (detail.Profile.Id, detail.Revision);
        var dialog = Question(LearningWords.ResetTitle, Ui.Text(LearningWords.ResetBody), LearningWords.Reset, destructive: true);
        Fault.Run(() => AskAsync(dialog, () => session.ConfirmResetAsync(id, revision)));
    }

    private void FilterChosen()
    {
        if (syncing) return;
        Fault.Run(() => session.FilterAsync(CurrentFilter()));
    }

    private LearningFilter CurrentFilter() => new(
        (project.SelectedItem as ComboBoxItem)?.Tag as string,
        (tool.SelectedItem as ComboBoxItem)?.Tag as string,
        (confidence.SelectedItem as ComboBoxItem)?.Tag as string,
        significant.IsChecked == true);

    // ---- Layout ----

    // The page's width as the layout sees it: the window's, less the icons-only pane the Mac's page keeps beside it.
    private void Measured()
    {
        var width = Ancestor<NavigationView>(this)?.ActualWidth ?? 0;
        var available = width > 0 ? width - CompactPane : ActualWidth;
        session.SetNarrow(available > 0 && available < NarrowBelow);
        Arrange();
    }

    // Beside the list the group takes the Mac's column; in a page too narrow for both it replaces the list, with Close to go back.
    private void Arrange()
    {
        var open = session.Selected is not null;
        var narrow = open && session.Narrow;
        inspectorHost.Visibility = open ? Visibility.Visible : Visibility.Collapsed;
        inspectorHost.Width = narrow ? double.NaN : InspectorWidth;
        inspectorHost.HorizontalAlignment = HorizontalAlignment.Stretch;
        layout.ColumnDefinitions[1].Width = narrow ? new GridLength(1, GridUnitType.Star) : GridLength.Auto;
        layout.ColumnDefinitions[0].Width = narrow ? new GridLength(0) : new GridLength(1, GridUnitType.Star);
        pane.Visibility = narrow ? Visibility.Collapsed : Visibility.Visible;
        if (open != wasOpen)
        {
            wasOpen = open;
            InspectorChanged?.Invoke(open);
        }
    }

    // ---- Drawing ----

    private static CultureInfo Culture => CultureInfo.CurrentCulture;

    private static TimeZoneInfo Zone => TimeZoneInfo.Local;

    // The one place the page draws from: everything it shows follows the session, so what is on screen never depends on the order answers arrived in.
    private void Render()
    {
        if (!listening || XamlRoot is null) return;
        var held = HeldBy();
        var inInspector = IsInside(held, inspectorHost);
        var heldInPage = IsInside(held, this) && !inInspector;
        var heldRow = rows.FirstOrDefault(r => ReferenceEquals(r.Value, held) || ReferenceEquals(r.Value.PickButton, held)).Key;
        var heldPick = heldRow is not null && ReferenceEquals(rows[heldRow].PickButton, held);
        SyncControls();
        RenderBanner();
        RenderOutcome();
        RenderList();
        RenderSelection();
        RenderPager();
        Arrange();
        inspector.Render();
        // A group the page closed itself (a narrow window gives the list back) leaves the keyboard on the row it was opened from; a refresh leaves it where it is, and
        // a row that is gone hands it to the first one.
        if (inInspector && session.Selected is null) GiveBackTheKeyboard(lastOpener);
        else if (heldInPage && !IsInside(held, this))
        {
            // What held the keyboard was turned off or taken away (the selection cleared after a merge, a row that is gone): the same row's button, else the row, else the first.
            if (heldRow is not null && rows.TryGetValue(heldRow, out var same) && (heldPick && same.PickButton.IsEnabled ? same.PickButton.Focus(FocusState.Programmatic) : same.Focus(FocusState.Programmatic))) return;
            GiveBackTheKeyboard(null);
        }
        if (session.Selected is null) pendingFocus = false;
        else MoveIntoGroup();
    }

    private void SyncControls()
    {
        var (_, _, filter) = session.Wanted;
        syncing = true;
        try
        {
            var projects = session.Projects;
            var key = string.Join("\u001f", projects);
            if (key != projectsKey)
            {
                projectsKey = key;
                Fill(project, LearningWords.AnyProject, projects.Select(p => (p, p)));
            }
            Select(project, filter.Project);
            Select(tool, filter.Tool);
            Select(confidence, filter.Confidence);
            significant.IsChecked = filter.Significant;
        }
        finally
        {
            syncing = false;
        }
    }

    private static void Fill(ComboBox box, string any, IEnumerable<(string Name, string Value)> choices)
    {
        box.Items.Clear();
        box.Items.Add(new ComboBoxItem { Content = any, Tag = null });
        foreach (var (name, value) in choices) box.Items.Add(new ComboBoxItem { Content = name, Tag = value });
        box.SelectedIndex = 0;
    }

    private static void Select(ComboBox box, string? value)
    {
        var item = box.Items.OfType<ComboBoxItem>().FirstOrDefault(i => (i.Tag as string) == value) ?? box.Items.OfType<ComboBoxItem>().First();
        if (!ReferenceEquals(box.SelectedItem, item)) box.SelectedItem = item;
    }

    // What the last change said: its result or Go's refusal, above the page where the person is looking, said once. A read never takes it away.
    private void RenderOutcome()
    {
        if (session.ShownOutcome is { } shown)
        {
            if (shown.Refusal) outcome.Show(shown.Text, Tone.Caution, NoticeLine.Warning);
            else outcome.Show(shown.Text, Tone.Positive, NoticeLine.Done);
            outcomeBanner.Visibility = Visibility.Visible;
        }
        else
        {
            outcome.Hide();
            outcomeBanner.Visibility = Visibility.Collapsed;
        }
        if (session.OutcomeEvent == toldOutcome) return;
        toldOutcome = session.OutcomeEvent;
        if (session.ShownOutcome is { } told) outcome.Say(told.Refusal);
    }

    // The selection a merge works on, and each button that depends on it, from the session's gates.
    private void RenderSelection()
    {
        var gates = session.Gates;
        selectionBar.Visibility = session.Merge.IsEmpty ? Visibility.Collapsed : Visibility.Visible;
        selectionText.Text = session.Merge.Summary(Culture);
        clearSelection.IsEnabled = gates.CanClear;
        mergeButton.IsEnabled = gates.CanMerge;
        foreach (var row in rows.Values) row.SetCanPick(gates.CanPick);
        mergeHint.Visibility = session.Merge.IsEmpty && session.View == LearningView.List ? Visibility.Visible : Visibility.Collapsed;
    }

    // What the list's last read said, apart from the group's, and said once.
    private void RenderBanner()
    {
        if (session.ListError is { } failure) listError.Show(failure);
        else listError.Hide();
        if (session.ListEvent == toldListError) return;
        toldListError = session.ListEvent;
        if (session.ListError is not null) listError.Say(refusal: true);
    }

    private void RenderList()
    {
        var view = session.View;
        List<LearningProfile> groups = view == LearningView.List ? session.Catalog!.Profiles : [];
        var wanted = groups.Select(g => g.Id).ToList();
        // A row is made once for a group and updated; one that is gone is dropped.
        foreach (var id in rows.Keys.Except(wanted).ToList()) rows.Remove(id);
        for (var i = 0; i < groups.Count; i++)
        {
            if (!rows.TryGetValue(groups[i].Id, out var row)) rows[groups[i].Id] = row = new LearningRowView(new LearningRowCommands(OpenRow, Toggle, p => Fault.Run(() => AddAndAskAsync(p)), OthersSelected));
            row.Update(groups[i], Culture, Zone);
            row.SetPosition(i + 1, groups.Count);
            row.SetSelected(groups[i].Id == session.Selected);
            row.SetPicked(session.Merge.Contains(ItemOf(groups[i])));
        }
        // The panel is changed only when the order is, and the row that held the keyboard gets it back.
        var current = rowsHost.Children.OfType<LearningRowView>().Select(r => r.Profile.Id).ToList();
        if (!current.SequenceEqual(wanted))
        {
            var heldRow = rows.FirstOrDefault(r => ReferenceEquals(r.Value, HeldBy())).Key;
            rowsHost.Children.Clear();
            foreach (var id in wanted) rowsHost.Children.Add(rows[id]);
            if (heldRow is not null && rows.TryGetValue(heldRow, out var back)) _ = back.Focus(FocusState.Programmatic);
        }
        rowsHost.Visibility = groups.Count > 0 ? Visibility.Visible : Visibility.Collapsed;
        // Nothing learned yet is said only when Go said so; a read that failed says why and nothing else.
        spinner.Visibility = view == LearningView.Loading ? Visibility.Visible : Visibility.Collapsed;
        statusTitle.Visibility = view is LearningView.Nothing or LearningView.NoMatch ? Visibility.Visible : Visibility.Collapsed;
        (statusTitle.Text, statusMessage.Text) = view switch
        {
            LearningView.Nothing => (LearningWords.NothingTitle, LearningWords.Nothing),
            LearningView.NoMatch => (LearningWords.NoMatchTitle, LearningWords.NoMatch),
            LearningView.Failed => ("", LearningWords.TryAgain),
            LearningView.Loading => ("", LearningWords.Loading),
            _ => ("", ""),
        };
        status.Visibility = view == LearningView.List ? Visibility.Collapsed : Visibility.Visible;
    }

    // Previous and Next follow the page on screen and nothing else, so they are right whatever order answers arrived in.
    private void RenderPager()
    {
        var catalog = session.Catalog;
        pageLabel.Text = catalog is null ? LearningWords.NoWorkloads : LearningWords.PageLabel(catalog, Culture);
        previous.IsEnabled = session.HasPrevious;
        next.IsEnabled = session.HasNext;
    }

    // ---- Focus and the tree ----

    private object? HeldBy() => XamlRoot is null ? null : FocusManager.GetFocusedElement(XamlRoot);

    private static bool IsInside(object? element, DependencyObject host)
    {
        for (var node = element as DependencyObject; node is not null; node = VisualTreeHelper.GetParent(node))
        {
            if (ReferenceEquals(node, host)) return true;
        }
        return false;
    }

    private static T? Ancestor<T>(DependencyObject element) where T : class
    {
        for (var parent = VisualTreeHelper.GetParent(element); parent is not null; parent = VisualTreeHelper.GetParent(parent))
        {
            if (parent is T found) return found;
        }
        return null;
    }

    /// <summary>A button with only an icon glyph (see <c>Ui.Symbols</c>); its name is its tooltip.</summary>
    internal static Button IconButton(string glyph, string name)
    {
        var button = Ui.Named(new Button { Content = new FontIcon { Glyph = glyph, FontSize = 14 } }, name);
        ToolTipService.SetToolTip(button, name);
        return button;
    }
}
