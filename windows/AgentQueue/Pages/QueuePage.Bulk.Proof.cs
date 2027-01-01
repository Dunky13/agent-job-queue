#if TEST_HOOKS
using System.Text.Json.Nodes;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Automation.Provider;
using Microsoft.UI.Xaml.Input;
using Windows.System;

namespace AgentQueue.Pages;

internal sealed partial class QueuePage
{
    /// <summary>The selection bar's count while it shows, for the launch check's report.</summary>
    internal string SelectionText => selectionBar.Visibility == Visibility.Visible ? selectionCount.Text : "";

    /// <summary>
    /// The launch check's proof of moving several waiting jobs: picking by Space, Ctrl, Shift and the checkbox, a selection that survives a refresh and drops a job
    /// that stopped waiting, a refused and an accepted move, and where the keyboard is when the bar goes. Returns what did not hold.
    /// </summary>
    internal async Task<string[]> ProveBulkMoveAsync()
    {
        var failed = new List<string>();
        void Check(string what, bool holds)
        {
            if (!holds) failed.Add(what);
        }
        var raw = monitor.LatestRaw ?? throw new InvalidOperationException("No status to edit.");
        JsonObject Recorded() => JsonNode.Parse(raw)!.AsObject();
        var fixture = (FixtureBackend)monitor.Backend;
        await SendAsync(Recorded(), "the recorded queue");
        int[] ids = [.. waiting.Items.Select(r => r.Job.Id)];
        JobRowView Row(int at) => rows[(JobList.Waiting, ids[at])];
        object? Focused() => FocusManager.GetFocusedElement(XamlRoot);
        bool BarShown() => selectionBar.Visibility == Visibility.Visible;
        bool Picked(params int[] expected) => selection.Selected.Select(j => j.Id).SequenceEqual(expected)
            && waiting.Items.All(r => r.Picker.IsChecked == expected.Contains(r.Job.Id) && r.IsPicked == expected.Contains(r.Job.Id));
        const VirtualKeyModifiers Shift = VirtualKeyModifiers.Shift, Control = VirtualKeyModifiers.Control;

        Check("two waiting jobs have a named checkbox and no bar shows", ids.Length == 2 && !BarShown()
            && waiting.Items.All(r => r.Picker.Visibility == Visibility.Visible && AutomationProperties.GetName(r.Picker) == SelectionWords.Checkbox(r.Job.Id)));
        Check("a running row has no checkbox", running.Items.All(r => r.Picker.Visibility == Visibility.Collapsed));
        _ = Row(0).Focus(FocusState.Programmatic);
        Check("Space picks a waiting row, shows the bar and opens no detail, and the keyboard stays", Row(0).OnKey(VirtualKey.Space, Row(0)) && Picked(ids[0]) && BarShown()
            && selectionCount.Text == "1 selected" && !InspectorIsOpen && ReferenceEquals(Focused(), Row(0)));
        UpdateLayout();
        double Middle(FrameworkElement element) => element.TransformToVisual(selectionBar).TransformPoint(new Windows.Foundation.Point(0, element.ActualHeight / 2)).Y;
        Check("the count sits on the line of the button labels", Math.Abs(Middle(selectionCount) - Middle(clearSelection)) <= 1);
        Check("a picked row says so, and the pick is announced", AutomationProperties.GetFullDescription(Row(0)) == SelectionWords.Picked && Announce.Log[^1] == "1 selected");
        _ = Row(0).OnKey(VirtualKey.Space, Row(0), repeat: true);
        Check("a held Space does not flip the pick", Picked(ids[0]));
        _ = Row(1).OnKey(VirtualKey.Space, Row(1), Shift);
        Check("Shift+Space extends to the row", Picked(ids) && selectionCount.Text == "2 selected");
        Row(0).OnTapped(Row(0), Control);
        Check("Ctrl+click toggles a row without opening it", Picked(ids[1]) && !InspectorIsOpen);
        ((IToggleProvider)FrameworkElementAutomationPeer.CreatePeerForElement(Row(0).Picker).GetPattern(PatternInterface.Toggle)).Toggle();
        Check("the checkbox's Toggle picks", Picked(ids));

        var edit = Recorded();
        edit["jobs"]!.AsArray().Last(j => (string?)j!["list"] == "waiting")!["title"] = "Renamed while picked";
        await SendAsync(edit, "a refresh while jobs are picked");
        Check("the selection survives a refresh", Picked(ids) && BarShown());

        fixture.FailNextStatus = true;
        await Bounded(monitor.RefreshAsync(), "a read that fails with jobs picked");
        Check("with the queue unreachable the moves are disabled and Clear is not", !moveToTop.IsEnabled && !moveToEnd.IsEnabled && clearSelection.IsEnabled && Picked(ids));
        await Bounded(monitor.RefreshAsync(), "a read that recovers");

        UpdateLayout(); // a bar that just appeared takes the keyboard once it is laid out
        _ = clearSelection.Focus(FocusState.Programmatic);
        var started = Recorded();
        var node = started["jobs"]!.AsArray().Last(j => (string?)j!["list"] == "waiting")!;
        node["list"] = "running";
        node["state"] = "running";
        node["queuePosition"] = null;
        node["statusWord"] = "Running";
        node["tone"] = "positive";
        node["icon"] = "running";
        await SendAsync(started, "a picked job starts");
        Check("one waiting job has nowhere to move: no checkbox, no bar", !BarShown() && selection.Selected.Count == 0 && waiting.Items.All(r => r.Picker.Visibility == Visibility.Collapsed));
        Check("the keyboard goes to a job the bar was about when the bar goes", Focused() is JobRowView);
        await SendAsync(Recorded(), "the job waits again");
        Check("a job that stopped waiting left the selection", Picked() && !BarShown());

        _ = Row(0).OnKey(VirtualKey.Space, Row(0));
        UpdateLayout(); // a bar that just appeared takes the keyboard once it is laid out
        _ = clearSelection.Focus(FocusState.Programmatic);
        // Invoke posts the click; this handler runs after the page's own.
        var pressed = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void Pressed(object sender, RoutedEventArgs args) => pressed.TrySetResult();
        clearSelection.Click += Pressed;
        new ButtonAutomationPeer(clearSelection).Invoke();
        await Bounded(pressed.Task, "Clear's click");
        clearSelection.Click -= Pressed;
        Check("Clear empties the selection, says so, and the keyboard goes to the row", Picked() && !BarShown() && ReferenceEquals(Focused(), Row(0)) && Announce.Log[^1] == SelectionWords.Cleared);

        _ = Row(0).OnKey(VirtualKey.Space, Row(0));
        _ = Row(1).OnKey(VirtualKey.Space, Row(1));
        const string refusal = "The proof's refusal.";
        fixture.RefuseNextChange = refusal;
        await Bounded(MoveSelectionAsync(toFront: false), "a refused move");
        Check("a refused move shows Go's sentence and keeps the selection", notice.IsOpen && notice.Message == refusal && Picked(ids) && BarShown());
        Open(notice, false);

        UpdateLayout(); // a bar that just appeared takes the keyboard once it is laid out
        _ = moveToEnd.Focus(FocusState.Programmatic);
        var said = Announce.Log.Count;
        var sent = fixture.Changes.Count;
        await Bounded(MoveSelectionAsync(toFront: false), "the move of both jobs");
        Check("the move is one command with every id", fixture.Changes.Count == sent + 1 && fixture.Changes[^1].SequenceEqual(QueueCommand.Move(false, ids).Arguments));
        Check("its result is said once", Announce.Log.Skip(said).Count(m => m == "2 jobs moved to the end of their lanes.") == 1 && Announce.Log.Count == said + 1);
        Check("the moved jobs leave the selection and the keyboard is on a row of theirs", Picked() && !BarShown() && Focused() is JobRowView row && ids.Contains(row.Job.Id));

        // Seven waiting jobs, two past the fold: a refusal asked for far down the page, and moved jobs that fold away.
        var many = Recorded();
        var jobs = many["jobs"]!.AsArray();
        var template = jobs.Last(j => (string?)j!["list"] == "waiting")!;
        for (var extra = 1; extra <= 5; extra++)
        {
            var more = template.DeepClone();
            more["id"] = 300 + extra;
            more["title"] = $"Fixture waiting job {extra}";
            jobs.Add(more);
        }
        var all = jobs.Where(j => (string?)j!["list"] == "waiting").ToList();
        for (var at = 0; at < all.Count; at++)
        {
            all[at]!["queuePosition"] = at + 1;
            all[at]!["actions"]!["next"]!["visible"] = at > 0;
        }
        await SendAsync(many, "seven waiting jobs");
        int[] top = [waiting.Items[0].Job.Id, waiting.Items[1].Job.Id];
        _ = rows[(JobList.Waiting, top[0])].OnKey(VirtualKey.Space, rows[(JobList.Waiting, top[0])]);
        _ = rows[(JobList.Waiting, top[1])].OnKey(VirtualKey.Space, rows[(JobList.Waiting, top[1])]);

        var broughtIntoView = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void Brought(UIElement sender, BringIntoViewRequestedEventArgs args) => broughtIntoView.TrySetResult();
        notice.BringIntoViewRequested += Brought;
        fixture.RefuseNextChange = refusal;
        await Bounded(MoveSelectionAsync(toFront: false), "a refused move from far down the page");
        await Bounded(broughtIntoView.Task, "the refusal to be brought into view");
        notice.BringIntoViewRequested -= Brought;
        Open(notice, false);

        UpdateLayout(); // a bar that just appeared takes the keyboard once it is laid out
        _ = moveToEnd.Focus(FocusState.Programmatic);
        await Bounded(MoveSelectionAsync(toFront: false), "a move past the fold");
        Check("jobs moved past the fold leave the keyboard on its toggle, not in the page header", !rows.ContainsKey((JobList.Waiting, top[0])) && ReferenceEquals(Focused(), waiting.Fold));

        await SendAsync(Recorded(), "the recorded queue again");
        return [.. failed];
    }
}
#endif
