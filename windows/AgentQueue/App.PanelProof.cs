#if TEST_HOOKS
using System.Text.Json;
using AgentQueue.Core.Shell;
using AgentQueue.Flyouts;
using Microsoft.UI.Dispatching;

namespace AgentQueue;

// The launch check's side of the quick panel and the icon menu (see TrayFlyouts.Proof.cs): the proof in the process, and the flyouts opened for the captures.
public partial class App
{
    private bool openedDuringWait;

    // The slow-helpers quit cases: once the startup line offers Stop waiting, the icon is clicked as Explorer reports it. Low priority puts the click behind the
    // quit's own next step, which closes the flyouts. An app that stops following the helpers once it quits never gets here, and the case finds no panel.
    private void OpenPanelDuringTheWait()
    {
        if (openedDuringWait || !options.SlowHelpers) return;
        openedDuringWait = true;
        _ = Microsoft.UI.Dispatching.DispatcherQueue.GetForCurrentThread().TryEnqueue(Microsoft.UI.Dispatching.DispatcherQueuePriority.Low,
            () => tray!.Deliver(Tray.NativeMethods.NIN_SELECT));
    }

    private object? panelProof;
    private bool panelStarted;

    private Task<Pages.PageProof>? ProvePanelAsync() => flyouts is not null && window is not null ? flyouts.ProveAsync(window) : null;

    // The flyouts appear without Windows' fade for the captures, and what they do is written beside the report for the script to wait on.
    private void StartPanelHooks()
    {
        if (options.SmokeReport is { } report) PanelJournal.Open(report + ".panel");
        flyouts?.Panel.AppearWithoutTransitions();
        flyouts?.Menu.AppearWithoutTransitions();
    }

    // After the report: a capture asks for the panel as a click on the icon opens it, or for the menu as a right click does (the menu is modal no longer, so the
    // report is already written). What stands on screen is described in <report>.flyout once it is drawn, which is what the script waits on.
    private void OpenFlyoutsForCapture(DispatcherQueue queue)
    {
        if (flyouts is null || tray is null || options.SmokeReport is not { } report) return;
        if (options.OpenPanel)
        {
            flyouts.Panel.Select(PanelInput.Mouse);
            // Low priority: after the first layout, so what the script sees is what is drawn.
            _ = queue.TryEnqueue(DispatcherQueuePriority.Low, () => Describe("panel"));
        }
        // Both together: the panel opens, then the menu, which closes it, as a person's Enter and menu key on the icon do.
        if (options.OpenTrayMenu)
        {
            var opened = flyouts.Menu.ExpectOpened();
            tray.ShowMenuAtIcon();
            Fault.Run(async () =>
            {
                await opened;
                Describe("menu");
            });
        }

        void Describe(string kind) => File.WriteAllText(report + ".flyout", JsonSerializer.Serialize(new Dictionary<string, object?>
        {
            ["kind"] = kind,
            ["open"] = kind == "panel" ? flyouts.Panel.IsOpen : flyouts.Menu.IsOpen,
            ["frame"] = flyouts.Panel.AppFrame is { IsVisible: true } frame ? new { frame.Position.X, frame.Position.Y, frame.Size.Width, frame.Size.Height } : null,
            ["rows"] = kind == "panel" ? flyouts.Panel.View?.Rows.Select(r => r.TitleText) : flyouts.Menu.Rows,
            ["scrolls"] = flyouts.Panel.Placed.Scrolls,
            ["scrollable"] = flyouts.Panel.View?.ScrollableHeight,
            ["extent"] = flyouts.Panel.View?.ExtentHeight,
            ["startup"] = flyouts.Panel.View?.StartupText,
            ["startupAction"] = flyouts.Panel.View?.StartupAction,
            ["previous"] = flyouts.Panel.Previous.ToInt64(),
            ["dwm"] = flyouts.Panel.Handle == IntPtr.Zero ? null : FlyoutWindow.Frames.GetValueOrDefault(flyouts.Panel.Handle),
            ["panelHandle"] = flyouts.Panel.Handle.ToInt64(),
            ["menuHandle"] = flyouts.Menu.Handle.ToInt64(),
        }));
    }
}
#endif
