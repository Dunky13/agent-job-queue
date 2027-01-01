using AgentQueue.Core.Shell;
using AgentQueue.Status;
using AgentQueue.Tray;

namespace AgentQueue.Flyouts;

/// <summary>
/// The two flyouts the notification-area icon opens, wired to it: a left click or Enter opens the quick panel, a right click or the menu key opens the themed menu (and closes the panel
/// first, as the Mac's status item does), a double click opens the window. A gesture one of them cannot answer falls back to what the icon did before: the window for a click, the native
/// menu for the menu. Once the app is quitting the icon answers every gesture and does nothing (the Mac's tear-down), except while the quit waits for the helpers: then
/// the panel and the menu open for Stop waiting alone.
/// </summary>
internal sealed partial class TrayFlyouts
{
    private readonly TrayIcon tray;
    private readonly QueueMonitor monitor;
    private bool stopped;

    public TrayFlyouts(TrayIcon tray, QueueMonitor monitor, PanelActions actions, Action<TrayCommand> onCommand)
    {
        this.tray = tray;
        this.monitor = monitor;
        Panel = new QuickPanel(monitor, tray, actions);
        Menu = new TrayMenuHost(tray, kind => onCommand(kind switch
        {
            TrayMenuKind.Retry => TrayCommand.Retry,
            TrayMenuKind.StopWaiting => TrayCommand.StopWaiting,
            TrayMenuKind.OpenWindow => TrayCommand.OpenWindow,
            TrayMenuKind.Settings => TrayCommand.Settings,
            TrayMenuKind.Report => TrayCommand.Report,
            TrayMenuKind.Quit => TrayCommand.Quit,
            _ => throw new InvalidOperationException($"The menu offered {kind} as a command, which it is not."),
        }));
        tray.Gesture = Answer;
    }

    public QuickPanel Panel { get; }

    public TrayMenuHost Menu { get; }

    /// <summary>Closes both flyouts and ends their answers to the icon: the app is quitting.</summary>
    public void Stop()
    {
        stopped = true;
        Panel.Stop();
        Menu.Hide();
    }

    /// <summary>Closes the two flyout windows for good, as the app quits: a hidden window the app still owns would keep the process alive.</summary>
    public void CloseWindows()
    {
        Panel.CloseWindow();
        Menu.CloseWindow();
    }

    /// <summary>Closes the panel, which a page that takes the window (the setup page) does not want open over it.</summary>
    public void Quiet() => Panel.CloseFor(PanelClosed.MainWindow);

    private bool Answer(TrayGesture gesture, int x, int y)
    {
        // A quit that waits for the helpers still answers: Stop waiting is in the panel and the menu.
        if (stopped && !tray.Startup.CanStopWaiting) return true;
        if (gesture != TrayGesture.ContextMenu) return Panel.OnGesture(gesture);
        Panel.CloseFor(PanelClosed.Menu);
        return Menu.Show(x, y);
    }
}
