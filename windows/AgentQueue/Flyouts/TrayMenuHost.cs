using AgentQueue.Core.Shell;
using AgentQueue.Pages;
using AgentQueue.Tray;
using Microsoft.UI.Dispatching;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Controls.Primitives;

namespace AgentQueue.Flyouts;

/// <summary>
/// The notification-area icon's menu drawn in the system's theme. Windows has no documented dark mode for a native popup menu (<c>TrackPopupMenu</c> draws light while Windows is
/// dark), so the menu is a WinUI <see cref="MenuFlyout"/> hosted by a one-pixel flyout window at the pointer or the icon, with the items, order, words, enabled states, key text and disabled note
/// of <see cref="TrayMenuItems"/>. It opens on a right click and on the menu key or Shift+F10 on the focused icon, closes on Escape, on a click elsewhere and when another window takes the
/// activation, and runs the chosen command once it has closed, as a native menu returns it. Where it cannot open the native menu is used instead.
/// </summary>
internal sealed partial class TrayMenuHost
{
    private readonly TrayIcon tray;
    private readonly Action<TrayMenuKind> invoke;
    private readonly DispatcherQueue queue = DispatcherQueue.GetForCurrentThread();
    private Window? window;
    private IntPtr handle, previous;
    private Grid? anchor;
    private MenuFlyout? flyout;
    private TrayMenuKind? chosen;
    private bool lostActivation, withoutTransitions;

    public TrayMenuHost(TrayIcon tray, Action<TrayMenuKind> invoke)
    {
        this.tray = tray;
        this.invoke = invoke;
    }

    public bool IsOpen => flyout?.IsOpen == true;

    /// <summary>Opens the menu above the point (the pointer, or the icon for the keyboard) as a native menu is placed; false when it could not, and nothing is on screen.</summary>
    public bool Show(int x, int y)
    {
        try
        {
            Hide();
            previous = PanelNative.GetForegroundWindow();
            chosen = null;
            lostActivation = false;
            EnsureWindow();
            Build();
            var appWindow = window!.AppWindow;
            appWindow.MoveAndResize(new Windows.Graphics.RectInt32(x, y, 1, 1));
            appWindow.Show();
            window.Activate();
            _ = NativeMethods.SetForegroundWindow(handle);
            // ShowAt needs its target in the live tree, which a window shown a moment ago has only once the target has loaded.
            var target = anchor!;
            if (target.IsLoaded)
            {
                OpenMenu(x, y);
            }
            else
            {
                RoutedEventHandler? loaded = null;
                loaded = (_, _) =>
                {
                    target.Loaded -= loaded;
                    OpenMenu(x, y);
                };
                target.Loaded += loaded;
            }
            return true;
        }
        catch (Exception error) when (error is System.Runtime.InteropServices.COMException or InvalidOperationException or System.ComponentModel.Win32Exception or ArgumentException)
        {
            Fault.Log(error);
            window?.AppWindow.Hide();
            return false;
        }
    }

    // Opens the menu, or the native one where the flyout cannot: a right click on the icon always gets a menu.
    private void OpenMenu(int x, int y)
    {
        try
        {
            flyout!.ShowAt(anchor, new FlyoutShowOptions { Placement = FlyoutPlacementMode.TopEdgeAlignedLeft, ShowMode = FlyoutShowMode.Standard });
        }
        catch (Exception error) when (error is System.Runtime.InteropServices.COMException or InvalidOperationException or ArgumentException)
        {
            Fault.Log(error);
            window?.AppWindow.Hide();
            tray.ShowNativeMenu(x, y);
        }
    }

    /// <summary>Closes the menu, as a click elsewhere or Escape does.</summary>
    public void Hide()
    {
        if (flyout?.IsOpen == true) flyout.Hide();
    }

    private void EnsureWindow()
    {
        if (window is not null) return;
        var (created, hwnd) = FlyoutWindow.Create(PanelWords.Title + " menu", withoutTransitions);
        window = created;
        handle = hwnd;
        // The window is the one pixel the menu hangs from; the menu itself is a popup of its own and may stand beyond the window's edge.
        anchor = new Grid { Width = 1, Height = 1 };
        window.Content = anchor;
        window.Activated += (_, args) =>
        {
            if (args.WindowActivationState != WindowActivationState.Deactivated || flyout?.IsOpen != true) return;
            // Another window of any app taking the activation closes the menu; the menu's own popup windows are owned by this one and do not.
            _ = queue.TryEnqueue(() =>
            {
                var foreground = PanelNative.GetForegroundWindow();
                if (flyout?.IsOpen != true || foreground == handle || PanelNative.IsOwnedBy(foreground, handle)) return;
                lostActivation = true;
                flyout.Hide();
            });
        };
    }

    // Rebuilt at each opening: the startup line and Retry change with the helpers.
    private void Build()
    {
        var menu = new MenuFlyout { ShouldConstrainToRootBounds = false, Placement = FlyoutPlacementMode.TopEdgeAlignedLeft };
        foreach (var item in TrayMenuItems.For(tray.Startup.Line, tray.Startup.CanRetry))
        {
            if (item.Kind == TrayMenuKind.Separator)
            {
                menu.Items.Add(new MenuFlyoutSeparator());
                continue;
            }
            var entry = new MenuFlyoutItem { Text = item.Text, IsEnabled = item.Enabled, KeyboardAcceleratorTextOverride = item.Shortcut ?? "" };
            AutomationProperties.SetName(entry, item.Text);
            var kind = item.Kind;
            entry.Click += (_, _) => chosen = kind;
            menu.Items.Add(entry);
        }
#if TEST_HOOKS
        menu.Opened += (_, _) =>
        {
            Opens++;
            PanelJournal.Write("menu opened");
            openedSignal?.TrySetResult();
        };
#endif
        menu.Closed += (_, _) =>
        {
            // A menu that was replaced by the next opening has nothing left to close.
            if (!ReferenceEquals(flyout, menu)) return;
            // Read before the host is hidden: hiding it lets Windows pick another window to activate.
            var foreground = PanelNative.GetForegroundWindow();
            lostActivation = foreground != IntPtr.Zero && foreground != handle && !PanelNative.IsOwnedBy(foreground, handle);
            window?.AppWindow.Hide();
            // After Escape the keyboard goes back to where it was, as after a native menu; after another window took the activation (a click elsewhere closes the flyout by itself, so the
            // foreground window says which it was), or a choice that opens one, it stays there.
            if (chosen is null && !lostActivation && previous != IntPtr.Zero && PanelNative.IsWindow(previous)) _ = NativeMethods.SetForegroundWindow(previous);
            previous = IntPtr.Zero;
#if TEST_HOOKS
            PanelJournal.Write("menu closed " + (chosen is { } picked ? $"chose {picked}" : lostActivation ? "lost activation" : "dismissed"));
#endif
            if (chosen is { } kind) invoke(kind);
            chosen = null;
#if TEST_HOOKS
            closedSignal?.TrySetResult();
#endif
        };
        flyout = menu;
    }

    /// <summary>A capture asks for the menu to appear without Windows' fade.</summary>
    internal void AppearWithoutTransitions() => withoutTransitions = true;
}
