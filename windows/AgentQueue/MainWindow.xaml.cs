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
        SetWindowIcon();
        // The Mac's window size, but never larger than the display's work area (a hosted runner's display is small).
        var work = Microsoft.UI.Windowing.DisplayArea.GetFromWindowId(AppWindow.Id, Microsoft.UI.Windowing.DisplayAreaFallback.Primary).WorkArea;
        var size = new Windows.Graphics.SizeInt32(Math.Min(1100, work.Width), Math.Min(760, work.Height));
        AppWindow.Resize(size);
        AppWindow.Move(new Windows.Graphics.PointInt32(work.X + ((work.Width - size.Width) / 2), work.Y + ((work.Height - size.Height) / 2)));
        // Section pages, then the Settings header and its pages. The built-in Settings item is hidden (spec section 2).
        foreach (var page in AppDestination.Sections) Navigation.MenuItems.Add(Item(page));
        Navigation.MenuItems.Add(new NavigationViewItemHeader { Content = "Settings" });
        foreach (var page in AppDestination.Settings) Navigation.MenuItems.Add(Item(page));
        var initial = options.Page ?? "queue";
        Navigation.SelectedItem = Navigation.MenuItems.OfType<NavigationViewItem>().FirstOrDefault(i => (string)i.Tag == initial)
            ?? throw new ArgumentException($"--page {initial} is not a page.");
        // Closing the window never stops the queue or the app; Quit in the notification-area menu does.
        AppWindow.Closing += (_, closing) =>
        {
            closing.Cancel = true;
            AppWindow.Hide();
        };
    }

    // The taskbar and Alt+Tab icon is the idle mark, drawn from the generated SVG in the app theme's glyph color.
    private void SetWindowIcon()
    {
        var hwnd = WinRT.Interop.WindowNative.GetWindowHandle(this);
        var dark = Application.Current.RequestedTheme == ApplicationTheme.Dark;
        foreach (var (kind, size) in new[] { (0u, Tray.MarkIcon.SmallIconSize()), (1u, 32) })
        {
            // The window keeps the handle for its lifetime, so it is not destroyed here.
            var icon = Tray.MarkIcon.Create("idle", size, darkGlyph: !dark);
            _ = Tray.NativeMethods.SendMessageW(hwnd, Tray.NativeMethods.WM_SETICON, (UIntPtr)kind, icon);
        }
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
