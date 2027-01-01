using AgentQueue.Core.Shell;
using AgentQueue.Pages;
using AgentQueue.Status;
using AgentQueue.Tray;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Media;
using Windows.System;

namespace AgentQueue.Flyouts;

/// <summary>
/// The quick panel (the Mac's menu bar panel): a flyout window at the notification-area icon that a left click, or Enter on the focused icon, opens and a second one closes. It
/// closes on Escape, when it loses the activation, and when it opens the main window; it is not in the taskbar or Alt+Tab; it is Acrylic on Windows 11 and a solid color on
/// Windows 10 and in a contrast theme. It reads the monitor the app already has (it listens only while open, has no timer of its own then but the one that ticks a job's
/// elapsed time, and none while hidden), and every number and word on it is Go's (<see cref="PanelModel"/>).
/// </summary>
internal sealed partial class QuickPanel
{
    private readonly QueueMonitor monitor;
    private readonly TrayIcon tray;
    private readonly PanelActions actions;
    private readonly PanelState state = new();
    // The keyboard goes to the first job when the panel is open, active and laid out, whichever of those is last (a flyout window is not always active the moment it is shown).
    private readonly FocusWish focus = new();
    private FocusState focusHow = FocusState.Programmatic;
    private readonly DispatcherTimer elapsed = new() { Interval = TimeSpan.FromSeconds(1) };
    private Window? window;
    private PanelView? view;
    private Border? frame;
    private IntPtr handle, previous;
    // Where the icon is, read once for each opening (and again when the displays change): the panel keeps its place while it is open, whatever the shell does to the icon's rectangle.
    private ScreenRect icon, monitorArea, workArea;
    private double scale = 1;
    private bool withoutTransitions, stopped, solid, placed;

    public QuickPanel(QueueMonitor monitor, TrayIcon tray, PanelActions actions)
    {
        this.monitor = monitor;
        this.tray = tray;
        // Opening the window, Settings or a job from the panel closes it first, as the Mac's actions do (performAction closes the panel).
        this.actions = new PanelActions(
            () => Leaving(() => actions.OpenWindow(), "window"),
            () => Leaving(() => actions.Settings(), "settings"),
            id => Leaving(() => actions.OpenJob(id), $"job {id}"),
            () => Leaving(() => actions.OpenQueue(), "queue"),
            () => Leaving(() => actions.OpenSystem(), "system"),
            actions.Retry);
        elapsed.Tick += (_, _) => view?.Tick();
    }

    public bool IsOpen => state.IsOpen;

    /// <summary>
    /// An event of the icon, as the tray reports it; the menu is not the panel's (see <see cref="TrayFlyouts"/>). After <see cref="Stop"/> every one is answered and none does anything.
    /// False only for a click or Enter that could not open the panel, so the icon opens the window as it did before the panel existed.
    /// </summary>
    public bool OnGesture(TrayGesture gesture)
    {
        if (stopped) return true;
        switch (gesture)
        {
            case TrayGesture.ButtonDown:
                state.ButtonDown();
                return true;
            case TrayGesture.Other:
                state.Other();
                return true;
            case TrayGesture.DoubleClick:
                // As on the Mac, a double click opens the window.
                var wasOpen = state.IsOpen;
                if (state.DoubleClick() == PanelStep.OpenWindow)
                {
                    if (wasOpen) Hide(PanelClosed.MainWindow);
                    actions.OpenWindow();
                }
                return true;
            default:
                return Select(gesture == TrayGesture.KeySelect ? PanelInput.Keyboard : PanelInput.Mouse);
        }
    }

    /// <summary>What a left click or Enter on the icon does; false when the panel could not open.</summary>
    public bool Select(PanelInput by)
    {
        switch (state.Select(by))
        {
            case PanelStep.Open:
                try
                {
                    Open(by);
                }
                catch (Exception error) when (error is System.Runtime.InteropServices.COMException or InvalidOperationException or System.ComponentModel.Win32Exception or ArgumentException)
                {
                    // The panel is a convenience over the window: when it cannot be built the click still reaches the window.
                    _ = state.Close();
                    Detach();
                    Fault.Log(error);
                    return false;
                }
                return true;
            case PanelStep.Close:
                Hide(PanelClosed.Icon);
                return true;
            default:
                return true;
        }
    }

    /// <summary>Closes the panel when it is open.</summary>
    public void CloseFor(PanelClosed reason)
    {
        if (state.Close()) Hide(reason);
    }

    /// <summary>The app is quitting: the panel closes and the icon stops opening it, as the Mac's tear-down does.</summary>
    public void Stop()
    {
        stopped = true;
        CloseFor(PanelClosed.Quit);
    }

    private void Leaving(Action then, string what)
    {
#if TEST_HOOKS
        PanelJournal.Write("panel action " + what);
#endif
        CloseFor(PanelClosed.MainWindow);
        then();
    }

    private void Open(PanelInput by)
    {
        previous = PanelNative.GetForegroundWindow();
        EnsureWindow();
        var panel = view!;
        Decorate();
        monitor.PanelVisible = true;
        monitor.Changed += OnChanged;
        tray.StartupChanged += OnChanged;
        tray.DisplayChanged += OnDisplayChanged;
        elapsed.Start();
        panel.Attach();
        listening = true;
        Redraw();
        Anchor();
        placed = false;
        Place();
        focusHow = by == PanelInput.Keyboard ? FocusState.Keyboard : FocusState.Programmatic;
        focus.WindowActive = false;
        focus.Wish();
        window!.AppWindow.Show();
        window.Activate();
        // The frame is given again now the window is on screen: a window may take its corner and border only once it has been shown.
        FlyoutWindow.Frames[handle] = PanelNative.SystemFlyoutFrame(handle, FlyoutWindow.Extend);
        _ = NativeMethods.SetForegroundWindow(handle);
        TryFocus();
        // One announcement of the status, as a screen reader hears the icon's name. Then a read of the queue, which the monitor makes (no second poll), but not before the app's
        // own first one: until the helpers are ready no daemon answers, and a read now would only put an error beside "Starting…".
        Announce.Say(panel, panel.Shown!.Announcement, refusal: false);
        if (monitor.Started) Fault.Run(monitor.RefreshAsync);
#if TEST_HOOKS
        Opens++;
        PanelJournal.Write($"panel opened {by.ToString().ToLowerInvariant()}");
#endif
    }

    private void EnsureWindow()
    {
        if (window is not null) return;
        var (created, hwnd) = FlyoutWindow.Create(PanelWords.Title + " quick panel", withoutTransitions);
        window = created;
        handle = hwnd;
        view = new PanelView(monitor, actions);
        frame = new Border { Child = view };
        window.Content = frame;
        frame.KeyDown += (_, args) =>
        {
            // Escape closes the panel, unless a confirmation is open: Escape then keeps what it asked about.
            if (args.Key != VirtualKey.Escape || view.Confirming) return;
            args.Handled = true;
            CloseFor(PanelClosed.Escape);
        };
        view.Loaded += (_, _) => TryFocus();
        window.Activated += (_, args) =>
        {
            focus.WindowActive = args.WindowActivationState != WindowActivationState.Deactivated;
            if (focus.WindowActive) TryFocus();
            if (args.WindowActivationState != WindowActivationState.Deactivated || !state.IsOpen) return;
            // Only a press on the icon gives the activation to the shell with the pointer over the icon; the selection that ends that press must not open the panel again.
            if (state.LostActivation(PanelNative.PointerIsOver(icon) && PanelNative.ForegroundIsTheShell())) Hide(PanelClosed.LostActivation);
        };
        // Closing it with Alt+F4 hides it as Escape does; the app keeps running.
        window.AppWindow.Closing += (_, closing) =>
        {
            closing.Cancel = true;
            CloseFor(PanelClosed.Escape);
        };
    }

    // Decided at each opening, not once: Acrylic on Windows 11; a solid color on Windows 10 and in a contrast theme, where text must keep its contrast whatever is behind the panel.
    // Windows 11 draws the corner, the border and the shadow itself; Windows 10 gets the panel's own outline.
    private void Decorate()
    {
        var now = !PanelNative.IsWindows11 || new Windows.UI.ViewManagement.AccessibilitySettings().HighContrast;
        if (frame is null || (frame.Style is not null && now == solid)) return;
        solid = now;
        window!.SystemBackdrop = solid ? null : new DesktopAcrylicBackdrop();
        frame.Style = Ui.Style(PanelNative.IsWindows11 ? solid ? "AqPanelBareSolidStyle" : "AqPanelBareStyle" : "AqPanelSolidStyle");
    }

    private bool listening;

    // The wish is given once, while the keyboard is still where a new window starts (nowhere, or on the first control); a person who moved it first keeps it where it is.
    private void TryFocus()
    {
        if (!state.IsOpen || view is null) return;
        focus.PageReady = view.IsLoaded && view.XamlRoot is not null;
        var held = view.Focused;
        var holder = held is null || ReferenceEquals(held, view.SettingsButton) ? FocusHolder.Default
            : held is PanelRow || ReferenceEquals(held, view.OpenButton) ? FocusHolder.Page : FocusHolder.Other;
        focus.Try(holder, () => view.FocusFirst(focusHow));
    }

    // A change of the queue changes what the panel says and how tall it is; it does not move the icon, so the panel only takes its size again from where it was anchored.
    private void OnChanged()
    {
        if (!listening || view is null) return;
        Redraw();
        Place();
    }

    private void OnDisplayChanged()
    {
        if (!listening || view is null) return;
        Anchor();
        placed = false;
        Place();
    }

    private void Redraw()
    {
        var startup = tray.Startup is { Line.Length: > 0 } line ? new PanelStartup(line.Line, line.CanRetry) : null;
        view!.Show(PanelModel.From(monitor.Latest, monitor.Error, startup), monitor.Latest);
    }

    // Where the icon is, on which monitor, at which scale: asked of Windows once for an opening.
    private void Anchor()
    {
        var spot = tray.Bounds() is { } rect ? new ScreenRect(rect.Left, rect.Top, rect.Right, rect.Bottom) : (ScreenRect?)null;
        var near = spot ?? new ScreenRect(0, 0, 1, 1);
        (monitorArea, workArea, scale) = PanelNative.MonitorNear(near.CenterX, near.CenterY);
        icon = spot ?? PanelPlacement.IconWhenUnknown(monitorArea, workArea);
    }

    // At the icon's corner, on the monitor the icon is on, at that monitor's scale, inside its work area. Windows is asked to move the window only when the frame is not the one it has.
    private void Place()
    {
        var width = Ui.Resources["AqPanelWidth"] is double token ? (int)token : PanelPlacement.WidthDip;
        // The panel's own outline takes a pixel on each side of the view where there is one (Windows 10); Windows 11's border is outside the client area.
        var frameMargin = PanelNative.IsWindows11 ? 0 : 2;
        var target = PanelPlacement.Place(icon, monitorArea, workArea, scale, (int)view!.MeasureHeight(width - frameMargin) + frameMargin, width);
        if (placed && target == Placed) return;
        placed = true;
        Placed = target;
        var bounds = new Windows.Graphics.RectInt32(target.X, target.Y, target.Width, target.Height);
        var appWindow = window!.AppWindow;
        // Moved first, then sized: a window put on a monitor with another scale is rescaled by Windows as it arrives, and the size in this monitor's pixels is then the last word.
        appWindow.Move(new Windows.Graphics.PointInt32(target.X, target.Y));
        appWindow.MoveAndResize(bounds);
    }

    /// <summary>Where the panel was last placed, which the launch check compares with the window Windows made.</summary>
    internal PanelFrame Placed { get; private set; }

    private void Hide(PanelClosed reason)
    {
        window?.AppWindow.Hide();
        // A confirmation belongs to the panel that asked it: it goes with it, so it cannot be left holding the gate for the window's dialogs.
        view?.CloseDialog();
        Detach();
#if TEST_HOOKS
        PanelJournal.Write($"panel closed {reason}");
#endif
        if (PanelState.ReturnsFocus(reason) && previous != IntPtr.Zero && PanelNative.IsWindow(previous)) _ = NativeMethods.SetForegroundWindow(previous);
        previous = IntPtr.Zero;
    }

    // Nothing runs while the panel is hidden: no listener on the monitor, no timer, and the monitor reads at its slow pace again.
    private void Detach()
    {
        listening = false;
        monitor.Changed -= OnChanged;
        tray.StartupChanged -= OnChanged;
        tray.DisplayChanged -= OnDisplayChanged;
        elapsed.Stop();
        monitor.PanelVisible = false;
        view?.Detach();
    }

    /// <summary>A capture asks for the panel to appear without Windows' fade, so a frame never sees it half drawn.</summary>
    internal void AppearWithoutTransitions() => withoutTransitions = true;
}
