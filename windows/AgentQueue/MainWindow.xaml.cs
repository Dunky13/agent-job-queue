using AgentQueue.Core.Shell;
using AgentQueue.Core.Supervision;
using AgentQueue.Pages;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue;

/// <summary>The one main window: a NavigationView with the Mac's nine pages in the Mac's order.</summary>
public sealed partial class MainWindow : Window
{
    private readonly QueueMonitor monitor;
    private readonly StartupOptions options;
    private QueuePage? queuePage;

    internal MainWindow(QueueMonitor monitor, StartupOptions options)
    {
        this.monitor = monitor;
        this.options = options;
        InitializeComponent();
        // Windows 11 caption: the title bar is part of the window's content, over the Mica backdrop.
        ExtendsContentIntoTitleBar = true;
        SetTitleBar(AppTitleBar);
        RefreshIcon();
        // The Mac's window size in device pixels at this display's scale, never larger than the work area
        // (a hosted runner's display is small).
        var scale = Math.Max(96, Tray.NativeMethods.GetDpiForWindow(WinRT.Interop.WindowNative.GetWindowHandle(this))) / 96.0;
        var work = Microsoft.UI.Windowing.DisplayArea.GetFromWindowId(AppWindow.Id, Microsoft.UI.Windowing.DisplayAreaFallback.Primary).WorkArea;
        var size = new Windows.Graphics.SizeInt32(Math.Min((int)((options.WindowWidth ?? 1100) * scale), work.Width), Math.Min((int)(760 * scale), work.Height));
        AppWindow.Resize(size);
        AppWindow.Move(new Windows.Graphics.PointInt32(work.X + ((work.Width - size.Width) / 2), work.Y + ((work.Height - size.Height) / 2)));
        // Section pages, then the Settings header and its pages. The built-in Settings item is hidden (spec section 2).
        foreach (var page in AppDestination.Sections) Navigation.MenuItems.Add(Item(page));
        Navigation.MenuItems.Add(new NavigationViewItemHeader { Content = "Settings" });
        foreach (var page in AppDestination.Settings) Navigation.MenuItems.Add(Item(page));
        var initial = options.Page ?? "queue";
        Navigation.SelectedItem = Navigation.MenuItems.OfType<NavigationViewItem>().FirstOrDefault(i => (string)i.Tag == initial)
            ?? throw new InvalidOperationException($"{initial} is not a page.");
        // Closing the window never stops the queue or the app; Quit in the notification-area menu does.
        AppWindow.Closing += (_, closing) =>
        {
            closing.Cancel = true;
            HideToTray();
        };
    }

    // The taskbar and Alt+Tab icon is the idle mark, drawn from the generated SVG in the taskbar theme's glyph color
    // and drawn again when that theme changes.
    internal void RefreshIcon()
    {
        var hwnd = WinRT.Interop.WindowNative.GetWindowHandle(this);
        foreach (var (kind, size) in new[] { (0u, Tray.MarkIcon.SmallIconSize()), (1u, 32) })
        {
            var icon = Tray.MarkIcon.Create("idle", size, darkGlyph: Tray.MarkIcon.TaskbarIsLight());
            var previous = Tray.NativeMethods.SendMessageW(hwnd, Tray.NativeMethods.WM_SETICON, (UIntPtr)kind, icon);
            if (previous != IntPtr.Zero) _ = Tray.NativeMethods.DestroyIcon(previous);
        }
    }

    private Func<Task>? retryStartup;

    /// <summary>
    /// The helpers' startup, as <c>supervise</c> reports it: "Starting…" while they come up, and a failure with its reason
    /// and Retry (the Mac shows the same in its status item menu). Nothing shows once they are ready.
    /// </summary>
    internal void ShowStartup(Startup state, string message, Func<Task> retry)
    {
        retryStartup = retry;
        StartupBar.IsOpen = state is Startup.Starting or Startup.Failed;
        StartupBar.Severity = state == Startup.Failed ? InfoBarSeverity.Error : InfoBarSeverity.Informational;
        StartupBar.Message = message;
        StartupRetry.Visibility = state == Startup.Failed ? Visibility.Visible : Visibility.Collapsed;
        StartupBar.Visibility = StartupBar.IsOpen ? Visibility.Visible : Visibility.Collapsed;
    }

    internal string StartupText => StartupBar.IsOpen ? StartupBar.Message : "";

    private void OnStartupRetry(object sender, RoutedEventArgs args)
    {
        if (retryStartup is { } retry) Fault.Run(retry);
    }

    /// <summary>Opens a page by its id, as the notification-area menu's Settings does.</summary>
    internal void ShowPage(string id)
    {
        Navigation.SelectedItem = Navigation.MenuItems.OfType<NavigationViewItem>().First(i => (string)i.Tag == id);
        Reveal();
    }

    private static NavigationViewItem Item(AppDestination page)
    {
        var item = new NavigationViewItem { Content = page.Title, Tag = page.Id, Icon = new FontIcon { Glyph = page.Glyph } };
        AutomationProperties.SetName(item, page.Title);
        return item;
    }

    // What closing the window does, and what the launch check's hidden-timer proof does too.
    internal void HideToTray()
    {
        AppWindow.Hide();
        monitor.WindowVisible = false;
    }

    /// <summary>Shows the window and brings it forward, as a second launch and the icon's Open do.</summary>
    internal void Reveal()
    {
        monitor.WindowVisible = true;
        AppWindow.Show();
        Activate();
    }

    /// <summary>Shows the first-run hint about the overflow area, once per user.</summary>
    internal void ShowOverflowHintOnce()
    {
        if (UiState.Has("overflow-hint")) return;
        UiState.Set("overflow-hint");
        OverflowHint.IsOpen = true;
    }

    internal int NavigationItemCount() => Navigation.MenuItems.OfType<NavigationViewItem>().Count();

    internal int RenderedJobRows() => queuePage?.RenderedRows ?? 0;

    internal bool DetailReady => queuePage?.DetailReady ?? true;

    internal bool ErrorBarOpen() => queuePage?.ShowsError ?? false;

    internal int QueueLoads => queuePage?.Loads ?? 0;

    internal bool QueueListening => queuePage?.IsListening ?? false;

#if TEST_HOOKS
    internal (bool Acquired, bool SameRows, bool FocusKept, bool Updated)? ProveInPlaceUpdate() => queuePage?.ProveInPlaceUpdate();

    internal (bool Swapped, bool Promoted, bool Removed, bool Restored, string RowNames, bool FocusKeptOnSwap, bool FocusKeptOnPromote)? ProveReorder() => queuePage?.ProveReorder();

    internal Task<(bool Acquired, bool NoticeShown, bool FocusKept)>? ProveChangeAsync() => queuePage?.ProveChangeAsync();

    // The same two steps closing the window and the tray's Open take.
    internal (bool StoppedWhenHidden, bool RunningWhenShown)? ProveHiddenTimer() => queuePage?.ProveHiddenTimer(
        HideToTray,
        Reveal);

    internal Task<QueuePage.DetailProof>? ProveDetailAsync() => queuePage?.ProveDetailAsync();

    internal bool StartElapsedProof() => queuePage?.StartElapsedProof() ?? false;

    internal (bool Ticked, bool Restored, int Timer)? ElapsedProofResult() => queuePage?.ElapsedProofResult();
#endif

    /// <summary>Leaves the Queue page and comes back, which the launch check uses to prove a cached page keeps updating.</summary>
    internal void Revisit()
    {
        ShowPage("learning");
        _ = DispatcherQueue.TryEnqueue(Microsoft.UI.Dispatching.DispatcherQueuePriority.Low, () => ShowPage("queue"));
    }

    internal bool OverflowHintVisible => OverflowHint.IsOpen;

    /// <summary>Open popups, which include an open <see cref="ContentDialog"/>; the launch check uses it to see the confirmation.</summary>
    internal int OpenPopups() => Microsoft.UI.Xaml.Media.VisualTreeHelper.GetOpenPopupsForXamlRoot(Content.XamlRoot).Count;

    // The page's detail takes the Mac's column beside it; the pane shrinks to its icons meanwhile, so the rows keep the room the
    // Mac's keep (the window is narrower than the Mac's minimum plus a 260 px pane).
    private QueuePage NewQueuePage()
    {
        var page = new QueuePage(monitor, options.Confirm, options.OpenJob, _ => ShowPage("learning"));
        page.InspectorChanged += SetPaneForInspector;
        return page;
    }

    private (NavigationViewPaneDisplayMode Mode, bool Open)? savedPane;

#if TEST_HOOKS
    /// <summary>
    /// The launch check's proof of the pane: it is saved and put back as it was around the detail, including when the window is narrowed while
    /// the detail is open, where an open Auto pane would float over the page.
    /// </summary>
    internal async Task<(bool Restored, bool NotOverTheContent, bool RestoredAfterTheWidthWasBack, string Seen)> ProvePaneAsync()
    {
        var (mode, open) = (Navigation.PaneDisplayMode, Navigation.IsPaneOpen);
        var original = AppWindow.Size;
        SetPaneForInspector(true);
        var narrow = new Windows.Graphics.SizeInt32(Math.Min(original.Width, 800), original.Height);
        var changed = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void OnMode(NavigationView sender, NavigationViewDisplayModeChangedEventArgs args) => changed.TrySetResult();
        Navigation.DisplayModeChanged += OnMode;
        try
        {
            AppWindow.Resize(narrow);
            await changed.Task.WaitAsync(TimeSpan.FromSeconds(10));
        }
        catch (TimeoutException)
        {
            // The window kept its display mode (a work area too small to tell): the checks below still hold.
        }
        SetPaneForInspector(false);
        var over = Navigation.DisplayMode != NavigationViewDisplayMode.Expanded && Navigation.IsPaneOpen;
        var restored = Navigation.PaneDisplayMode == mode;
        var seen = $"narrow: display {Navigation.DisplayMode}, mode {Navigation.PaneDisplayMode}, open {Navigation.IsPaneOpen}";
        Navigation.DisplayModeChanged -= OnMode;
        AppWindow.Resize(original);
        return (restored, !over, Navigation.PaneDisplayMode == mode && (Navigation.IsPaneOpen == open || Navigation.DisplayMode != NavigationViewDisplayMode.Expanded), seen);
    }
#endif

    // While a job's detail is open the pane is icons only and closed (an open compact pane would float over the page); what it was is
    // saved and put back as it was, on closing the detail and on leaving the Queue page.
    private void SetPaneForInspector(bool compact)
    {
        if (compact && savedPane is null)
        {
            savedPane = (Navigation.PaneDisplayMode, Navigation.IsPaneOpen);
            Navigation.PaneDisplayMode = NavigationViewPaneDisplayMode.LeftCompact;
            Navigation.IsPaneOpen = false;
        }
        else if (!compact && savedPane is { } saved)
        {
            Navigation.PaneDisplayMode = saved.Mode;
            // Auto decides by the width the window has now, which may have changed while the detail was open: an open pane is put
            // back only where the pane is expanded; open in a narrower window it would float over the page.
            Navigation.IsPaneOpen = saved.Open && (saved.Mode != NavigationViewPaneDisplayMode.Auto || Navigation.DisplayMode == NavigationViewDisplayMode.Expanded);
            savedPane = null;
        }
    }

    private void OnSelectionChanged(NavigationView sender, NavigationViewSelectionChangedEventArgs args)
    {
        if (args.SelectedItemContainer?.Tag is not string id) return;
        var page = AppDestination.All.First(d => d.Id == id);
        SetPaneForInspector(id == "queue" && queuePage?.InspectorIsOpen == true);
        sender.Content = id == "queue"
            ? queuePage ??= NewQueuePage()
            : PageScaffold.Placeholder(page);
    }
}
