using Microsoft.UI.Windowing;
using Microsoft.UI.Xaml;
using WinRT.Interop;

namespace AgentQueue.Flyouts;

/// <summary>
/// A window that behaves as a flyout does: no title bar or frame, no taskbar button and no Alt+Tab entry (it is a tool window from the moment it exists,
/// so it never flashes in either), round corners on Windows 11. The quick panel and the themed icon menu are both hosted in one.
/// </summary>
internal static class FlyoutWindow
{
    /// <summary>What Windows answered when each flyout window was given the system's frame (corner, border, shadow).</summary>
    public static Dictionary<IntPtr, string> Frames { get; } = [];

    public static bool Extend { get; private set; } = true;

    public static (Window Window, IntPtr Handle) Create(string title, bool withoutTransitions = false, bool systemFrame = true)
    {
        var extend = true;
        var window = new Window { Title = title };
        var handle = WindowNative.GetWindowHandle(window);
        var presenter = OverlappedPresenter.CreateForContextMenu();
#if TEST_HOOKS
        // EXPERIMENT (removed once a frame is chosen): AQ_PANEL_FRAME a = as it is, b = no presenter border, c = no extended frame, d = both.
        var variant = Environment.GetEnvironmentVariable("AQ_PANEL_FRAME") ?? "a";
        if (variant is "b" or "d") presenter.SetBorderAndTitleBar(false, false);
        extend = variant is not ("c" or "d");
#endif
        window.AppWindow.SetPresenter(presenter);
        window.AppWindow.IsShownInSwitchers = false;
        PanelNative.MakeToolWindow(handle);
        // The panel is drawn as a Windows 11 flyout; the menu's one-pixel host is nothing to draw a corner, a border or a shadow on.
        if (systemFrame) Frames[handle] = PanelNative.SystemFlyoutFrame(handle, extend);
        if (withoutTransitions) PanelNative.WithoutTransitions(handle);
        Extend = extend;
        return (window, handle);
    }
}
