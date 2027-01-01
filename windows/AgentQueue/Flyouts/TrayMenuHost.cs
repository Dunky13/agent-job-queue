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
    private RoutedEventHandler? loadedHandler;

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
            // The window that has the keyboard, unless it is this menu's own (a second right click while it is open), which keeps what was noted the first time.
            var foreground = PanelNative.GetForegroundWindow();
            Hide();
            if (foreground != handle && !PanelNative.IsOwnedBy(foreground, handle)) previous = foreground;
            chosen = null;
            lostActivation = false;
            EnsureWindow();
            Build();
            var appWindow = window!.AppWindow;
            appWindow.MoveAndResize(new Windows.Graphics.RectInt32(x, y, 1, 1));
            appWindow.Show();
            window.Activate();
            _ = NativeMethods.SetForegroundWindow(handle);
            // A host that did not come up on screen is no place to hang a menu: the caller gets the native one.
            if (!appWindow.IsVisible) throw new InvalidOperationException("The menu's host window did not appear.");
            // ShowAt needs its target in the live tree, which a window shown a moment ago has only once the target has loaded. Two right clicks before that open one menu, the last.
            var target = anchor!;
            if (loadedHandler is not null) target.Loaded -= loadedHandler;
            loadedHandler = null;
            if (target.IsLoaded)
            {
                OpenMenu(x, y);
            }
            else
            {
                loadedHandler = (_, _) =>
                {
                    target.Loaded -= loadedHandler;
                    loadedHandler = null;
                    OpenMenu(x, y);
                };
                target.Loaded += loadedHandler;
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
        // A menu still waiting for its host to load is not opened after this (a menu asked for just before Quit).
        if (loadedHandler is not null && anchor is not null) anchor.Loaded -= loadedHandler;
        loadedHandler = null;
        if (flyout?.IsOpen == true) flyout.Hide();
    }

    /// <summary>The host window is closed for good (the app is quitting); no menu opens after it.</summary>
    public void CloseWindow()
    {
        Hide();
        var closing = window;
        window = null;
        closing?.Close();
    }

    private void EnsureWindow()
    {
        if (window is not null) return;
        var (created, hwnd) = FlyoutWindow.Create(PanelWords.Title + " menu", withoutTransitions, systemFrame: false);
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
                flyout.Hide();
            });
        };
    }

    // Rebuilt at each opening: the startup line and Retry change with the helpers.
    private void Build()
    {
        var menu = new MenuFlyout { ShouldConstrainToRootBounds = false, Placement = FlyoutPlacementMode.TopEdgeAlignedLeft };
        foreach (var item in TrayMenuItems.For(tray.Startup))
        {
            if (item.Kind == TrayMenuKind.Separator)
            {
                menu.Items.Add(new MenuFlyoutSeparator());
                continue;
            }
            var entry = new MenuFlyoutItem { Text = item.Text, IsEnabled = item.Enabled, KeyboardAcceleratorTextOverride = item.Shortcut ?? "" };
            AutomationProperties.SetName(entry, item.Text);
            // A disabled row takes no keyboard focus here, as a native menu's does, so its sentence is also the help text of the row the arrows do reach: the quit explanation on
            // Quit, and the startup line on Retry (or on Open Agent Queue while the helpers only start).
            if (item.Kind == TrayMenuKind.Quit) AutomationProperties.SetHelpText(entry, TrayMenuItems.QuitExplanation);
            else if (item.Kind is TrayMenuKind.Retry or TrayMenuKind.StopWaiting || (item.Kind == TrayMenuKind.OpenWindow && tray.Startup is { Line.Length: > 0, CanRetry: false })) AutomationProperties.SetHelpText(entry, tray.Startup.Line);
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

#if TEST_HOOKS
    /// <summary>Chooses a row of the open menu through its UI Automation provider, as a screen reader's activate does.</summary>
    internal void Choose(string text) => new Microsoft.UI.Xaml.Automation.Peers.MenuFlyoutItemAutomationPeer(
        flyout!.Items.OfType<MenuFlyoutItem>().First(i => i.Text == text)).Invoke();
#endif

    /// <summary>A capture asks for the menu to appear without Windows' fade.</summary>
    internal void AppearWithoutTransitions() => withoutTransitions = true;
}
