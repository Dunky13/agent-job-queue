using AgentQueue.Core.Shell;
using AgentQueue.Status;
using AgentQueue.Tray;

namespace AgentQueue.Flyouts;

/// <summary>
/// The two flyouts the notification-area icon opens, wired to it: a left click or Enter opens the quick panel, a right click or the menu key opens the themed menu (and closes the panel
/// first, as the Mac's status item does). A gesture one of them cannot answer falls back to what the icon did before: the window for a click, the native menu for the menu.
/// </summary>
internal sealed partial class TrayFlyouts
{
    private readonly TrayIcon tray;
    private readonly QueueMonitor monitor;

    public TrayFlyouts(TrayIcon tray, QueueMonitor monitor, PanelActions actions, Action<TrayCommand> onCommand)
    {
        this.tray = tray;
        this.monitor = monitor;
        Panel = new QuickPanel(monitor, tray, actions);
        Menu = new TrayMenuHost(tray, kind => onCommand(kind switch
        {
            TrayMenuKind.Retry => TrayCommand.Retry,
            TrayMenuKind.OpenWindow => TrayCommand.OpenWindow,
            TrayMenuKind.Settings => TrayCommand.Settings,
            TrayMenuKind.Quit => TrayCommand.Quit,
            _ => throw new InvalidOperationException($"The menu offered {kind} as a command, which it is not."),
        }));
        tray.Gesture = Answer;
    }

    public QuickPanel Panel { get; }

    public TrayMenuHost Menu { get; }

    private bool Answer(TrayGesture gesture, int x, int y)
    {
        if (gesture != TrayGesture.ContextMenu) return Panel.OnGesture(gesture);
        Panel.CloseFor(PanelClosed.Menu);
        return Menu.Show(x, y);
    }
}
