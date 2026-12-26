namespace AgentQueue.Core.Shell;

/// <summary>
/// The Mac's command names, shared in <c>commands</c> of <c>native/tests/fixtures/ui-copy.json</c> and checked against the Mac's source
/// (<c>internal/tooling/ui_copy_test.go</c>). The Mac's About Agent Queue has no Windows surface: the sidebar already holds the page.
/// </summary>
public static class CommandWords
{
    public const string OpenWindow = "Open Agent Queue", Settings = "Settings…", Quit = "Quit Agent Queue", Close = "Close Window", Refresh = "Refresh", Done = "Done";
}

/// <summary>A key a command answers to. Ctrl stands where the Mac's Command stands (spec section 2).</summary>
public sealed record Shortcut(ShortcutKey Key, bool Control)
{
    public string Text => (Control ? "Ctrl+" : "") + Key switch
    {
        ShortcutKey.Comma => ",",
        ShortcutKey.Escape => "Esc",
        _ => Key.ToString(),
    };

    /// <summary>The key as UI Automation's AcceleratorKey property says it ("Control+R"): WinUI does not fill that property from the accelerator, so a button that has one says it.</summary>
    public string AcceleratorKey => (Control ? "Control+" : "") + Key switch
    {
        ShortcutKey.Comma => ",",
        _ => Key.ToString(),
    };
}

public enum ShortcutKey { Comma, W, R, F5, Escape }

/// <summary>One command of the app, with the keys that run it (none when its surface is the notification-area menu or a launch).</summary>
public sealed record AppCommand(string Id, string Title, IReadOnlyList<Shortcut> Shortcuts)
{
    /// <summary>The first key, the one a tooltip names.</summary>
    public string? Hint => Shortcuts.Count > 0 ? Shortcuts[0].Text : null;

    /// <summary>"Settings…\tCtrl+,": a Win32 menu item right-aligns what follows the tab, as a menu bar shows a key.</summary>
    public string Label => Hint is { } hint ? $"{Title}\t{hint}" : Title;

    /// <summary>"Refresh (Ctrl+R)": the Mac's tooltip form (<c>.help("Refresh (Command-R)")</c>).</summary>
    public string Tip => Hint is { } hint ? $"{Title} ({hint})" : Title;
}

/// <summary>
/// Every Mac command with a Windows counterpart, registered once from this table (<c>Commands.Bind</c> in the app builds the accelerators from it).
/// Windows conventions decide the keys, not the Mac's menu:
/// Refresh is Ctrl+R and F5 and Close is Ctrl+W (the two rows Microsoft's keyboard accelerator guidance lists as common); Settings is Ctrl+, as
/// the Mac's Command-comma maps and as Windows Terminal and Visual Studio Code use it (Microsoft's list has no Settings key, so nothing
/// collides); Escape is Done. Quit has no key: Ctrl+Q is not a Windows convention, closing the window with Alt+F4 or Ctrl+W keeps the app in the
/// notification area, and Quit is the notification-area menu's item (spec section 2). Open Agent Queue is the icon, the menu and a second launch.
/// </summary>
public static class AppCommands
{
    public static AppCommand OpenWindow { get; } = new("openWindow", CommandWords.OpenWindow, []);
    public static AppCommand Settings { get; } = new("settings", CommandWords.Settings, [new(ShortcutKey.Comma, true)]);
    public static AppCommand Close { get; } = new("close", CommandWords.Close, [new(ShortcutKey.W, true)]);
    public static AppCommand Quit { get; } = new("quit", CommandWords.Quit, []);
    public static AppCommand Refresh { get; } = new("refresh", CommandWords.Refresh, [new(ShortcutKey.R, true), new(ShortcutKey.F5, false)]);
    public static AppCommand Done { get; } = new("done", CommandWords.Done, [new(ShortcutKey.Escape, false)]);

    public static IReadOnlyList<AppCommand> All { get; } = [OpenWindow, Settings, Close, Quit, Refresh, Done];
}
