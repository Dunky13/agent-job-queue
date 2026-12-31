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
    public static (Window Window, IntPtr Handle) Create(string title, bool withoutTransitions = false)
    {
        var window = new Window { Title = title };
        var handle = WindowNative.GetWindowHandle(window);
        window.AppWindow.SetPresenter(OverlappedPresenter.CreateForContextMenu());
        window.AppWindow.IsShownInSwitchers = false;
        PanelNative.MakeToolWindow(handle);
        PanelNative.RoundCorners(handle);
        if (withoutTransitions) PanelNative.WithoutTransitions(handle);
        return (window, handle);
    }
}
