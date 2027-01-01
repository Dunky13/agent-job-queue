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
        Check("a picked row says so", AutomationProperties.GetFullDescription(Row(0)) == SelectionWords.Picked);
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
        _ = clearSelection.Focus(FocusState.Programmatic);
        // Invoke posts the click; this handler runs after the page's own.
        var pressed = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void Pressed(object sender, RoutedEventArgs args) => pressed.TrySetResult();
        clearSelection.Click += Pressed;
        new ButtonAutomationPeer(clearSelection).Invoke();
        await Bounded(pressed.Task, "Clear's click");
        clearSelection.Click -= Pressed;
        Check("Clear empties the selection and the keyboard goes to the row", Picked() && !BarShown() && ReferenceEquals(Focused(), Row(0)));

        _ = Row(0).OnKey(VirtualKey.Space, Row(0));
        _ = Row(1).OnKey(VirtualKey.Space, Row(1));
        const string refusal = "The proof's refusal.";
        fixture.RefuseNextChange = refusal;
        await Bounded(MoveSelectionAsync(toFront: false), "a refused move");
        Check("a refused move shows Go's sentence and keeps the selection", notice.IsOpen && notice.Message == refusal && Picked(ids) && BarShown());
        Open(notice, false);

        _ = moveToEnd.Focus(FocusState.Programmatic);
        var said = Announce.Log.Count;
        var sent = fixture.Changes.Count;
        await Bounded(MoveSelectionAsync(toFront: false), "the move of both jobs");
        Check("the move is one command with every id", fixture.Changes.Count == sent + 1 && fixture.Changes[^1].SequenceEqual(QueueCommand.Move(false, ids).Arguments));
        Check("its result is said once", Announce.Log.Skip(said).Count(m => m == "2 jobs moved to the end of their lanes.") == 1 && Announce.Log.Count == said + 1);
        Check("the moved jobs leave the selection and the keyboard is on a row of theirs", Picked() && !BarShown() && Focused() is JobRowView row && ids.Contains(row.Job.Id));

        await SendAsync(Recorded(), "the recorded queue again");
        return [.. failed];
    }
}
#endif
