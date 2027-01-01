#if TEST_HOOKS
using System.Globalization;
using System.Text.Json.Nodes;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Core.Supervision;
using AgentQueue.Pages;
using AgentQueue.Status;
using AgentQueue.Tray;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Automation.Provider;
using Microsoft.UI.Xaml.Controls;
using WinRT.Interop;

namespace AgentQueue.Flyouts;

internal sealed partial class TrayFlyouts
{
    /// <summary>
    /// The launch check's proof of the quick panel and the icon menu, in the process, through the controls and their UI Automation providers: a hidden panel does no work, a click
    /// opens it as a flyout window that is not in the taskbar or Alt+Tab, at the frame the placement maths gives, inside the work area and at the monitor's scale; it
    /// shows what Go says, in place while the queue changes under it, with five jobs and the rest counted; the keyboard starts in its list and Tab walks it in order; the
    /// status is said once; a paused queue offers Resume through Go's command; the menu has the items, order, words, keys and enabled states of today's, opens at the icon,
    /// closes when asked and when another window takes the activation. Escape and real clicks are proved by the script, from outside.
    /// </summary>
    internal async Task<PageProof> ProveAsync(MainWindow main)
    {
        var checks = new Dictionary<string, bool>();
        var seen = new Dictionary<string, string>();
        string? error = null;
        try
        {
            await StepsAsync(main, (name, ok) => checks[name] = ok, seen);
        }
        catch (Exception failure)
        {
            error = failure.ToString();
        }
        return new PageProof(checks, seen, error);
    }

    private async Task StepsAsync(MainWindow main, Action<string, bool> check, Dictionary<string, string> seen)
    {
        var culture = CultureInfo.CurrentCulture;
        var original = JsonNode.Parse(monitor.LatestRaw ?? throw new InvalidOperationException("No status to edit."))!.AsObject();
        var fixture = (FixtureBackend)monitor.Backend;
        JsonObject Edit(Action<JsonObject> change)
        {
            var copy = JsonNode.Parse(original.ToJsonString())!.AsObject();
            change(copy);
            return copy;
        }

        // ---- Hidden: nothing runs
        check("the panel is hidden and listens to nothing: no listener, no timer, the monitor not asked for faster reads", !Panel.IsOpen && !Panel.Listening && !Panel.ElapsedRunning && !monitor.PanelVisible);
        var drawn = Panel.Renders;
        await SendAsync(Edit(root => root["jobs"]![0]!["title"] = "Changed while the panel was hidden"));
        check("a status that changes while the panel is hidden costs it nothing", Panel.Renders == drawn && !Panel.Listening && !Panel.ElapsedRunning && Panel.Ticks == 0);
        await SendAsync(original);

        // ---- Opening, as a click on the icon
        var said = Announce.Log.Count;
        check("a click on the icon opens the panel", Panel.Select(PanelInput.Mouse));
        var view = Panel.View ?? throw new InvalidOperationException("The panel has no view after opening.");
        var frame = Panel.AppFrame!;
        check("open, it listens to the monitor, ticks the elapsed times and the monitor knows it is on screen", Panel.IsOpen && Panel.Listening && Panel.ElapsedRunning && monitor.PanelVisible);
        check("its window is a tool window and is out of the switchers: no taskbar button and no Alt+Tab entry", PanelNative.IsToolWindow(Panel.Handle) && !frame.IsShownInSwitchers);
        check("its window is on screen", frame.IsVisible);
        var placed = Panel.Placed;
        var (screen, work, scale) = PanelNative.MonitorNear(placed.X + (placed.Width / 2), placed.Y + (placed.Height / 2));
        seen["frame"] = $"window {frame.Position.X},{frame.Position.Y} {frame.Size.Width}x{frame.Size.Height}; placement {placed}; work {work}; scale {scale}";
        check("the window is where the placement maths put it, in pixels", (frame.Position.X, frame.Position.Y, frame.Size.Width, frame.Size.Height) == (placed.X, placed.Y, placed.Width, placed.Height));
        check("it is inside the work area of its monitor", frame.Position.X >= work.Left && frame.Position.Y >= work.Top && frame.Position.X + frame.Size.Width <= work.Right && frame.Position.Y + frame.Size.Height <= work.Bottom);
        check("it is the panel's width at the monitor's scale", frame.Size.Width == Math.Min((int)Math.Round(PanelPlacement.WidthDip * scale), work.Width - ((int)Math.Round(PanelPlacement.MarginDip * scale) * 2)));
        check("the window's own scale is its monitor's", NativeMethods.GetDpiForWindow(Panel.Handle) == (uint)Math.Round(96 * scale));

        // ---- What it says
        var model = PanelModel.From(monitor.Latest, monitor.Error);
        check("it lists the running jobs Go lists, each named as the Queue page names them", view.Rows.Select(r => r.Job!.Id).SequenceEqual(model.Running.Select(j => j.Id)) && view.Rows.All(r => AutomationProperties.GetName(r) == JobLine.AccessibleName(r.Job!, Clock.Now(), culture)));
        check("each row is a list item with its place in the set", view.Rows.Select((r, i) => AutomationProperties.GetPositionInSet(r) == i + 1 && AutomationProperties.GetSizeOfSet(r) == view.Rows.Count).All(ok => ok));
        check("the status pill says Go's word (none for a running queue) and Go's count line", view.StatusWordText == (model.ShowsStatusWord ? model.StatusWord : "") && view.ActiveText == (model.ActiveText ?? ""));
        check("the counts are the Mac's words", view.CountTexts.SequenceEqual([.. new[] { model.Waiting > 0 ? PanelWords.JobsWaiting(model.Waiting) : null, model.RecentFailures > 0 ? PanelWords.FailedRecently(model.RecentFailures) : null }.OfType<string>()]));
        check("the gear is named Settings and Open Agent Queue is named for what it does", AutomationProperties.GetName(view.SettingsButton) == PanelWords.Settings && AutomationProperties.GetName(view.OpenButton) == CommandWords.OpenWindow);
        var announced = Announce.Log.Skip(said).ToList();
        check("the status was said once on opening, as the icon's own name says it", announced.Count == 1 && announced[0] == model.Announcement);
        seen["announced"] = string.Join(" | ", announced);

        // ---- The keyboard
        // The keyboard is given once the window is active and laid out, which is after Show returns: wait for the wish to end, bounded, and look.
        await ProofKit.Bounded(Panel.FocusSettled, "the keyboard wish of the panel (" + Panel.FocusWishState + ")");
        seen["keyboard"] = $"{ProofKit.Describe(view.Focused)}; wish {Panel.FocusWishState}";
        check("the keyboard starts on the first running job", view.Rows.Count > 0 && ReferenceEquals(view.Focused, view.Rows[0]));
        check("nothing scrolls when everything fits: the window gives the content what it needs, whatever its own border takes", Panel.Placed.Scrolls || view.ExtentHeight >= 400 || view.ScrollableHeight < 0.5);
        seen["scroll"] = $"body {view.ExtentHeight:0.#} tall, can scroll {view.ScrollableHeight:0.#}, placed {Panel.Placed}";
        // The walk wraps round from the last stop to the first: one lap is the order.
        var lap = ProofKit.TabOrder(view, view.SettingsButton);
        var wrapped = lap.IndexOf(lap[0], 1);
        var order = wrapped > 0 ? lap.Take(wrapped).ToList() : lap;
        var expected = new List<string> { "button " + PanelWords.Settings };
        if (model.Notes.Count > 0) expected.Add("link " + string.Join(" · ", model.Notes.Select(n => n.Text)));
        expected.Add(nameof(PanelRow));
        if (view.CountTexts.Count > 0) expected.Add(nameof(ListViewItem));
        expected.Add("button " + CommandWords.OpenWindow);
        seen["tab order"] = string.Join(" > ", order);
        check("Tab goes from the gear through the notes, the jobs and the counts to Open Agent Queue, in the order they are drawn", order.SequenceEqual(expected));
        _ = view.FocusFirst(FocusState.Programmatic);

        // ---- Changing under it
        var rows = view.Rows;
        await SendAsync(Edit(root => root["jobs"]![0]!["title"] = "Renamed while the panel was open"));
        check("a change to a running job is drawn in place: the same rows, the same keyboard, the new title", view.Rows.SequenceEqual(rows) && ReferenceEquals(view.Focused, rows[0]) && rows.Any(r => r.TitleText == "Renamed while the panel was open"));
        var many = Edit(root =>
        {
            var jobs = root["jobs"]!.AsArray();
            var running = jobs.First(j => (string?)j!["list"] == "running")!;
            for (var id = 900; id < 906; id++)
            {
                var copy = JsonNode.Parse(running.ToJsonString())!.AsObject();
                copy["id"] = id;
                jobs.Add(copy);
            }
        });
        var anchored = Panel.Placed;
        await SendAsync(many);
        var moved = Panel.Placed;
        check("the panel keeps its place while its content changes: the side at the icon stays where it was", anchored.Edge == moved.Edge && moved.Height >= anchored.Height && anchored.Edge switch
        {
            PanelEdge.Bottom => anchored.Y + anchored.Height == moved.Y + moved.Height && anchored.X == moved.X,
            PanelEdge.Top => anchored.Y == moved.Y && anchored.X == moved.X,
            PanelEdge.Left => anchored.X == moved.X && anchored.Y == moved.Y,
            _ => anchored.X + anchored.Width == moved.X + moved.Width && anchored.Y == moved.Y,
        });
        var runningCount = monitor.Latest!.Jobs.Count(j => j.List == JobList.Running);
        check("five running jobs are listed and the rest are counted", view.Rows.Count == PanelWords.RunningLimit && view.MoreText == PanelWords.MoreRunning(runningCount - PanelWords.RunningLimit));
        await SendAsync(original);
        check("the list is back to what it was", view.Rows.Count == model.Running.Count && view.MoreText.Length == 0);

        // ---- The icon follows the truth, by the Mac's rule
        var fixtureQueue = (FixtureBackend)monitor.Backend;
        await SendAsync(Edit(root => root["scheduler"]!["notes"] = new JsonArray()));
        var calm = PanelModel.From(monitor.Latest, null);
        check("with no pressure note the icon is the queue's mark and its tip says the Mac's label", string.Equals(tray.Shown.Mark, monitor.Latest!.Queue.Mark.ToString(), StringComparison.OrdinalIgnoreCase) && tray.Shown.Tip == calm.Announcement);
        await SendAsync(Edit(root => root["scheduler"]!["notes"] = JsonNode.Parse("""[{"detail":"The swap brake holds new jobs.","text":"Swap brake"}]""")));
        check("under the swap brake the icon is attention and its tip names it", tray.Shown.Mark == "attention" && tray.Shown.Tip.EndsWith(", swap brake", StringComparison.Ordinal));
        await SendAsync(Edit(root => root["scheduler"]!["notes"] = new JsonArray()));
        fixtureQueue.FailNextStatus = true;
        await monitor.RefreshAsync();
        check("after a good read, a queue that cannot be reached turns the icon to attention and its tip says so", tray.Shown.Mark == "attention" && tray.Shown.Tip.EndsWith(", queue unavailable", StringComparison.Ordinal));
        await monitor.RefreshAsync();
        await SendAsync(original);

        // ---- Paused: Resume goes through Go's command
        await SendAsync(Edit(root =>
        {
            var queue = root["queue"]!.AsObject();
            queue["mark"] = "paused";
            queue["statusWord"] = "Paused";
            queue["tone"] = "caution";
            queue["pausedText"] = "The queue is paused. Waiting jobs do not start.";
            queue["actions"]!["resume"] = new JsonObject { ["enabled"] = true, ["visible"] = true };
        }));
        check("a paused queue shows its word and its banner with Resume, named", view.StatusWordText == "Paused" && view.PausedShown && view.ResumeButton.Visibility == Visibility.Visible && AutomationProperties.GetName(view.ResumeButton) == "Resume queue");
        var noticed = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void OnNotice() => noticed.TrySetResult();
        view.Noticed += OnNotice;
        var sent = fixture.Changes.Count;
        ((IInvokeProvider)FrameworkElementAutomationPeer.CreatePeerForElement(view.ResumeButton).GetPattern(PatternInterface.Invoke)).Invoke();
        await ProofKit.Bounded(noticed.Task, "Resume's answer in the panel's foot");
        view.Noticed -= OnNotice;
        check("Resume sent Go's command once and the foot shows Go's sentence", fixture.Changes.Count == sent + 1 && fixture.Changes[^1].SequenceEqual(QueueCommand.Resume.Arguments) && view.NoticeText.Length > 0);
        await SendAsync(original);

        // ---- The helpers' startup, as the icon's menu shows it
        tray.SetStartup(new PanelStartup("Starting…", CanRetry: false));
        check("while the helpers start the panel shows the menu's startup line without Retry", view.StartupText == "Starting…" && !view.RetryShown);
        tray.SetStartup(new PanelStartup("The helpers on disk are build 8 but this app is build 7.", CanRetry: true));
        check("after a failed start it shows the failure and Retry", view.StartupText.StartsWith("The helpers on disk", StringComparison.Ordinal) && view.RetryShown);
        // A setup requirement is in the same line the icon's menu shows (the startup line carries it), so the panel shows it with no code of its own.
        var requirement = SetupWords.TrayAttention("A program holds the installation.");
        tray.SetStartup(new PanelStartup(requirement, CanRetry: false));
        check("a setup requirement shows in the panel as it shows in the icon's menu", view.StartupText == requirement && TrayMenuItems.For(tray.Startup)[0].Text == requirement);
        tray.SetStartup(PanelStartup.From(Startup.Ready, "", canStopWaiting: true));
        check("while a quit waits for the helpers the panel offers Stop waiting on the startup line", view.StartupText == PanelStartup.Finishing && view.StartupAction == PanelStartup.StopWaiting);
        tray.SetStartup(new PanelStartup("", CanRetry: false));
        check("when the helpers are ready it shows nothing of it", view.StartupText.Length == 0);

        // ---- Closing, and nothing left running
        // The keyboard is left on Open Agent Queue, which a window shown again may remember: the next opening still starts on the first job.
        _ = view.OpenButton.Focus(FocusState.Programmatic);
        Panel.CloseFor(PanelClosed.Escape);
        check("closed, the panel is hidden and listens to nothing again", !Panel.IsOpen && !Panel.Listening && !Panel.ElapsedRunning && !monitor.PanelVisible && !Panel.AppFrame!.IsVisible);
        var drawnAtClose = Panel.Renders;
        await SendAsync(Edit(root => root["jobs"]![0]!["title"] = "Changed after the panel closed"));
        check("a status after it closed is not drawn into it", Panel.Renders == drawnAtClose);
        await SendAsync(original);
        _ = Panel.Select(PanelInput.Mouse);
        var openedAgain = Panel.IsOpen;
        await ProofKit.Bounded(Panel.FocusSettled, "the keyboard wish of the second opening");
        check("a second opening starts on the first job again, whatever the window remembers", view.Rows.Count > 0 && ReferenceEquals(view.Focused, view.Rows[0]));
        _ = Panel.Select(PanelInput.Mouse);
        check("a second click opens it and a third closes it, as a toggle", openedAgain && !Panel.IsOpen);

        // ---- The menu
        var items = TrayMenuItems.For(new PanelStartup("", false));
        var rowsOf = (IReadOnlyList<TrayMenuItem> list) => list.Select(i => i.Kind == TrayMenuKind.Separator ? "-" : $"{i.Text}|{i.Shortcut}|{(i.Enabled ? "enabled" : "disabled")}").ToList();
        var opened = Menu.ExpectOpened();
        var at = tray.Bounds() is { } icon ? ((icon.Left + icon.Right) / 2, icon.Top) : (100, 100);
        check("the menu opens at the icon", Menu.Show(at.Item1, at.Item2));
        await ProofKit.Bounded(opened, "the menu to open");
        seen["menu"] = string.Join(" / ", Menu.Rows);
        check("the menu has today's items, order, words, keys and enabled states, with the quit explanation as a disabled note", Menu.IsOpen && Menu.Rows.SequenceEqual(rowsOf(items)));
        var closed = Menu.ExpectClosed();
        Menu.Hide();
        await ProofKit.Bounded(closed, "the menu to close");
        check("it closes when asked", !Menu.IsOpen);
        tray.SetStartup(new PanelStartup("Starting…", CanRetry: false));
        opened = Menu.ExpectOpened();
        _ = Menu.Show(at.Item1, at.Item2);
        await ProofKit.Bounded(opened, "the menu to open with the startup line");
        check("while the helpers start the menu has their line above the items, disabled", Menu.Rows.SequenceEqual(rowsOf(TrayMenuItems.For(new PanelStartup("Starting…", false)))) && Menu.Rows[0] == "Starting…||disabled");
        closed = Menu.ExpectClosed();
        Menu.Hide();
        await ProofKit.Bounded(closed, "the menu to close");
        var finishing = PanelStartup.From(Startup.Ready, "", canStopWaiting: true);
        tray.SetStartup(finishing);
        opened = Menu.ExpectOpened();
        _ = Menu.Show(at.Item1, at.Item2);
        await ProofKit.Bounded(opened, "the menu to open with Stop waiting");
        check("while a quit waits for the helpers the menu offers Stop waiting and the quit note, and nothing that would do nothing", Menu.Rows.SequenceEqual(rowsOf(TrayMenuItems.For(finishing))) && Menu.Rows[1] == "Stop waiting||enabled" && Menu.Rows.Count == 4);
        closed = Menu.ExpectClosed();
        Menu.Hide();
        await ProofKit.Bounded(closed, "the menu to close");
        tray.SetStartup(new PanelStartup("", CanRetry: false));

        // Another window taking the activation closes it, as it closes a native menu.
        opened = Menu.ExpectOpened();
        _ = Menu.Show(at.Item1, at.Item2);
        await ProofKit.Bounded(opened, "the menu to open before another window takes the activation");
        closed = Menu.ExpectClosed();
        _ = NativeMethods.SetForegroundWindow(WindowNative.GetWindowHandle(main));
        await ProofKit.Bounded(closed, "the menu to close when another window took the activation");
        check("another window taking the activation closes it", !Menu.IsOpen && Menu.LastLostActivation);
        await ActionsAsync(main, check, seen, Edit, original);
        check("nothing is left on screen", !Panel.IsOpen && !Menu.IsOpen);
    }

    // A change as the daemon makes it: the recorded queue is replaced and the monitor announces it; a queue that already shows this content has nothing to announce.
    private async Task SendAsync(JsonObject status)
    {
        var fixture = (FixtureBackend)monitor.Backend;
        var json = status.ToJsonString();
        if (monitor.LatestRaw is { } current && SnapshotParser.Fingerprint(current) == SnapshotParser.Fingerprint(json)) return;
        var announced = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void Done() => announced.TrySetResult();
        monitor.Changed += Done;
        try
        {
            fixture.Replace(json);
            _ = monitor.RefreshAsync();
            await ProofKit.Bounded(announced.Task, "the monitor to announce a change");
        }
        finally
        {
            monitor.Changed -= Done;
        }
        await Task.Yield();
    }
}
#endif
