using System.Text.Json;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>The commands' names are the Mac's, shared with the other ports; their keys are Windows' and none is bound twice.</summary>
public class AppCommandsTests
{
    private static string Keys(AppCommand command) => string.Join(' ', command.Shortcuts.Select(s => s.Text));

    [Fact]
    public void TheNamesAreTheSharedRecordsWords()
    {
        using var copy = JsonDocument.Parse(Repository.Fixture("ui-copy.json"));
        var shared = copy.RootElement.GetProperty("commands");
        Assert.Equal(CommandWords.OpenWindow, shared.GetProperty("openWindow").GetString());
        Assert.Equal(CommandWords.Settings, shared.GetProperty("settings").GetString());
        Assert.Equal(CommandWords.Quit, shared.GetProperty("quit").GetString());
        Assert.Equal(CommandWords.Close, shared.GetProperty("close").GetString());
        Assert.Equal(CommandWords.Refresh, shared.GetProperty("refresh").GetString());
        Assert.Equal(CommandWords.Done, shared.GetProperty("done").GetString());
    }

    [Fact]
    public void NoKeyIsBoundTwice()
    {
        var keys = AppCommands.All.SelectMany(c => c.Shortcuts).Select(s => s.Text).ToList();
        Assert.Equal(keys.Count, keys.Distinct().Count());
        Assert.Equal(AppCommands.All.Count, AppCommands.All.Select(c => c.Id).Distinct().Count());
    }

    [Fact]
    public void TheMacsKeysMapToWindowsOnes()
    {
        Assert.Equal("Ctrl+,", Keys(AppCommands.Settings));
        Assert.Equal("Ctrl+W", Keys(AppCommands.Close));
        Assert.Equal("Ctrl+R F5", Keys(AppCommands.Refresh));
        Assert.Equal("Esc", Keys(AppCommands.Done));
        // Quit is the notification-area menu's item (Ctrl+Q is not a Windows convention), and opening the window is the icon, the menu and a launch.
        Assert.Empty(AppCommands.Quit.Shortcuts);
        Assert.Empty(AppCommands.OpenWindow.Shortcuts);
    }

    [Fact]
    public void ATooltipNamesTheFirstKeyInTheMacsForm()
    {
        Assert.Equal("Refresh (Ctrl+R)", AppCommands.Refresh.Tip);
        Assert.Equal("Quit Agent Queue", AppCommands.Quit.Tip);
        Assert.Equal("Settings…\tCtrl+,", AppCommands.Settings.Label);
        Assert.Equal("Quit Agent Queue", AppCommands.Quit.Label);
    }

    [Fact]
    public void NoWordIsAMacWord()
    {
        foreach (var command in AppCommands.All)
        {
            Assert.DoesNotContain("Command", command.Tip);
            Assert.DoesNotContain("⌘", command.Tip);
        }
    }
}
