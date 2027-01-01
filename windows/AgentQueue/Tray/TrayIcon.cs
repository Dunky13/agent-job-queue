using System.Runtime.InteropServices;
using static AgentQueue.Tray.NativeMethods;

namespace AgentQueue.Tray;

/// <summary>What the icon's menu can ask the app to do (the Mac's status item menu).</summary>
internal enum TrayCommand { OpenWindow = 1, Settings = 2, Quit = 3, Retry = 4, InstallUpdate = 6 } // 5 is Stop waiting (the startup states), which lands beside this

/// <summary>What the person did to the icon, which the quick panel and the themed menu answer.</summary>
internal enum TrayGesture { Select, KeySelect, ContextMenu, ButtonDown, DoubleClick, Other }

/// <summary>
/// The notification-area icon, on <c>Shell_NotifyIcon</c> with version 4 callbacks. It owns a hidden top-level
/// window (message-only windows get no <c>TaskbarCreated</c> broadcast) that receives the icon's events, the
/// taskbar being recreated, and theme changes. The menu words are the Mac's.
/// </summary>
internal sealed class TrayIcon : IDisposable
{
    private const uint CallbackMessage = WM_APP + 1;
    public const string QuitExplanation = AgentQueue.Core.Shell.TrayMenuItems.QuitExplanation;
    private const uint IconId = 1, RetryTimerId = 1, RetryMilliseconds = 2000, WM_TIMER = 0x113;

    private readonly WndProc procedure;
    private readonly string className = "AgentQueueTrayWindow";
    private readonly uint taskbarCreated = RegisterWindowMessageW("TaskbarCreated");
    private readonly Action<TrayCommand> onCommand;
    private readonly Action themeChanged;
    private readonly Action<Exception> onFault;
    private IntPtr hwnd, icon;
    private string tooltip = "Agent Queue";
    private string state = "idle";
    private bool disposed;
    private string startupLine = "";
    private bool canRetry;
    private AgentQueue.Core.Updates.TrayUpdateLines updateLines = AgentQueue.Core.Updates.TrayUpdateLines.None;

    /// <summary>
    /// Answers a gesture at a screen point (the anchor Windows sends, the pointer or the focused icon) and says whether it did. A gesture nobody answers falls
    /// back to the old behavior: Select opens the window, and the context menu is the native one.
    /// </summary>
    public Func<TrayGesture, int, int, bool>? Gesture { get; set; }

    /// <summary>The helpers' startup line the menu and the panel show ("Starting…", or a failure), and whether Retry is offered with it.</summary>
    public (string Line, bool CanRetry) Startup => (startupLine, canRetry);

    /// <summary>Raised when the startup line changes.</summary>
    public event Action? StartupChanged;

    /// <summary>Raised when the monitors, their scale or the work area changed, so a flyout placed at the icon places itself again.</summary>
    public event Action? DisplayChanged;

    public TrayIcon(Action<TrayCommand> onCommand, Action themeChanged, Action<Exception> onFault)
    {
        this.onCommand = onCommand;
        this.themeChanged = themeChanged;
        this.onFault = onFault;
        procedure = Handle;
        var windowClass = new WndClassEx
        {
            cbSize = (uint)Marshal.SizeOf<WndClassEx>(),
            lpfnWndProc = procedure,
            hInstance = GetModuleHandleW(null),
            lpszClassName = className,
        };
        if (RegisterClassExW(ref windowClass) == 0) throw new InvalidOperationException("Could not register the notification-area window: " + Marshal.GetLastWin32Error());
        hwnd = CreateWindowExW(WS_EX_TOOLWINDOW, className, "Agent Queue notification area", WS_POPUP, 0, 0, 0, 0, IntPtr.Zero, IntPtr.Zero, windowClass.hInstance, IntPtr.Zero);
        if (hwnd == IntPtr.Zero) throw new InvalidOperationException("Could not create the notification-area window: " + Marshal.GetLastWin32Error());
        Add();
    }

    /// <summary>Whether Windows accepted the icon. False means no taskbar was running; it is added again when one starts.</summary>
    public bool IsAdded { get; private set; }

    /// <summary>The icon's screen rectangle, which only exists once the shell has placed it (it may sit in the overflow).</summary>
    public (int Left, int Top, int Right, int Bottom)? Bounds()
    {
        var id = new NotifyIconIdentifier { cbSize = (uint)Marshal.SizeOf<NotifyIconIdentifier>(), hWnd = hwnd, uID = IconId };
        return Shell_NotifyIconGetRect(ref id, out var rect) == 0 ? (rect.Left, rect.Top, rect.Right, rect.Bottom) : null;
    }

    /// <summary>Opens the context menu at the icon, as a right click would; the launch check captures it open.</summary>
    public void ShowMenuAtIcon()
    {
        if (Bounds() is { } rect) ContextMenu((rect.Left + rect.Right) / 2, rect.Top);
    }

    public void Update(string markState, string text)
    {
        if (disposed) return;
        state = markState;
        tooltip = text.Length > 127 ? text[..127] : text;
        Ensure(NIF_ICON | NIF_TIP | NIF_SHOWTIP);
    }

    /// <summary>The helpers' startup line the menu shows above its items ("Starting…", or a failure), with Retry for a failure.</summary>
    public void SetStartup(string line, bool retry)
    {
        if ((startupLine, canRetry) == (line, retry)) return;
        (startupLine, canRetry) = (line, retry);
        StartupChanged?.Invoke();
    }

    /// <summary>The update lines the menu shows above its other items: Install Update while one waits, and the waiting line while Go's gate holds the restart (the Mac's menu).</summary>
    public void SetUpdate(AgentQueue.Core.Updates.TrayUpdateLines lines)
    {
        if (updateLines == lines) return;
        updateLines = lines;
        UpdatesChanged?.Invoke();
    }

    /// <summary>Raised when the update lines change, for the quick panel, whose foot has Install Update.</summary>
    public event Action? UpdatesChanged;

    /// <summary>The update lines as the menu shows them, for the themed menu and the native one alike.</summary>
    public AgentQueue.Core.Updates.TrayUpdateLines Updates => updateLines;

    private NotifyIconData Data(uint flags)
    {
        var previous = icon;
        icon = MarkIcon.Create(state, MarkIcon.SmallIconSize(), darkGlyph: MarkIcon.TaskbarIsLight());
        if (previous != IntPtr.Zero) _ = DestroyIcon(previous);
        return new NotifyIconData
        {
            cbSize = (uint)Marshal.SizeOf<NotifyIconData>(),
            hWnd = hwnd,
            uID = IconId,
            uFlags = flags,
            uCallbackMessage = CallbackMessage,
            hIcon = icon,
            szTip = tooltip,
            szInfo = "",
            szInfoTitle = "",
        };
    }

    private void Add() => Ensure(NIF_MESSAGE | NIF_ICON | NIF_TIP | NIF_SHOWTIP);

    // Brings the icon to the current glyph and tooltip whatever its state: modify it if the shell has it, else add it.
    // Trying the modify first means a transient failure can never leave a retry adding an icon that already exists.
    private void Ensure(uint flags)
    {
        var data = Data(flags);
        if (Shell_NotifyIcon(NIM_MODIFY, ref data))
        {
            IsAdded = true;
            _ = KillTimer(hwnd, (UIntPtr)RetryTimerId);
            return;
        }
        data = Data(NIF_MESSAGE | NIF_ICON | NIF_TIP | NIF_SHOWTIP);
        IsAdded = Shell_NotifyIcon(NIM_ADD, ref data);
        if (!IsAdded)
        {
            // The taskbar may not be ready yet (it was just recreated, or the display scale changed); try again.
            _ = SetTimer(hwnd, (UIntPtr)RetryTimerId, RetryMilliseconds, IntPtr.Zero);
            return;
        }
        _ = KillTimer(hwnd, (UIntPtr)RetryTimerId);
        data.uTimeoutOrVersion = NOTIFYICON_VERSION_4;
        _ = Shell_NotifyIcon(NIM_SETVERSION, ref data);
    }

    // An exception must not cross back into Windows from a window procedure: it would end the process without a word.
    private IntPtr Handle(IntPtr window, uint message, UIntPtr wParam, IntPtr lParam)
    {
        try
        {
            return Dispatch(window, message, wParam, lParam);
        }
        catch (Exception error)
        {
            onFault(error);
            return IntPtr.Zero;
        }
    }

    private IntPtr Dispatch(IntPtr window, uint message, UIntPtr wParam, IntPtr lParam)
    {
        if (disposed) return DefWindowProcW(window, message, wParam, lParam);
        if (message == taskbarCreated)
        {
            Add();
            return IntPtr.Zero;
        }
        if (message == WM_TIMER && wParam == (UIntPtr)RetryTimerId)
        {
            Add();
            return IntPtr.Zero;
        }
        if (message is WM_DISPLAYCHANGE or WM_DPICHANGED || (message == WM_SETTINGCHANGE && (ulong)wParam == SPI_SETWORKAREA)) DisplayChanged?.Invoke();
        if (message == WM_SETTINGCHANGE)
        {
            Update(state, tooltip); // the taskbar theme may have changed
            themeChanged();
            return IntPtr.Zero;
        }
        if (message == CallbackMessage)
        {
            var (x, y) = ((short)((ulong)wParam & 0xFFFF), (short)(((ulong)wParam >> 16) & 0xFFFF));
            // Every event of the icon reaches the flyouts (the order of the press, the selection and the rest is what tells a click that closed the panel from one that opens it);
            // a gesture nobody answers falls back to what the icon did before: Select and KeySelect open the window, the context menu is the native one.
            switch ((uint)((long)lParam & 0xFFFF))
            {
                case NIN_SELECT:
                    if (Gesture?.Invoke(TrayGesture.Select, x, y) != true) onCommand(TrayCommand.OpenWindow);
                    break;
                case NIN_KEYSELECT:
                    if (Gesture?.Invoke(TrayGesture.KeySelect, x, y) != true) onCommand(TrayCommand.OpenWindow);
                    break;
                case WM_CONTEXTMENU:
                    ContextMenu(x, y);
                    break;
                case WM_LBUTTONDOWN:
                    _ = Gesture?.Invoke(TrayGesture.ButtonDown, x, y);
                    break;
                case WM_LBUTTONDBLCLK:
                    _ = Gesture?.Invoke(TrayGesture.DoubleClick, x, y);
                    break;
                default:
                    _ = Gesture?.Invoke(TrayGesture.Other, x, y);
                    break;
            }
            return IntPtr.Zero;
        }
        return DefWindowProcW(window, message, wParam, lParam);
    }

    // A right click or the menu key. The themed menu (a flyout) answers it; the native one is what a person gets where the flyout could not open.
    private void ContextMenu(int x, int y)
    {
        if (Gesture?.Invoke(TrayGesture.ContextMenu, x, y) != true) ShowNativeMenu(x, y);
    }

    /// <summary>The native menu, drawn by Windows in the light theme whatever the system theme is; the themed flyout falls back to it when it cannot open.</summary>
    public void ShowNativeMenu(int x, int y)
    {
        var menu = CreatePopupMenu();
        try
        {
            foreach (var item in AgentQueue.Core.Shell.TrayMenuItems.For(startupLine, canRetry, updateLines))
            {
                _ = item.Kind switch
                {
                    AgentQueue.Core.Shell.TrayMenuKind.Separator => AppendMenuW(menu, MF_SEPARATOR, UIntPtr.Zero, null),
                    AgentQueue.Core.Shell.TrayMenuKind.InstallUpdate => AppendMenuW(menu, MF_STRING, (UIntPtr)(uint)TrayCommand.InstallUpdate, item.Label),
                    AgentQueue.Core.Shell.TrayMenuKind.Retry => AppendMenuW(menu, MF_STRING, (UIntPtr)(uint)TrayCommand.Retry, item.Label),
                    AgentQueue.Core.Shell.TrayMenuKind.OpenWindow => AppendMenuW(menu, MF_STRING, (UIntPtr)(uint)TrayCommand.OpenWindow, item.Label),
                    AgentQueue.Core.Shell.TrayMenuKind.Settings => AppendMenuW(menu, MF_STRING, (UIntPtr)(uint)TrayCommand.Settings, item.Label),
                    AgentQueue.Core.Shell.TrayMenuKind.Quit => AppendMenuW(menu, MF_STRING, (UIntPtr)(uint)TrayCommand.Quit, item.Label),
                    _ => AppendMenuW(menu, MF_STRING | MF_GRAYED, UIntPtr.Zero, item.Label),
                };
            }
            // Without the foreground window the menu would not close when the user clicks elsewhere.
            _ = SetForegroundWindow(hwnd);
            var command = TrackPopupMenu(menu, TPM_RIGHTBUTTON | TPM_BOTTOMALIGN | TPM_NONOTIFY | TPM_RETURNCMD, x, y, 0, hwnd, IntPtr.Zero);
            _ = PostMessageW(hwnd, WM_NULL, UIntPtr.Zero, IntPtr.Zero);
            if (command != 0) onCommand((TrayCommand)command);
        }
        finally
        {
            _ = DestroyMenu(menu);
        }
    }

#if TEST_HOOKS
    /// <summary>Delivers an event of the icon as Explorer does, to the window that owns it through its window procedure, so the launch check drives the real dispatch.</summary>
    public void Deliver(uint notification, int x = 0, int y = 0) =>
        _ = SendMessageW(hwnd, CallbackMessage, (UIntPtr)(uint)((y << 16) | (x & 0xFFFF)), (IntPtr)notification);
#endif

    public void Dispose()
    {
        if (disposed) return;
        disposed = true;
        var data = Data(0);
        _ = Shell_NotifyIcon(NIM_DELETE, ref data);
        if (icon != IntPtr.Zero) _ = DestroyIcon(icon);
        if (hwnd != IntPtr.Zero) _ = DestroyWindow(hwnd);
        hwnd = IntPtr.Zero;
    }
}
