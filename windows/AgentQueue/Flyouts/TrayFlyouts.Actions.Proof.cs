#if TEST_HOOKS
using System.Text.Json.Nodes;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Shell;
using AgentQueue.Core.Supervision;
using AgentQueue.Pages;
using AgentQueue.Status;
using AgentQueue.Tray;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Automation.Provider;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Flyouts;

internal sealed partial class TrayFlyouts
{
    private static void Invoke(UIElement element, string what) =>
        ((IInvokeProvider?)FrameworkElementAutomationPeer.CreatePeerForElement(element).GetPattern(PatternInterface.Invoke) ?? throw new InvalidOperationException($"{what} has no Invoke pattern to UI Automation")).Invoke();

    /// <summary>
    /// What the panel is for: every part that acts is activated through UI Automation's Invoke, and what it names is what opens. The icon's events are delivered to the window that owns the
    /// icon as Explorer delivers them (a repeat of Enter, the press and the release of a click, a double click), a refusal is a banner, a confirmation goes with its panel, and a
    /// panel that is quitting opens nothing. A real click and a real Enter on each kind of row are proved by the script from outside.
    /// </summary>
    // Waits for a state that no event announces (an activation handled by the window), yielding to the dispatcher a bounded number of times, never for a length of time.
    private static async Task UntilAsync(Func<bool> condition, string step)
    {
        for (var i = 0; i < 1000 && !condition(); i++) await Task.Yield();
        if (!condition()) throw new TimeoutException($"the proof gave up waiting for: {step}");
    }

    // Waits for the layout passes that follow a change of the window's size, until the condition holds (at most ten of them), on the element's own LayoutUpdated.
    private static async Task<bool> LaidOutAsync(FrameworkElement element, Func<bool> condition)
    {
        for (var i = 0; i < 10 && !condition(); i++)
        {
            var laid = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
            void Done(object? sender, object args) => laid.TrySetResult();
            element.LayoutUpdated += Done;
            try
            {
                await ProofKit.Bounded(laid.Task, "a layout after the window changed size");
            }
            finally
            {
                element.LayoutUpdated -= Done;
            }
        }
        return condition();
    }

    private async Task ActionsAsync(MainWindow main, Action<string, bool> check, Dictionary<string, string> seen, Func<Action<JsonObject>, JsonObject> edit, JsonObject original)
    {
        var fixture = (FixtureBackend)monitor.Backend;
        await SendAsync(edit(root => root["queue"]!["recentFailures"] = 2));
        async Task<PanelView> OpenedAsync()
        {
            if (!Panel.IsOpen) _ = Panel.Select(PanelInput.Mouse);
            await Task.Yield();
            return Panel.View!;
        }

        // ---- Each part that acts
        var view = await OpenedAsync();
        var id = view.Rows[0].Job!.Id;
        main.HideToTray();
        Invoke(view.Rows[0], "a running job's row");
        check("a running job's row closes the panel and opens that job's detail in the window", !Panel.IsOpen && main.IsShown && main.SelectedPageId == "queue" && main.OpenDetailId == id);
        view = await OpenedAsync();
        main.HideToTray();
        Invoke(view.CountsList.Items.Cast<ListViewItem>().First(i => i.Tag is "waiting"), "the waiting row");
        check("the waiting count closes the panel and opens the window", !Panel.IsOpen && main.IsShown);
        view = await OpenedAsync();
        main.HideToTray();
        Invoke(view.OpenButton, "Open Agent Queue");
        check("Open Agent Queue closes the panel and opens the window", !Panel.IsOpen && main.IsShown);
        view = await OpenedAsync();
        Invoke(view.SettingsButton, "the gear");
        check("the gear closes the panel and opens Settings", !Panel.IsOpen && main.SelectedPageId is "general");
        main.ShowPage("learning");
        view = await OpenedAsync();
        Invoke(view.NotesLink, "the notes");
        check("the notes close the panel and open System, where they are explained", !Panel.IsOpen && main.SelectedPageId == "system");
        // A window too short for the lists, so that arriving at Finished is a scroll.
        // Narrow too, with a job's detail standing where the lists are.
        var size = main.AppWindow.Size;
        main.AppWindow.Resize(new Windows.Graphics.SizeInt32(700, 520));
        main.ShowJob(id);
        check("in a narrow window a job's detail stands in the lists' place", await LaidOutAsync((FrameworkElement)main.Content, () => main.DetailIsAPage));
        view = await OpenedAsync();
        Invoke(view.CountsList.Items.Cast<ListViewItem>().First(i => i.Tag is "failed"), "the failed row");
        check("the failed count closes the panel and opens the Queue page", !Panel.IsOpen && main.SelectedPageId == "queue");
        check("and the detail goes and the lists are scrolled to Finished", await LaidOutAsync((FrameworkElement)main.Content, () => !main.DetailIsAPage && main.ListsOffset > 0 && main.FinishedAtTop));
        seen["finished"] = $"offset {main.ListsOffset:0}, at top {main.FinishedAtTop}";
        main.AppWindow.Resize(size);

        // ---- The icon's events, delivered as Explorer delivers them
        tray.Deliver(NativeMethods.NIN_KEYSELECT);
        var openedByKey = Panel.IsOpen;
        tray.Deliver(NativeMethods.NIN_KEYSELECT);
        check("Enter on the icon opens the panel, and a repeat of the same press leaves it open", openedByKey && Panel.IsOpen);
        tray.Deliver(NativeMethods.WM_LBUTTONDOWN);
        tray.Deliver(NativeMethods.NIN_SELECT);
        check("a click on the icon closes the open panel and does not open it again", !Panel.IsOpen);
        // The press is reported while the panel is open, then the activation goes to another window, then the selection comes: the click closes it and opens nothing.
        tray.Deliver(NativeMethods.NIN_SELECT);
        var mainHandle = WinRT.Interop.WindowNative.GetWindowHandle(main);
        tray.Deliver(NativeMethods.WM_LBUTTONDOWN);
        _ = NativeMethods.SetForegroundWindow(mainHandle);
        await UntilAsync(() => !Panel.IsOpen, "the panel to lose the activation");
        tray.Deliver(NativeMethods.NIN_SELECT);
        check("a press, the loss of the activation and the selection that ends them leave the panel closed", !Panel.IsOpen);
        main.HideToTray();
        tray.Deliver(NativeMethods.WM_LBUTTONDBLCLK);
        tray.Deliver(NativeMethods.NIN_SELECT);
        check("a double click on the icon opens the window, and its release opens no panel", !Panel.IsOpen && main.IsShown);

        // ---- The menu by the icon's own event, and what asks for a read
        var at = tray.Bounds() is { } icon ? ((icon.Left + icon.Right) / 2, icon.Top) : (100, 100);
        var opened = Menu.ExpectOpened();
        tray.Deliver(NativeMethods.WM_CONTEXTMENU, at.Item1, at.Item2);
        await ProofKit.Bounded(opened, "the menu to open for the icon's context-menu event");
        check("a right click on the icon opens the menu", Menu.IsOpen && !Panel.IsOpen);
        var closed = Menu.ExpectClosed();
        Menu.Hide();
        await ProofKit.Bounded(closed, "the menu to close");
        var desktop = (RecordingDesktop)monitor.Backend.Desktop;
        opened = Menu.ExpectOpened();
        tray.Deliver(NativeMethods.WM_CONTEXTMENU, at.Item1, at.Item2);
        await ProofKit.Bounded(opened, "the menu to open for Report a Problem");
        closed = Menu.ExpectClosed();
        Menu.Choose(ProblemReport.MenuTitle);
        await ProofKit.Bounded(closed, "the menu to close on its choice");
        await UntilAsync(() => desktop.Requests.Any(r => r.Kind == "issue"), "the form to be asked for");
        var form = desktop.Requests.Last(r => r.Kind == "issue").Value;
        check("Report a Problem in the menu opens this project's form with this build's version", ProblemReport.IsForm(new Uri(form)) && AppBuild.Version != "unknown"
            && form.Contains("app_version=" + Uri.EscapeDataString($"{AppBuild.Version} (build"), StringComparison.Ordinal));
        var cold = new QueueMonitor(new PendingBackend { Fails = true });
        var coldPanel = new QuickPanel(cold, tray, new PanelActions(() => { }, () => { }, _ => { }, () => { }, () => { }, () => { }, () => { }));
        _ = coldPanel.Select(PanelInput.Mouse);
        check("before the app's own first read the panel asks for none (it would only put an error beside Starting…)", cold.Error is null && !cold.HasOutcome && !cold.Started);
        coldPanel.CloseFor(PanelClosed.Escape);
        cold.Start();
        check("the same queue does refuse once it is read, so that check would have seen it", cold.Error is not null);

        // ---- A refusal is a banner, and is said once as one
        JsonObject Paused(JsonObject? confirm) => edit(root =>
        {
            var queue = root["queue"]!.AsObject();
            queue["mark"] = "paused";
            queue["statusWord"] = "Paused";
            queue["tone"] = "caution";
            queue["pausedText"] = "The queue is paused. Waiting jobs do not start.";
            var resume = new JsonObject { ["enabled"] = true, ["visible"] = true };
            if (confirm is not null) resume["confirm"] = confirm;
            queue["actions"]!["resume"] = resume;
        });
        await SendAsync(Paused(null));
        view = await OpenedAsync();
        _ = view.ResumeButton.Focus(FocusState.Programmatic);
        const string Refusal = "Go refused: another agent-heavy is resuming the queue right now, so nothing was changed by this one. Try again in a moment.";
        fixture.RefuseNextChange = Refusal;
        var said = Announce.Log.Count;
        var tallBefore = Panel.Placed.Height;
        var answered = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void Noticed() => answered.TrySetResult();
        view.Noticed += Noticed;
        Invoke(view.ResumeButton, "Resume");
        await ProofKit.Bounded(answered.Task, "the refusal to be shown");
        view.Noticed -= Noticed;
        check("a refused Resume shows Go's whole sentence, not the foot's check mark, and it is said once", view.RefusalText == Refusal && view.NoticeText.Length == 0 && Announce.Log.Skip(said).Count(m => m == Refusal) == 1);
        check("the panel grows for the refusal, and the whole sentence is inside what it shows", await LaidOutAsync(view, () => view.RefusalInsideViewport) && Panel.Placed.Height >= tallBefore);
        answered = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        view.Noticed += Noticed;
        Invoke(view.ResumeButton, "Resume");
        await ProofKit.Bounded(answered.Task, "the next answer to be shown");
        view.Noticed -= Noticed;
        check("a change that goes through takes the refusal away and says Go's sentence in the foot", view.RefusalText.Length == 0 && view.NoticeText.Length > 0);

        // ---- The keyboard when what holds it goes: each case names the control that must have it afterwards
        _ = view.ResumeButton.Focus(FocusState.Programmatic);
        await SendAsync(original);
        check("Resume, which held the keyboard, went: Open Agent Queue has it", ReferenceEquals(view.Focused, view.OpenButton));
        JsonObject Running(params int[] ids) => edit(root =>
        {
            var jobs = root["jobs"]!.AsArray();
            var template = jobs.First(j => (string?)j!["list"] == "running")!;
            foreach (var extra in ids.Where(i => jobs.All(j => (int)j!["id"]! != i)))
            {
                var copy = JsonNode.Parse(template.ToJsonString())!.AsObject();
                copy["id"] = extra;
                jobs.Add(copy);
            }
            foreach (var gone in jobs.Where(j => (string?)j!["list"] == "running" && !ids.Contains((int)j!["id"]!)).ToList()) jobs.Remove(gone);
        });
        await SendAsync(Running(1, 4, 900));
        var held = view.Rows.First(r => r.Job!.Id == 4);
        _ = held.Focus(FocusState.Programmatic);
        await SendAsync(Running(1, 4));
        check("another job ended: the row that held the keyboard still holds it (the same row)", ReferenceEquals(view.Focused, held) && view.Rows.Contains(held));
        await SendAsync(Running(1, 4, 900));
        _ = view.Rows.First(r => r.Job!.Id == 1).Focus(FocusState.Programmatic);
        await SendAsync(Running(4, 900));
        check("the job that held the keyboard ended: the row that took its place has it", view.Focused is PanelRow { Job.Id: 4 });
        await SendAsync(original);
        _ = view.CountsList.Items.Cast<ListViewItem>().First(i => i.Tag is "waiting").Focus(FocusState.Programmatic);
        await SendAsync(edit(root => root["queue"]!["recentFailures"] = 2));
        check("the failed count appeared while the waiting count held the keyboard: the waiting count still has it", view.Focused is ListViewItem { Tag: "waiting" } && view.CountTexts.Count == 2);

        // ---- A confirmation: one gate for each window, and it goes with the panel
        var confirm = new JsonObject { ["action"] = "Resume", ["body"] = "Waiting jobs start at once.", ["decline"] = "Keep paused", ["title"] = "Resume the queue?" };
        await SendAsync(Paused(confirm));
        var windowRoot = main.Content.XamlRoot;
        var windowDialog = new ContentDialog { XamlRoot = windowRoot, Title = "A question of the window", CloseButtonText = "Close" };
        var windowAsked = DialogGate.ShowAsync(windowDialog);
        var sent = fixture.Changes.Count;
        Invoke(view.ResumeButton, "Resume");
        Invoke(view.ResumeButton, "Resume");
        check("the panel's question opens although the window has one open: each root has its own gate", view.Asking && DialogGate.IsOpen(view.XamlRoot) && DialogGate.IsOpen(windowRoot));
        var ended = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void Ended() => ended.TrySetResult();
        view.DialogEnded += Ended;
        Panel.CloseFor(PanelClosed.Escape);
        await ProofKit.Bounded(ended.Task, "the panel's question to end with the panel");
        view.DialogEnded -= Ended;
        check("the question goes with the panel, frees the panel's root, asks nothing of Go, and leaves the window's own open", !view.Asking && !DialogGate.IsOpen(view.XamlRoot) && DialogGate.IsOpen(windowRoot) && fixture.Changes.Count == sent);
        windowDialog.Hide();
        await ProofKit.Bounded(windowAsked, "the window's question to close");
        check("the window's gate is free again", !DialogGate.IsOpen(windowRoot));
        await SendAsync(original);

        // ---- Quitting: the icon opens nothing
        main.HideToTray();
        Stop();
        var before = (Panel.Opens, Menu.Opens);
        tray.Deliver(NativeMethods.NIN_SELECT);
        tray.Deliver(NativeMethods.NIN_KEYSELECT);
        tray.Deliver(NativeMethods.WM_CONTEXTMENU, at.Item1, at.Item2);
        check("once the app is quitting the icon's clicks open neither the panel nor the menu, and answer without opening the window", !Panel.IsOpen && !Menu.IsOpen && !main.IsShown && (Panel.Opens, Menu.Opens) == before);
        await QuitWaitingAsync(main, check, at);
        // The window was hidden for that check; the launch check captures it next.
        main.Reveal();
    }

    // A quit that waits for the helpers, after Stop: the icon opens the panel and the menu again, and nothing but Stop waiting acts.
    private async Task QuitWaitingAsync(MainWindow main, Action<string, bool> check, (int X, int Y) at)
    {
        var finishing = PanelStartup.From(Startup.Ready, "", canStopWaiting: true);
        tray.SetStartup(finishing);
        main.HideToTray();
        tray.Deliver(NativeMethods.NIN_SELECT);
        check("while a quit waits for the helpers a click on the icon opens the panel", Panel.IsOpen);
        Panel.CloseFor(PanelClosed.Escape);
        var opened = Menu.ExpectOpened();
        tray.Deliver(NativeMethods.WM_CONTEXTMENU, at.X, at.Y);
        await ProofKit.Bounded(opened, "the menu to open while the quit waits");
        check("and a right click opens the menu with Stop waiting", Menu.IsOpen && Menu.Rows.Any(r => r.StartsWith(PanelStartup.StopWaiting, StringComparison.Ordinal)));
        var closed = Menu.ExpectClosed();
        Menu.Hide();
        await ProofKit.Bounded(closed, "the menu to close");

        // A panel of its own, with actions that count, stopped as the quit stops it.
        int acted = 0, retried = 0;
        var pressed = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var counted = new QuickPanel(monitor, tray, new PanelActions(() => acted++, () => acted++, _ => acted++, () => acted++, () => acted++, () => retried++, () => pressed.TrySetResult()));
        counted.Stop();
        async Task<PanelView> QuittingPanelAsync()
        {
            if (!counted.IsOpen) _ = counted.Select(PanelInput.Mouse);
            await Task.Yield();
            return counted.View!;
        }
        var view = await QuittingPanelAsync();
        Invoke(view.OpenButton, "Open Agent Queue");
        await UntilAsync(() => !counted.IsOpen, "the panel to close on Open Agent Queue");
        view = await QuittingPanelAsync();
        Invoke(view.SettingsButton, "the gear");
        await UntilAsync(() => !counted.IsOpen, "the panel to close on the gear");
        _ = counted.OnGesture(TrayGesture.DoubleClick);
        check("during the quit Open, Settings and a double click do nothing", acted == 0 && !main.IsShown);
        view = await QuittingPanelAsync();
        check("the panel's startup button is Stop waiting", view.StartupAction == PanelStartup.StopWaiting);
        Invoke(view.StartupButton, "Stop waiting");
        await ProofKit.Bounded(pressed.Task, "the panel's Stop waiting");
        check("the panel's Stop waiting runs Stop waiting, not Retry", retried == 0);
        counted.CloseWindow();

        var stopped = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        main.ShowStartup(finishing, () => { retried++; return Task.CompletedTask; }, () => { stopped.TrySetResult(); return Task.CompletedTask; });
        main.Reveal();
        Invoke(main.StartupButton, "the window's Stop waiting");
        await ProofKit.Bounded(stopped.Task, "the window's Stop waiting");
        check("the window's Stop waiting runs Stop waiting, not Retry", retried == 0);

        tray.SetStartup(new PanelStartup("", CanRetry: false));
        main.ShowStartup(tray.Startup, () => Task.CompletedTask, () => Task.CompletedTask);
        main.HideToTray();
        var before = (Panel.Opens, Menu.Opens);
        tray.Deliver(NativeMethods.NIN_SELECT);
        tray.Deliver(NativeMethods.WM_CONTEXTMENU, at.X, at.Y);
        check("once the wait is over the icon is silent again", (Panel.Opens, Menu.Opens) == before && !Panel.IsOpen && !Menu.IsOpen);
    }
}
#endif
