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
#if TEST_HOOKS
    /// <summary>What Windows answered when each flyout window was given the system's frame (corner, border, shadow).</summary>
    public static Dictionary<IntPtr, string> Frames { get; } = [];
#endif

    public static (Window Window, IntPtr Handle) Create(string title, bool withoutTransitions = false, bool systemFrame = true)
    {
        var window = new Window { Title = title };
        var handle = WindowNative.GetWindowHandle(window);
        window.AppWindow.SetPresenter(OverlappedPresenter.CreateForContextMenu());
        window.AppWindow.IsShownInSwitchers = false;
        PanelNative.MakeToolWindow(handle);
        // The panel is drawn as a Windows 11 flyout; the menu's one-pixel host is nothing to draw a corner, a border or a shadow on.
#if TEST_HOOKS
        if (systemFrame) Frames[handle] = PanelNative.SystemFlyoutFrame(handle);
#else
        if (systemFrame) PanelNative.SystemFlyoutFrame(handle);
#endif
        if (withoutTransitions) PanelNative.WithoutTransitions(handle);
        return (window, handle);
    }
}
