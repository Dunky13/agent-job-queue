using System.Runtime.InteropServices;
using AgentQueue.Core.Shell;
using AgentQueue.Tray;

namespace AgentQueue.Flyouts;

// The few Win32 calls the quick panel and the themed menu need beyond the notification-area icon's: which monitor the icon is on, its work area and scale,
// the window style that keeps a flyout out of the taskbar and Alt+Tab, and who has the keyboard.
internal static class PanelNative
{
    private const uint MONITOR_DEFAULTTONEAREST = 2, GW_OWNER = 4;
    private const int MDT_EFFECTIVE_DPI = 0, GWL_EXSTYLE = -20, VK_LBUTTON = 0x01;
    private const long WS_EX_TOOLWINDOW = 0x80, WS_EX_APPWINDOW = 0x40000;
    private const int DWMWA_TRANSITIONS_FORCEDISABLED = 3, DWMWA_WINDOW_CORNER_PREFERENCE = 33, DWMWCP_ROUND = 2;
    private const uint SWP_NOSIZE = 0x1, SWP_NOMOVE = 0x2, SWP_NOZORDER = 0x4, SWP_NOACTIVATE = 0x10, SWP_FRAMECHANGED = 0x20;

    [StructLayout(LayoutKind.Sequential)]
    private struct MonitorInfo
    {
        public uint cbSize;
        public NativeMethods.Rect rcMonitor, rcWork;
        public uint dwFlags;
    }

    [DllImport("user32.dll")]
    private static extern IntPtr GetWindow(IntPtr window, uint command);

    [DllImport("user32.dll")]
    private static extern IntPtr MonitorFromPoint(NativeMethods.Point point, uint flags);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool GetMonitorInfoW(IntPtr monitor, ref MonitorInfo info);

    [DllImport("shcore.dll")]
    private static extern int GetDpiForMonitor(IntPtr monitor, int type, out uint x, out uint y);

    [DllImport("user32.dll")]
    public static extern IntPtr GetForegroundWindow();

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    public static extern bool IsWindow(IntPtr window);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool GetCursorPos(out NativeMethods.Point point);

    [DllImport("user32.dll")]
    private static extern short GetAsyncKeyState(int key);

    [DllImport("user32.dll", EntryPoint = "GetWindowLongPtrW")]
    private static extern IntPtr GetWindowLongPtr(IntPtr window, int index);

    [DllImport("user32.dll", EntryPoint = "SetWindowLongPtrW")]
    private static extern IntPtr SetWindowLongPtr(IntPtr window, int index, IntPtr value);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool SetWindowPos(IntPtr window, IntPtr after, int x, int y, int width, int height, uint flags);

    [DllImport("dwmapi.dll")]
    private static extern int DwmSetWindowAttribute(IntPtr window, int attribute, ref int value, int size);

    /// <summary>The monitor nearest a point: its rectangle, its work area (the monitor less a docked taskbar) and its scale (1.0 at 100 %).</summary>
    public static (ScreenRect Monitor, ScreenRect Work, double Scale) MonitorNear(int x, int y)
    {
        var handle = MonitorFromPoint(new NativeMethods.Point { X = x, Y = y }, MONITOR_DEFAULTTONEAREST);
        var info = new MonitorInfo { cbSize = (uint)Marshal.SizeOf<MonitorInfo>() };
        if (!GetMonitorInfoW(handle, ref info)) throw new InvalidOperationException("Windows did not describe the monitor the notification-area icon is on: " + Marshal.GetLastWin32Error());
        // A monitor that does not say its scale is taken at 100 %: the panel is then the right size in device-independent pixels at worst one step off.
        var scale = GetDpiForMonitor(handle, MDT_EFFECTIVE_DPI, out var dpi, out _) == 0 && dpi > 0 ? dpi / 96.0 : 1.0;
        return (new ScreenRect(info.rcMonitor.Left, info.rcMonitor.Top, info.rcMonitor.Right, info.rcMonitor.Bottom),
            new ScreenRect(info.rcWork.Left, info.rcWork.Top, info.rcWork.Right, info.rcWork.Bottom), scale);
    }

    /// <summary>Whether <paramref name="window"/> is owned by <paramref name="owner"/>: how a flyout's own popup windows are told from another window.</summary>
    public static bool IsOwnedBy(IntPtr window, IntPtr owner) => window != IntPtr.Zero && GetWindow(window, GW_OWNER) == owner;

    public static (int X, int Y) CursorPosition() => GetCursorPos(out var point) ? (point.X, point.Y) : (int.MinValue, int.MinValue);

    /// <summary>Whether the left mouse button is down at this moment, wherever the pointer is.</summary>
    public static bool LeftButtonIsDown() => (GetAsyncKeyState(VK_LBUTTON) & 0x8000) != 0;

    /// <summary>A flyout is a tool window: no taskbar button, no Alt+Tab entry and no flash of either while it appears.</summary>
    public static void MakeToolWindow(IntPtr window)
    {
        var style = GetWindowLongPtr(window, GWL_EXSTYLE).ToInt64();
        _ = SetWindowLongPtr(window, GWL_EXSTYLE, new IntPtr((style | WS_EX_TOOLWINDOW) & ~WS_EX_APPWINDOW));
        _ = SetWindowPos(window, IntPtr.Zero, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOZORDER | SWP_NOACTIVATE | SWP_FRAMECHANGED);
    }

    public static bool IsToolWindow(IntPtr window)
    {
        var style = GetWindowLongPtr(window, GWL_EXSTYLE).ToInt64();
        return (style & WS_EX_TOOLWINDOW) != 0 && (style & WS_EX_APPWINDOW) == 0;
    }

    /// <summary>Round corners on Windows 11 (an older Windows ignores the request, and the panel is square there).</summary>
    public static void RoundCorners(IntPtr window)
    {
        var preference = DWMWCP_ROUND;
        _ = DwmSetWindowAttribute(window, DWMWA_WINDOW_CORNER_PREFERENCE, ref preference, sizeof(int));
    }

    /// <summary>DWMWA_TRANSITIONS_FORCEDISABLED: the window appears at once, with no fade, so a capture never sees it half drawn (a test-hook run asks for it).</summary>
    public static void WithoutTransitions(IntPtr window)
    {
        var off = 1;
        _ = DwmSetWindowAttribute(window, DWMWA_TRANSITIONS_FORCEDISABLED, ref off, sizeof(int));
    }

    /// <summary>Windows 11 starts at build 22000; the panel is Acrylic there and a solid color on Windows 10.</summary>
    public static bool IsWindows11 => Environment.OSVersion.Version.Build >= 22000;
}
