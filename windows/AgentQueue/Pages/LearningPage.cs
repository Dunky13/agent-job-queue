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
    private readonly NoticeLine listError = new();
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
    private int toldListError, toldAnswered;
    private string? lastOpener;

    public LearningPage(QueueMonitor monitor)
    {
        this.monitor = monitor;
        session = new LearningSession(monitor.Backend.Learning);
        inspector = new LearningDetailView(session, CloseGroup);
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
            // A project name can be 120 characters: the menu keeps to a width, and the whole name is its tip.
            box.MaxWidth = 260;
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

        var top = Ui.Column(Ui.Space(3));
        top.Padding = new Thickness(Ui.Space(5), Ui.Space(5), Ui.Space(5), Ui.Space(2));
        top.Children.Add(PageScaffold.Header(Destination, refresh));
        top.Children.Add(filters);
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

        // F5 and Ctrl+R refresh the list while the group covers it, where Refresh itself is collapsed with the list; beside the list the button has them.
        Commands.Bind(inspector, AppCommands.Refresh, () =>
        {
            if (pane.Visibility == Visibility.Visible) return false;
            Fault.Run(session.RefreshAsync);
            Commands.Record(AppCommands.Refresh);
            return true;
        });
        inspectorHost = new Border { Child = inspector, Width = InspectorWidth, Visibility = Visibility.Collapsed, Style = Ui.Style("AqInspectorStyle") };
        layout = new Grid();
        layout.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        layout.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        layout.Children.Add(pane);
        Grid.SetColumn(inspectorHost, 1);
        layout.Children.Add(inspectorHost);
        Content = layout;
        SizeChanged += (_, _) => Measured();
        // The window keeps this page, so an error in a read the page started by itself is reported whether or not the page is on screen.
        session.Faulted += Fault.Report;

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

    // A group chosen: with a click or a key the keyboard goes into it (to Close) and back to the row when it is closed; UI Automation's Select shows it and leaves the
    // keyboard where the screen reader's cursor is.
    private void OpenRow(string id, bool moveFocus)
    {
        lastOpener = id;
        pendingFocus = moveFocus;
        Fault.Run(() => session.OpenAsync(id));
    }

    // The group takes the keyboard, on Close, as soon as it is on screen: the person asked for it with the click that is being answered.
    private void MoveIntoGroup()
    {
        if (!pendingFocus) return;
        pendingFocus = false;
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
        // Where the keyboard is, read once before anything on the page changes: removing a row or collapsing the list already makes WinUI move it.
        var held = HeldBy();
        var inInspector = IsInside(held, inspectorHost);
        var inPane = IsInside(held, pane);
        SyncControls();
        RenderBanner();
        RenderList(held);
        RenderPager(held);
        Arrange();
        inspector.Render();
        // A group the page closed itself (a narrow window gives the list back) leaves the keyboard on the row it was opened from; a refresh leaves it where it is.
        if (inInspector && session.Selected is null) GiveBackTheKeyboard(lastOpener);
        // The list went under the group (the window turned narrow) while it held the keyboard: the keyboard goes to the group.
        else if (inPane && pane.Visibility == Visibility.Collapsed) _ = inspector.FocusClose();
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
        foreach (var (name, value) in choices) box.Items.Add(new ComboBoxItem { Content = name, Tag = value, MaxWidth = 260 });
        foreach (var item in box.Items.OfType<ComboBoxItem>()) ToolTipService.SetToolTip(item, (string)item.Content);
        box.SelectedIndex = 0;
    }

    private static void Select(ComboBox box, string? value)
    {
        var item = box.Items.OfType<ComboBoxItem>().FirstOrDefault(i => (i.Tag as string) == value) ?? box.Items.OfType<ComboBoxItem>().First();
        if (!ReferenceEquals(box.SelectedItem, item)) box.SelectedItem = item;
        ToolTipService.SetToolTip(box, (string)item.Content);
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

    private void RenderList(object? held)
    {
        // The row that holds the keyboard, and the rows around it, are decided before the list changes: a row that goes hands the keyboard to its neighbour.
        var before = rowsHost.Children.OfType<LearningRowView>().Select(r => r.Profile.Id).ToList();
        var heldRow = rows.FirstOrDefault(r => ReferenceEquals(r.Value, held)).Key;
        var neighbours = heldRow is null ? [] : Neighbours(before, heldRow);
        var view = session.View;
        List<LearningProfile> groups = view == LearningView.List ? session.Catalog!.Profiles : [];
        var wanted = groups.Select(g => g.Id).ToList();
        // A row is made once for a group and updated; one that is gone is dropped.
        foreach (var id in rows.Keys.Except(wanted).ToList()) rows.Remove(id);
        for (var i = 0; i < groups.Count; i++)
        {
            if (!rows.TryGetValue(groups[i].Id, out var row)) rows[groups[i].Id] = row = new LearningRowView(OpenRow);
            row.Update(groups[i], Culture, Zone);
            row.SetPosition(i + 1, groups.Count);
            row.SetSelected(groups[i].Id == session.Selected);
        }
        // The panel is changed only when the order is.
        if (!before.SequenceEqual(wanted))
        {
            rowsHost.Children.Clear();
            foreach (var id in wanted) rowsHost.Children.Add(rows[id]);
            if (heldRow is not null) HandOn(heldRow, neighbours, wanted);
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
    private void RenderPager(object? held)
    {
        var catalog = session.Catalog;
        pageLabel.Text = catalog is null ? LearningWords.NoWorkloads : LearningWords.PageLabel(catalog, Culture);
        // The button that was just pressed goes off on the first or the last page: it hands the keyboard to the other one (or the search box) first.
        FocusHandoff.Hand(held, previous, session.HasPrevious, () => session.HasNext ? next : search);
        FocusHandoff.Hand(held, next, session.HasNext, () => session.HasPrevious ? previous : search);
        previous.IsEnabled = session.HasPrevious;
        next.IsEnabled = session.HasNext;
        // What a read the person asked for found is said once: nothing else says it when the page's own list changes under the keyboard.
        if (session.ListAnswered == toldAnswered) return;
        toldAnswered = session.ListAnswered;
        Announce.Say(pageLabel, session.View == LearningView.NoMatch ? $"{LearningWords.NoMatchTitle}. {LearningWords.NoMatch}" : pageLabel.Text, refusal: false);
    }

    // The rows next to the one that holds the keyboard, nearest first (the one after it, then the one before it, and so on out).
    private static List<string> Neighbours(List<string> order, string id)
    {
        var at = order.IndexOf(id);
        var result = new List<string>();
        for (var step = 1; step < order.Count; step++)
        {
            if (at + step < order.Count) result.Add(order[at + step]);
            if (at - step >= 0) result.Add(order[at - step]);
        }
        return result;
    }

    // The row that held the keyboard gets it back; when it is gone, its nearest neighbour that is still there, else the first row.
    private void HandOn(string heldRow, List<string> neighbours, List<string> wanted)
    {
        var target = wanted.Contains(heldRow) ? heldRow : neighbours.FirstOrDefault(wanted.Contains) ?? wanted.FirstOrDefault();
        if (target is not null && rows.TryGetValue(target, out var row)) _ = row.Focus(FocusState.Programmatic);
        else _ = search.Focus(FocusState.Programmatic);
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
