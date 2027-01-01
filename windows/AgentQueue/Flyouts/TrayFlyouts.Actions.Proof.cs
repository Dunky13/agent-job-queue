#if TEST_HOOKS
using System.Text.Json.Nodes;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Shell;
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
        view = await OpenedAsync();
        Invoke(view.CountsList.Items.Cast<ListViewItem>().First(i => i.Tag is "failed"), "the failed row");
        check("the failed count closes the panel and opens the Queue page", !Panel.IsOpen && main.SelectedPageId == "queue");

        // ---- The icon's events, delivered as Explorer delivers them
        tray.Deliver(NativeMethods.NIN_KEYSELECT);
        var openedByKey = Panel.IsOpen;
        tray.Deliver(NativeMethods.NIN_KEYSELECT);
        check("Enter on the icon opens the panel, and a repeat of the same press leaves it open", openedByKey && Panel.IsOpen);
        tray.Deliver(NativeMethods.WM_LBUTTONDOWN);
        tray.Deliver(NativeMethods.NIN_SELECT);
        check("a click on the icon closes the open panel and does not open it again", !Panel.IsOpen);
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
        var cold = new QueueMonitor(new PendingBackend { Fails = true });
        var coldPanel = new QuickPanel(cold, tray, new PanelActions(() => { }, () => { }, _ => { }, () => { }, () => { }, () => { }));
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
        var answered = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void Noticed() => answered.TrySetResult();
        view.Noticed += Noticed;
        Invoke(view.ResumeButton, "Resume");
        await ProofKit.Bounded(answered.Task, "the refusal to be shown");
        view.Noticed -= Noticed;
        check("a refused Resume is a banner with Go's whole sentence, not the foot's check mark, and is said once", view.RefusalText == Refusal && view.NoticeText.Length == 0 && Announce.Log.Skip(said).Count(m => m == Refusal) == 1);
        answered = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        view.Noticed += Noticed;
        Invoke(view.ResumeButton, "Resume");
        await ProofKit.Bounded(answered.Task, "the next answer to be shown");
        view.Noticed -= Noticed;
        check("a change that goes through takes the refusal away and says Go's sentence in the foot", view.RefusalText.Length == 0 && view.NoticeText.Length > 0);

        // ---- The keyboard when what holds it goes
        _ = view.ResumeButton.Focus(FocusState.Programmatic);
        await SendAsync(original);
        check("the keyboard moves on when the button that held it goes, and stays in the panel", view.Focused is not null && FocusHandoff.IsInside(view.Focused, view));
        _ = view.Rows[^1].Focus(FocusState.Programmatic);
        var last = ((PanelRow)view.Rows[^1]).Job!.Id;
        await SendAsync(edit(root =>
        {
            var jobs = root["jobs"]!.AsArray();
            jobs.Remove(jobs.First(j => (int)j!["id"]! == last));
        }));
        check("the keyboard stays in the panel when the job that held it ended", view.Focused is not null && FocusHandoff.IsInside(view.Focused, view));

        // ---- A confirmation: one gate for each window, and it goes with the panel
        var confirm = new JsonObject { ["action"] = "Resume", ["body"] = "Waiting jobs start at once.", ["decline"] = "Keep paused", ["title"] = "Resume the queue?" };
        await SendAsync(Paused(confirm));
        var windowRoot = main.Content.XamlRoot;
        var windowDialog = new ContentDialog { XamlRoot = windowRoot, Title = "A question of the window", CloseButtonText = "Close" };
        var windowAsked = DialogGate.ShowAsync(windowDialog);
        var sent = fixture.Changes.Count;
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
        Stop();
        var before = (Panel.Opens, Menu.Opens);
        tray.Deliver(NativeMethods.NIN_SELECT);
        tray.Deliver(NativeMethods.NIN_KEYSELECT);
        tray.Deliver(NativeMethods.WM_CONTEXTMENU, at.Item1, at.Item2);
        check("once the app is quitting the icon's clicks open neither the panel nor the menu, and answer without opening the window", !Panel.IsOpen && !Menu.IsOpen && (Panel.Opens, Menu.Opens) == before);
    }
}
#endif
