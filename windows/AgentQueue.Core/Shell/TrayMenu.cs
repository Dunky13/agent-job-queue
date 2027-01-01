namespace AgentQueue.Core.Shell;

/// <summary>What a row of the notification-area icon's menu is.</summary>
public enum TrayMenuKind { Startup, Retry, OpenWindow, Settings, Separator, QuitNote, Quit, InstallUpdate, UpdateWaiting }

/// <summary>One row of the icon's menu: its words, the key it shows (a menu shows a key; the window's accelerator runs it) and whether it can be chosen.</summary>
public sealed record TrayMenuItem(TrayMenuKind Kind, string Text, string? Shortcut = null, bool Enabled = true)
{
    /// <summary>"Settings…\tCtrl+,": a Win32 menu right-aligns what follows the tab.</summary>
    public string Label => Shortcut is { } key ? $"{Text}\t{key}" : Text;
}

/// <summary>
/// The icon's menu: the helpers' startup line above the items while they start or could not (with Retry for a failure), then Open Agent Queue, Settings…, the
/// quit explanation as a disabled note, and Quit Agent Queue (the Mac's status item menu), and above them the update lines (Install Update, and the waiting line while Go's gate holds the restart) when there are any. The native
/// menu and the themed one are both drawn from this one list, so they cannot differ.
/// </summary>
public static class TrayMenuItems
{
    public const string QuitExplanation = "Quitting stops the queue. Running jobs continue; the queue reopens paused if any were active.";

    public static IReadOnlyList<TrayMenuItem> For(string startupLine, bool canRetry, AgentQueue.Core.Updates.TrayUpdateLines? updates = null)
    {
        List<TrayMenuItem> items = [];
        if (updates?.InstallTitle is { } install) items.Add(new TrayMenuItem(TrayMenuKind.InstallUpdate, install));
        if (updates?.WaitingLine is { } waiting) items.Add(new TrayMenuItem(TrayMenuKind.UpdateWaiting, waiting, Enabled: false));
        if (updates?.InstallTitle is not null || updates?.WaitingLine is not null) items.Add(new TrayMenuItem(TrayMenuKind.Separator, ""));
        if (startupLine.Length > 0)
        {
            items.Add(new TrayMenuItem(TrayMenuKind.Startup, startupLine, Enabled: false));
            if (canRetry) items.Add(new TrayMenuItem(TrayMenuKind.Retry, "Retry"));
            items.Add(new TrayMenuItem(TrayMenuKind.Separator, ""));
        }
        items.Add(new TrayMenuItem(TrayMenuKind.OpenWindow, CommandWords.OpenWindow));
        items.Add(new TrayMenuItem(TrayMenuKind.Settings, AppCommands.Settings.Title, AppCommands.Settings.Hint));
        items.Add(new TrayMenuItem(TrayMenuKind.Separator, ""));
        items.Add(new TrayMenuItem(TrayMenuKind.QuitNote, QuitExplanation, Enabled: false));
        items.Add(new TrayMenuItem(TrayMenuKind.Quit, CommandWords.Quit));
        return items;
    }
}
