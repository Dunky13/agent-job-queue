using AgentQueue.Core.Shell;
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
        var size = new Windows.Graphics.SizeInt32(Math.Min((int)(1100 * scale), work.Width), Math.Min((int)(760 * scale), work.Height));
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
            AppWindow.Hide();
            monitor.WindowVisible = false;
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

    internal bool ErrorBarOpen() => queuePage?.ShowsError ?? false;

    internal int QueueLoads => queuePage?.Loads ?? 0;

    internal bool QueueListening => queuePage?.IsListening ?? false;

#if TEST_HOOKS
    internal (bool Acquired, bool SameRows, bool FocusKept, bool Updated)? ProveInPlaceUpdate() => queuePage?.ProveInPlaceUpdate();

    internal (bool Swapped, bool Promoted, bool Removed, bool Restored, string RowNames, bool FocusKeptOnSwap, bool FocusKeptOnPromote)? ProveReorder() => queuePage?.ProveReorder();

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

    private void OnSelectionChanged(NavigationView sender, NavigationViewSelectionChangedEventArgs args)
    {
        if (args.SelectedItemContainer?.Tag is not string id) return;
        var page = AppDestination.All.First(d => d.Id == id);
        sender.Content = id == "queue"
            ? queuePage ??= new QueuePage(monitor, options.Confirm)
            : PageScaffold.Placeholder(page);
    }
}
