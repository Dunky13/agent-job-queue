#if TEST_HOOKS
using System.Globalization;
using System.Text.RegularExpressions;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;
using static AgentQueue.Pages.ProofKit;

namespace AgentQueue.Pages;

internal sealed partial class LearningPage
{
    // The question on screen, which the proof answers.
    private ContentDialog? asking;
    private static TaskCompletionSource? answered;

    /// <summary>What the page shows, for the report: the rows, the state, the group, and whether the group is the page.</summary>
    internal Dictionary<string, string> Shown() => new()
    {
        ["rows"] = string.Join(" | ", rowsHost.Children.OfType<LearningRowView>().Select(r => r.TitleText + " / " + r.ConfidenceText + " / " + string.Join(",", r.TagTexts) + " / " + r.LineText)),
        ["status"] = status.Visibility == Visibility.Visible ? $"{statusTitle.Text} | {statusMessage.Text}" : "",
        ["pageLabel"] = pageLabel.Text,
        ["error"] = listError.Visibility == Visibility.Visible ? listError.Text : "",
        ["group"] = inspector.Visibility == Visibility.Visible ? inspector.TitleText : "",
        ["groupIsThePage"] = InspectorIsAPage.ToString(),
        ["narrow"] = session.Narrow.ToString(),
        ["text"] = string.Join(" | ", AllText(this)),
    };

    // Waits until nothing is being read and nothing waits for a read, on the session's own changes: yielding to the dispatcher, never sleeping.
    private async Task IdleAsync()
    {
        while (session.InFlight || session.Changing)
        {
            var changed = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
            void Raised() => changed.TrySetResult();
            session.Changed += Raised;
            try
            {
                if (!session.InFlight && !session.Changing) break;
                await Bounded(changed.Task, "the page to finish reading");
            }
            finally
            {
                session.Changed -= Raised;
            }
        }
        UpdateLayout();
        await Task.Yield();
    }

    private static readonly string[] StopsInOrder = ["button Refresh the learned workloads", "TextBox", "ToggleButton", "combo Project filter", "combo Tool filter", "combo Confidence filter", "LearningRowView"];

    private static void Press(Button button) => new ButtonAutomationPeer(button).Invoke();

    private object? Held => FocusManager.GetFocusedElement(XamlRoot);

    private static string Said(AutomationPeer? peer, Func<AutomationPeer, string> read) => peer is null ? "nothing" : read(peer);

    private LearningRowView RowOf(string label) => rows.Values.First(r => r.TitleText == label);

    /// <summary>
    /// The page's proof, through its real controls and UI Automation providers: the groups are Go's recorded ones in the Mac's order and words, the first group opens beside the list,
    /// a search applies on Return, a filter keeps the search the list answers and never text not yet submitted, a page counts from the page on screen also after a failure, a failed
    /// read says why in its own place and is said once while the list stays, a group opens with the keyboard going into it and back to its row, a refresh keeps the keyboard and the
    /// group and reads the list only, Go's text is shown as text, and what each control is called, how it is reached and what it says to UI Automation.
    /// </summary>
    internal async Task<PageProof> ProveAsync()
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
        return new PageProof(checks, seen, error);
    }

    private async Task ProveStepsAsync(Dictionary<string, bool> checks, Dictionary<string, string> seen)
    {
        var recorded = ((FixtureBackend)monitor.Backend).RecordedLearning ?? throw new InvalidOperationException("The Learning proof needs recorded groups.");
        void Check(string what, bool ok) => checks[what] = ok;
        await IdleAsync();
        var first = session.Catalog ?? throw new InvalidOperationException("The first read of the groups has no answer.");
        var names = first.Profiles.Select(p => p.Label).ToList();
        string Last() => recorded.Requests.Last(r => r.StartsWith("profiles list", StringComparison.Ordinal));
        string LastShow() => recorded.Requests.Last(r => r.StartsWith("profiles show", StringComparison.Ordinal));
        List<string> Names() => rowsHost.Children.OfType<LearningRowView>().Select(r => r.TitleText).ToList();

        // ---- The first read, and the page as the Mac words it ----
        seen["first request"] = recorded.Requests[0];
        Check("the first read asks for the first page with no search and no filter, as the Mac does", recorded.Requests[0] == "profiles list --offset 0 --limit 50 --query  --json");
        seen["names"] = string.Join(" | ", Names());
        Check("the rows are Go's groups in Go's order", Names().SequenceEqual(names) && names.Count == 7);
        var row = rows[first.Profiles[0].Id];
        seen["first row"] = $"{row.TitleText} / {row.ConfidenceText} / {string.Join(",", row.TagTexts)} / {row.LineText}";
        Check("a row says its name and Go's confidence word", row.TitleText == "Edited tests" && row.ConfidenceText == "Unknown confidence");
        Check("a row's tags are its project, tool and operation", row.TagTexts.SequenceEqual(["big", "Go", "tests"]));
        Check("a row's line is the runs, the incomplete runs, the peaks and the last run, as the Mac writes it", Regex.IsMatch(row.LineText, @"^4 runs · 2 incomplete · peak 1 GiB · 1 CPU core · last run \w{3} \d{1,2}, 2026$"));
        Check("a row is named by everything it shows, joined with commas, and is item 1 of 7", LearningDetailView.PeerName(row).StartsWith("Edited tests, Unknown confidence, big, Go, tests, 4 runs", StringComparison.Ordinal)
            && AutomationProperties.GetPositionInSet(row) == 1 && AutomationProperties.GetSizeOfSet(row) == 7);
        var text = AllText(this);
        seen["page text"] = string.Join(" | ", text);
        Check("the page says nothing the Mac does not, and no sentence names the Mac", !text.Any(t => t.Contains("Mac", StringComparison.Ordinal)));
        Check("the page label counts the page", pageLabel.Text == "1–7 of 7");
        Check("Previous and Next are off when the page is the only one", !previous.IsEnabled && !next.IsEnabled);
        Check("the search and the filters have the Mac's words", search.PlaceholderText == LearningWords.Search && AutomationProperties.GetName(search) == LearningWords.Search
            && AutomationProperties.GetName(significant) == LearningWords.SignificantName && AutomationProperties.GetName(project) == "Project filter"
            && AutomationProperties.GetName(tool) == "Tool filter" && AutomationProperties.GetName(confidence) == "Confidence filter");
        seen["menus"] = string.Join(" / ", new[] { project, tool, confidence }.Select(b => string.Join(",", b.Items.OfType<ComboBoxItem>().Select(i => i.Content))));
        Check("the project menu lists Go's projects, the tool menu the Mac's tools in its order and the confidence menu its four", project.Items.OfType<ComboBoxItem>().Select(i => (string)i.Content).SequenceEqual(["Any project", "big", "legacy", "small"])
            && tool.Items.OfType<ComboBoxItem>().Select(i => (string)i.Content).SequenceEqual(["Any tool", "Go", "JavaScript", "Python", "Swift", "Cargo", "Make", "GNU make", "Just", "Docker", "Gradle", "Maven", "Xcode", "Shell", "Other"])
            && confidence.Items.OfType<ComboBoxItem>().Select(i => (string)i.Content).SequenceEqual(["Any confidence", "High", "Medium", "Low", "Unknown"]));
        Check("every menu starts at Any", project.SelectedIndex == 0 && tool.SelectedIndex == 0 && confidence.SelectedIndex == 0 && significant.IsChecked == false);
        Check("the list is a list to UI Automation with a name, and a row is a list item that can be invoked and selected",
            FrameworkElementAutomationPeer.CreatePeerForElement(rowsHost) is { } list && list.GetAutomationControlType() == AutomationControlType.List && list.GetName() == LearningWords.ListName
            && FrameworkElementAutomationPeer.CreatePeerForElement(row) is { } item && item.GetAutomationControlType() == AutomationControlType.ListItem
            && item.GetPattern(PatternInterface.Invoke) is not null && item.GetPattern(PatternInterface.SelectionItem) is not null);

        // ---- The first group opens beside the list, and its content is Go's ----
        Check("the first group opens beside the list as the Mac does, chosen by the page and not the person", session.Selected == first.Profiles[0].Id && session.Automatic && inspector.ShowsContent);
        Check("the open group's row is the selected item", row.IsSelected && rows.Values.Count(r => r.IsSelected) == 1
            && FrameworkElementAutomationPeer.CreatePeerForElement(row)?.GetPattern(PatternInterface.SelectionItem) is Microsoft.UI.Xaml.Automation.Provider.ISelectionItemProvider { IsSelected: true });
        var detail = session.Detail ?? throw new InvalidOperationException("The first group has no answer.");
        var inside = AllText(inspector);
        seen["group text"] = string.Join(" | ", inside);
        Check("the group has its name, its confidence word and its counts", inspector.TitleText == "Edited tests" && inside.Contains(detail.Profile.ConfidenceText) && inside.Contains("2 workloads · 2 variants"));
        Check("the group has the Mac's headings in the Mac's order", new[] { LearningWords.Estimate, LearningWords.Runs, LearningWords.Parameters, LearningWords.Workloads }.All(inside.Contains)
            && inside.IndexOf(LearningWords.Estimate) < inside.IndexOf(LearningWords.Runs) && inside.IndexOf(LearningWords.Runs) < inside.IndexOf(LearningWords.Parameters) && inside.IndexOf(LearningWords.Parameters) < inside.IndexOf(LearningWords.Workloads));
        Check("the estimate is Go's with the sentence of what it rests on, in this computer's words", detail.Prediction is { } prediction && inside.Contains(LearningWords.EstimateLine(prediction, CultureInfo.CurrentCulture))
            && inside.Contains(LearningWords.EstimateBasis(prediction.Confidence, prediction.FamilySamples, CultureInfo.CurrentCulture)) && inside.Any(t => t.EndsWith("A workload new to the group borrows this estimate.", StringComparison.Ordinal)));
        Check("the minimums are the group's floors", inside.Contains("Your minimums: RAM 4 GiB · CPU 3.5 CPU cores"));
        Check("Go's controller sentence is under the name", inside.Contains(detail.ControllerText));
        Check("with no parameter the group says what makes one count", inside.Contains(LearningWords.ParametersHelp) && inside.Contains(LearningWords.NoParameters));
        Check("a group of two workloads has no search among them and each workload is there", !session.ShowsMemberSearch && inspector.MemberNames.Count == 2);
        Check("the variants and the recent runs are disclosures with their counts", (string)inspector.Variants.Header == "Variants (2)" && (string)inspector.RecentRuns.Header == "Recent runs (6)");
        Check("the group is read once by its id", recorded.Requests.Count(r => r.StartsWith("profiles show", StringComparison.Ordinal)) == 1 && recorded.Requests.Any(r => r == $"profiles show {first.Profiles[0].Id} --json"));

        // ---- The keyboard reaches the page in the order it is drawn, a row being one stop ----
        row.UpdateLayout();
        var order = TabOrder(this, refresh);
        seen["tab order"] = string.Join(" > ", order);
        var stops = StopsInOrder.Select(o => order.IndexOf(o)).ToList();
        Check("the keyboard goes from Refresh through the search, the filters and then the rows, in the order they are drawn", stops.All(i => i >= 0) && stops.SequenceEqual(stops.Order()));
        Check("a row is one stop and its add button the next, so seven rows are not seven stops of chips", order.TakeWhile(o => o != "button Close").Count(o => o == "LearningRowView") == 7 && order.TakeWhile(o => o != "button Close").Count(o => o.StartsWith("button Add to merge selection", StringComparison.Ordinal)) == 7);

        // ---- A search applies on Return, and only then ----
        var reads = recorded.ListReads;
        search.Text = "build";
        await IdleAsync();
        Check("typing a search reads nothing until Return", recorded.ListReads == reads);
        SubmitSearch();
        await IdleAsync();
        seen["search request"] = Last();
        Check("Return searches from the first page with the search as typed", Last() == "profiles list --offset 0 --limit 50 --query build --json");
        Check("the list is what Go found", Names().SequenceEqual(["Go build"]) && pageLabel.Text == "1–1 of 1");
        Check("a group the page opened stays open while the list is searched", session.Selected == first.Profiles[0].Id && inspector.Visibility == Visibility.Visible);

        // A filter keeps the search the list answers, and never text typed since.
        search.Text = "typed after";
        tool.SelectedItem = tool.Items.OfType<ComboBoxItem>().First(i => (string)i.Content == "Go");
        await IdleAsync();
        seen["filter request"] = Last();
        Check("a filter is asked with the search the list answers and not the text typed after it", Last() == "profiles list --offset 0 --limit 50 --query build --tool go --json");
        Check("the menu shows the choice Go answered", (tool.SelectedItem as ComboBoxItem)?.Tag is "go");
        search.Text = "zzz";
        SubmitSearch();
        await IdleAsync();
        Check("a search that finds nothing says so in the Mac's words, and no group is named nothing learned", status.Visibility == Visibility.Visible && statusTitle.Text == "No matching groups" && statusMessage.Text == "Clear a filter or the search to see more groups." && rowsHost.Visibility == Visibility.Collapsed);
        search.Text = "";
        SubmitSearch();
        tool.SelectedIndex = 0;
        await IdleAsync();
        Check("clearing the search and the filter lists every group again", Names().SequenceEqual(names) && Last() == "profiles list --offset 0 --limit 50 --query  --json");

        // The toggle and the other menus.
        significant.IsChecked = true;
        await IdleAsync();
        Check("the Significant toggle asks for groups with a significant parameter", Last() == "profiles list --offset 0 --limit 50 --query  --significant --json" && statusTitle.Text == "No matching groups");
        significant.IsChecked = false;
        project.SelectedItem = project.Items.OfType<ComboBoxItem>().First(i => (string)i.Content == "big");
        await IdleAsync();
        Check("a project filter lists that project's groups", Last() == "profiles list --offset 0 --limit 50 --query  --project big --json" && Names().SequenceEqual(["Edited tests", "Go bench", "Go build"]));
        confidence.SelectedItem = confidence.Items.OfType<ComboBoxItem>().First(i => (string)i.Content == "Low");
        await IdleAsync();
        Check("the filters stack, and the menu follows what was asked", Last() == "profiles list --offset 0 --limit 50 --query  --project big --confidence low --json" && (project.SelectedItem as ComboBoxItem)?.Tag is "big");
        project.SelectedIndex = 0;
        confidence.SelectedIndex = 0;
        await IdleAsync();
        Check("every filter back to Any lists every group", Names().SequenceEqual(names) && !session.IsFiltered);

        // ---- Paging counts from the page on screen ----
        recorded.PageSize = 3;
        await session.RefreshAsync();
        await IdleAsync();
        Check("a page is the groups Go listed to a page, with its position said", Names().Count == 3 && pageLabel.Text == "1–3 of 7" && !previous.IsEnabled && next.IsEnabled);
        Press(next);
        await IdleAsync();
        seen["page 2"] = Last();
        Check("Next asks for the next page", Last() == "profiles list --offset 3 --limit 3 --query  --json");
        Check("the next page is drawn with its position", pageLabel.Text == "4–6 of 7" && previous.IsEnabled && next.IsEnabled);
        recorded.FailNextList = "no answer";
        Press(next);
        await IdleAsync();
        Check("a step that failed leaves the page on screen as it was", pageLabel.Text == "4–6 of 7" && listError.Visible());
        _ = next.Focus(FocusState.Keyboard);
        Press(next);
        await IdleAsync();
        seen["page 3"] = Last();
        Check("the step after a failed one is the same step, counted from the page on screen", Last() == "profiles list --offset 6 --limit 3 --query  --json" && pageLabel.Text == "7–7 of 7" && !next.IsEnabled);
        Check("the button that went off on the last page handed the keyboard to the other one", ReferenceEquals(Held, previous));
        Press(previous);
        await IdleAsync();
        Check("Previous steps back from the page on screen", Last() == "profiles list --offset 3 --limit 3 --query  --json" && pageLabel.Text == "4–6 of 7");
        Check("a page opens the first group of it, chosen by the page", session.Selected == session.Catalog!.Profiles[0].Id && session.Automatic);
        recorded.PageSize = LearningReader.PageSize;
        await session.SearchAsync("");
        await IdleAsync();
        Check("with Go's page size the groups fit one page again", Names().Count == 7 && pageLabel.Text == "1–7 of 7" && !next.IsEnabled && !previous.IsEnabled);

        // ---- A failed read says why in its own place, once, and the list stays ----
        var before = Announce.Log.Count;
        recorded.FailNextList = "the controller is down";
        Press(refresh);
        await IdleAsync();
        seen["list error"] = listError.Text;
        Check("a failed read says why in the Mac's words with Go's own after them", listError.Visible() && listError.Text == "Could not load learned workloads. the controller is down");
        Check("the failure is told to a screen reader once", Announce.Log.Skip(before).Count(m => m == listError.Text) == 1);
        Check("the groups on screen stay while the read failed", Names().SequenceEqual(names) && status.Visibility == Visibility.Collapsed);
        Check("a failure of the list is not the group's", !inspector.GroupError.Visible() && session.GroupError is null);
        Press(refresh);
        await IdleAsync();
        Check("the next read takes the sentence away", listError.Visibility == Visibility.Collapsed && Announce.Log.Skip(before).Count(m => m == "Could not load learned workloads. the controller is down") == 1);

        // ---- Go's text is text ----
        recorded.FirstGroupLabel = "<b>Go</b> & \"tests\" {0} [x]";
        await session.RefreshAsync();
        await IdleAsync();
        Check("a name with markup characters is shown as it is", rows[first.Profiles[0].Id].TitleText == "<b>Go</b> & \"tests\" {0} [x]");
        recorded.FirstGroupLabel = null;
        await session.RefreshAsync();
        await IdleAsync();

        // ---- A refresh keeps the group, the keyboard and reads the list only ----
        var groupReads = recorded.GroupReads;
        var listReads = recorded.ListReads;
        var openGroup = session.Selected;
        var second = RowOf("Go bench");
        _ = second.Focus(FocusState.Keyboard);
        await session.RefreshAsync();
        await IdleAsync();
        Check("a refresh reads the list once and no group", recorded.ListReads == listReads + 1 && recorded.GroupReads == groupReads);
        Check("a refresh keeps the keyboard on its row and the row view itself", ReferenceEquals(Held, second) && ReferenceEquals(RowOf("Go bench"), second));
        Check("a refresh keeps the open group", session.Selected == openGroup && inspector.ShowsContent);

        // ---- A group chosen by the person: the keyboard goes in, and back to the row ----
        var other = RowOf("Go tests");
        _ = other.Focus(FocusState.Keyboard);
        other.Activate();
        await IdleAsync();
        Check("choosing a row opens its group, read by its id", session.Selected == other.Profile.Id && inspector.TitleText == "Go tests" && LastShow() == $"profiles show {other.Profile.Id} --json");
        Check("the chosen row is the selected one", other.IsSelected && rows.Values.Count(r => r.IsSelected) == 1 && !session.Automatic);
        Check("the keyboard goes into the group, on Close", ReferenceEquals(Held, inspector.CloseButton));
        Check("Close has a name and a tip", AutomationProperties.GetName(inspector.CloseButton) == "Close");
        Check("Escape closes the group", inspector.PressEscape() && session.Selected is null && inspector.Visibility == Visibility.Collapsed);
        UpdateLayout();
        Check("the keyboard goes back to the row that opened it", ReferenceEquals(Held, other));

        // Choosing a row is the person asking for its group: the keyboard goes into it from wherever it was on the page.
        _ = search.Focus(FocusState.Keyboard);
        RowOf("Go build").Activate();
        await IdleAsync();
        Check("a row chosen from the search box takes the keyboard to its group", ReferenceEquals(Held, inspector.CloseButton) && session.Selected == RowOf("Go build").Profile.Id && inspector.ShowsContent);
        // UI Automation's Select shows a group and leaves the keyboard with the screen reader's cursor; selecting the open one again does nothing.
        _ = search.Focus(FocusState.Keyboard);
        var chosen = (Microsoft.UI.Xaml.Automation.Provider.ISelectionItemProvider)FrameworkElementAutomationPeer.CreatePeerForElement(RowOf("Go tests")).GetPattern(PatternInterface.SelectionItem);
        chosen.Select();
        await IdleAsync();
        Check("UI Automation's Select opens the group without taking the keyboard", session.Selected == RowOf("Go tests").Profile.Id && ReferenceEquals(Held, search) && RowOf("Go tests").IsSelected);
        var selectedReads = recorded.GroupReads;
        chosen.Select();
        await IdleAsync();
        Check("selecting a row that is selected asks for nothing", recorded.GroupReads == selectedReads);
        // The window turns narrow while the keyboard is in the list: the group covers the list, so the keyboard goes to the group.
        _ = RowOf("Go bench").Focus(FocusState.Keyboard);
        session.SetNarrow(true);
        UpdateLayout();
        Check("a list that goes under the group hands the keyboard to the group", ReferenceEquals(Held, inspector.CloseButton) && InspectorIsAPage);
        session.SetNarrow(false);
        UpdateLayout();
        Press(inspector.CloseButton);
        await IdleAsync();
        Check("Close gives the list back", session.Selected is null && inspector.Visibility == Visibility.Collapsed);

        // ---- A group that cannot be read says so in its own place ----
        recorded.FailNextGroup = "the group is gone";
        var failing = RowOf("Go bench");
        failing.Activate();
        await IdleAsync();
        seen["group error"] = inspector.GroupError.Text;
        Check("a group that cannot be read says so, with Reload Group offered", inspector.ShowsUnavailable && inspector.GroupError.Text == "Could not load this workload. the group is gone" && inspector.ReloadButton.Visibility == Visibility.Visible && inspector.ReloadButton.ActualHeight > 0);
        Check("the group's failure is not the list's", listError.Visibility == Visibility.Collapsed && !inspector.ShowsContent);
        _ = inspector.ReloadButton.Focus(FocusState.Keyboard);
        Press(inspector.ReloadButton);
        await IdleAsync();
        Check("Reload Group stays on and keeps the keyboard", inspector.ReloadButton.IsEnabled && ReferenceEquals(Held, inspector.ReloadButton));
        Check("Reload Group reads it again and takes only its own sentence away", inspector.ShowsContent && !inspector.GroupError.Visible() && inspector.TitleText == "Go bench");

        // A reload that fails says so beside the group that stays, once, and the group is not taken for a fresh one.
        var announced = Announce.Log.Count;
        recorded.FailNextGroup = "the controller is down";
        Press(inspector.ReloadButton);
        await IdleAsync();
        seen["failed reload"] = inspector.GroupError.Text;
        Check("a failed Reload Group says why beside the group, and that the group was not refreshed", inspector.GroupError.Visible() && inspector.ShowsContent
            && inspector.GroupError.Text == $"Could not load this workload. the controller is down {LearningWords.NotRefreshed}");
        Check("and says it once", Announce.Log.Skip(announced).Count(m => m == inspector.GroupError.Text) == 1);
        Press(inspector.ReloadButton);
        await IdleAsync();
        Check("the next successful reload takes it away", !inspector.GroupError.Visible() && inspector.ShowsContent);
        Press(inspector.CloseButton);
        await IdleAsync();

        // ---- A row that goes hands the keyboard to its neighbour, decided before the list changes ----
        _ = RowOf("Go build").Focus(FocusState.Keyboard);
        search.Text = "tests";
        SubmitSearch();
        await IdleAsync();
        Check("a focused row that a search removes hands the keyboard to the next row that is still there", ReferenceEquals(Held, RowOf("Go tests")) && Names().SequenceEqual(["Edited tests", "Go tests", "Issue 0 Go regression tests", "Issue 1 Go regression tests", "Issue 2 Go regression tests"]));
        Check("what a search found is said once to a screen reader", Announce.Log.Count(m => m == "1–5 of 5") == 1);
        search.Text = "";
        SubmitSearch();
        await IdleAsync();
        recorded.PageSize = 3;
        await session.SearchAsync("");
        await IdleAsync();
        _ = RowOf("Go build").Focus(FocusState.Keyboard);
        Press(next);
        await IdleAsync();
        Check("when every row goes, the keyboard goes to the first row of the new page", ReferenceEquals(Held, rowsHost.Children.OfType<LearningRowView>().First()) && Names()[0] == "Go tests");
        recorded.PageSize = LearningReader.PageSize;
        await session.SearchAsync("");
        await IdleAsync();

        // ---- The workloads of a group are searched and paged apart from the list ----
        recorded.MemberLimit = 1;
        RowOf("Edited tests").Activate();
        await IdleAsync();
        Check("a group with more workloads than a page has a search and paging among them", session.ShowsMemberSearch && inspector.MemberNames.Count == 1 && inspector.NextMembers.IsEnabled && !inspector.PreviousMembers.IsEnabled);
        Check("the workload search and its buttons have names", AutomationProperties.GetName(inspector.MemberSearch) == LearningWords.FindWorkload && AutomationProperties.GetName(inspector.NextMembers) == LearningWords.NextWorkloads && AutomationProperties.GetName(inspector.PreviousMembers) == LearningWords.PreviousWorkloads);
        Press(inspector.NextMembers);
        await IdleAsync();
        seen["members request"] = LastShow();
        Check("Next among the workloads asks for the next page of that group at the group's own size", LastShow() == $"profiles show {RowOf("Edited tests").Profile.Id} --members-query  --members-offset 1 --json" && inspector.PreviousMembers.IsEnabled && !inspector.NextMembers.IsEnabled);
        inspector.MemberSearch.Text = "zzz";
        inspector.SubmitMembers();
        await IdleAsync();
        Check("a workload search that finds nothing says so", session.Detail!.Members.Count == 0 && AllText(inspector).Contains(LearningWords.NoWorkloadMatch));
        inspector.MemberSearch.Text = new string('a', session.Detail.Rules.MaxSearchLength + 1);
        var asked = recorded.GroupReads;
        inspector.SubmitMembers();
        await IdleAsync();
        Check("a search Go would refuse is refused here with Go's sentence and never sent", recorded.GroupReads == asked && inspector.MemberError.Text == session.Detail.Rules.SearchInvalid);
        inspector.MemberSearch.Text = "";
        inspector.SubmitMembers();
        await IdleAsync();
        Check("clearing the workload search lists the group's workloads again", inspector.MemberNames.Count == 1 && !inspector.MemberError.Visible());
        recorded.MemberLimit = null;

        // ---- What a screen reader is told ----
        Check("a row's peer reports its place in the set", Said(FrameworkElementAutomationPeer.CreatePeerForElement(rowsHost.Children.OfType<LearningRowView>().First()), p => p.GetPositionInSet().ToString(CultureInfo.InvariantCulture)) == "1");
        Check("the page is back to the recorded groups at the end", Names().SequenceEqual(names));

        await ProveChangesAsync(checks, seen, recorded);
    }
}

internal static class LearningProofExtensions
{
    // A notice line that is drawn.
    public static bool Visible(this NoticeLine line) => line.Visibility == Visibility.Visible;
}
#endif
