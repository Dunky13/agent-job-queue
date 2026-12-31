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
    private IntPtr handle, previous;
    private ScreenRect icon;
    private bool withoutTransitions;

    public QuickPanel(QueueMonitor monitor, TrayIcon tray, PanelActions actions)
    {
        this.monitor = monitor;
        this.tray = tray;
        // Opening the window, Settings or a job from the panel closes it first, as the Mac's actions do (performAction closes the panel).
        this.actions = new PanelActions(
            () => Leaving(PanelClosed.MainWindow, actions.OpenWindow),
            () => Leaving(PanelClosed.MainWindow, actions.Settings),
            id => Leaving(PanelClosed.MainWindow, () => actions.OpenJob(id)),
            () => Leaving(PanelClosed.MainWindow, actions.OpenQueue),
            () => Leaving(PanelClosed.MainWindow, actions.OpenSystem),
            actions.Retry);
        elapsed.Tick += (_, _) => view?.Tick();
    }

    public bool IsOpen => state.IsOpen;

    /// <summary>A left click or Enter or Space on the icon, as the tray reports it; the menu is not the panel's (see <see cref="TrayFlyouts"/>).</summary>
    public bool OnGesture(TrayGesture gesture) => Select(gesture == TrayGesture.KeySelect ? PanelInput.Keyboard : PanelInput.Mouse);

    /// <summary>What a left click on the icon does; false when the panel could not open, so the icon opens the window as it did before the panel existed.</summary>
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
                    _ = state.Close(PanelClosed.Action);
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
        if (state.Close(reason)) Hide(reason);
    }

    private void Leaving(PanelClosed reason, Action then)
    {
        CloseFor(reason);
        then();
    }

    private void Open(PanelInput by)
    {
        previous = PanelNative.GetForegroundWindow();
        EnsureWindow();
        var panel = view!;
        monitor.PanelVisible = true;
        monitor.Changed += OnChanged;
        tray.StartupChanged += OnChanged;
        elapsed.Start();
        listening = true;
        Redraw();
        Place();
        focusHow = by == PanelInput.Keyboard ? FocusState.Keyboard : FocusState.Programmatic;
        focus.WindowActive = false;
        focus.Wish();
        window!.AppWindow.Show();
        window.Activate();
        _ = NativeMethods.SetForegroundWindow(handle);
        TryFocus();
        // One announcement of the status, as a screen reader hears the icon's name; then a read of the queue, which the monitor makes (no second poll).
        Announce.Say(panel, panel.Shown!.Announcement, refusal: false);
        Fault.Run(monitor.RefreshAsync);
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
        // Acrylic on Windows 11; a solid color on Windows 10 and in a contrast theme, where text must keep its contrast whatever is behind the panel.
        var solid = !PanelNative.IsWindows11 || new Windows.UI.ViewManagement.AccessibilitySettings().HighContrast;
        if (!solid) window.SystemBackdrop = new DesktopAcrylicBackdrop();
        var frame = new Border { Style = Ui.Style(solid ? "AqPanelSolidStyle" : "AqPanelStyle"), Child = view };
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
            // Windows takes the activation from the panel as the press of a click on the icon begins; the selection that ends it must not open the panel again.
            var onIcon = PanelNative.LeftButtonIsDown() && PanelNative.CursorPosition() is var (px, py) && px >= icon.Left && px < icon.Right && py >= icon.Top && py < icon.Bottom;
            if (state.LostActivation(onIcon)) Hide(PanelClosed.LostActivation);
        };
        // Closing it with Alt+F4 hides it as Escape does; the app keeps running.
        window.AppWindow.Closing += (_, closing) =>
        {
            closing.Cancel = true;
            CloseFor(PanelClosed.Escape);
        };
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

    private void OnChanged()
    {
        if (!listening || view is null) return;
        Redraw();
        Place();
    }

    private void Redraw()
    {
        var startup = tray.Startup is { Line.Length: > 0 } line ? new PanelStartup(line.Line, line.CanRetry) : null;
        view!.Show(PanelModel.From(monitor.Latest, monitor.Error, startup), monitor.Latest);
    }

    // At the icon's corner, on the monitor the icon is on, at that monitor's scale, inside its work area.
    private void Place()
    {
        var spot = tray.Bounds() is { } rect ? new ScreenRect(rect.Left, rect.Top, rect.Right, rect.Bottom) : (ScreenRect?)null;
        var near = spot ?? new ScreenRect(0, 0, 1, 1);
        var (screen, work, scale) = PanelNative.MonitorNear(near.CenterX, near.CenterY);
        icon = spot ?? PanelPlacement.IconWhenUnknown(screen, work);
        var width = Ui.Resources["AqPanelWidth"] is double token ? (int)token : PanelPlacement.WidthDip;
        // The panel's own outline takes a pixel on each side of the view.
        var frame = PanelPlacement.Place(icon, screen, work, scale, (int)view!.MeasureHeight(width - 2) + 2, width);
        Placed = frame;
        var bounds = new Windows.Graphics.RectInt32(frame.X, frame.Y, frame.Width, frame.Height);
        var appWindow = window!.AppWindow;
        // Moved first, then sized: a window put on a monitor with another scale is rescaled by Windows as it arrives, and the size in this monitor's pixels is then the last word.
        appWindow.Move(new Windows.Graphics.PointInt32(frame.X, frame.Y));
        appWindow.MoveAndResize(bounds);
    }

    /// <summary>Where the panel was last placed, which the launch check compares with the window Windows made.</summary>
    internal PanelFrame Placed { get; private set; }

    private void Hide(PanelClosed reason)
    {
        window?.AppWindow.Hide();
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
        elapsed.Stop();
        monitor.PanelVisible = false;
        view?.ClearNotice();
    }

    /// <summary>A capture asks for the panel to appear without Windows' fade, so a frame never sees it half drawn.</summary>
    internal void AppearWithoutTransitions() => withoutTransitions = true;
}
