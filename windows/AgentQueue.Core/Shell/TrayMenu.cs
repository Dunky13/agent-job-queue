namespace AgentQueue.Core.Shell;

/// <summary>What a row of the notification-area icon's menu is.</summary>
public enum TrayMenuKind { Startup, Retry, StopWaiting, OpenWindow, Settings, Report, Separator, QuitNote, Quit }

/// <summary>One row of the icon's menu: its words, the key it shows (a menu shows a key; the window's accelerator runs it) and whether it can be chosen.</summary>
public sealed record TrayMenuItem(TrayMenuKind Kind, string Text, string? Shortcut = null, bool Enabled = true)
{
    /// <summary>"Settings…\tCtrl+,": a Win32 menu right-aligns what follows the tab.</summary>
    public string Label => Shortcut is { } key ? $"{Text}\t{key}" : Text;
}

/// <summary>
/// The icon's menu: the helpers' startup line above the items while they start or could not (with Retry for a failure), then Open Agent Queue, Settings…, the
/// quit explanation as a disabled note, and Quit Agent Queue (the Mac's status item menu without its update lines, which come with the updater). The native
/// menu and the themed one are both drawn from this one list, so they cannot differ.
/// </summary>
public static class TrayMenuItems
{
    public const string QuitExplanation = "Quitting stops the queue. Running jobs continue; the queue reopens paused if any were active.";

    public static IReadOnlyList<TrayMenuItem> For(PanelStartup startup)
    {
        List<TrayMenuItem> items = [];
        if (startup.Line.Length > 0)
        {
            items.Add(new TrayMenuItem(TrayMenuKind.Startup, startup.Line, Enabled: false));
            if (startup.CanRetry) items.Add(new TrayMenuItem(TrayMenuKind.Retry, PanelStartup.Retry));
            if (startup.CanStopWaiting) items.Add(new TrayMenuItem(TrayMenuKind.StopWaiting, PanelStartup.StopWaiting));
            items.Add(new TrayMenuItem(TrayMenuKind.Separator, ""));
        }
        // Stop waiting is offered only while the app quits, and then nothing else acts: the app takes no other command.
        if (startup.CanStopWaiting)
        {
            items.Add(new TrayMenuItem(TrayMenuKind.QuitNote, QuitExplanation, Enabled: false));
            return items;
        }
        items.Add(new TrayMenuItem(TrayMenuKind.OpenWindow, CommandWords.OpenWindow));
        items.Add(new TrayMenuItem(TrayMenuKind.Settings, AppCommands.Settings.Title, AppCommands.Settings.Hint));
        items.Add(new TrayMenuItem(TrayMenuKind.Report, ProblemReport.MenuTitle));
        items.Add(new TrayMenuItem(TrayMenuKind.Separator, ""));
        items.Add(new TrayMenuItem(TrayMenuKind.QuitNote, QuitExplanation, Enabled: false));
        items.Add(new TrayMenuItem(TrayMenuKind.Quit, CommandWords.Quit));
        return items;
    }
}
