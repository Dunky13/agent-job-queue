using System.Text.Json;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>The commands' names are the Mac's, shared with the other ports; their keys are Windows' and none is bound twice.</summary>
public class AppCommandsTests
{
    [Fact]
    public void TheNamesAreTheSharedRecordsWords()
    {
        using var copy = JsonDocument.Parse(Repository.Fixture("ui-copy.json"));
        var shared = copy.RootElement.GetProperty("commands");
        Assert.Equal(shared.GetProperty("openWindow").GetString(), CommandWords.OpenWindow);
        Assert.Equal(shared.GetProperty("settings").GetString(), CommandWords.Settings);
        Assert.Equal(shared.GetProperty("quit").GetString(), CommandWords.Quit);
        Assert.Equal(shared.GetProperty("close").GetString(), CommandWords.Close);
        Assert.Equal(shared.GetProperty("refresh").GetString(), CommandWords.Refresh);
        Assert.Equal(shared.GetProperty("done").GetString(), CommandWords.Done);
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
        Assert.Equal(new[] { "Ctrl+," }, AppCommands.Settings.Shortcuts.Select(s => s.Text));
        Assert.Equal(new[] { "Ctrl+W" }, AppCommands.Close.Shortcuts.Select(s => s.Text));
        Assert.Equal(new[] { "Ctrl+R", "F5" }, AppCommands.Refresh.Shortcuts.Select(s => s.Text));
        Assert.Equal(new[] { "Esc" }, AppCommands.Done.Shortcuts.Select(s => s.Text));
        // Quit is the notification-area menu's item (Ctrl+Q is not a Windows convention), and opening the window is the icon, the menu and a launch.
        Assert.Empty(AppCommands.Quit.Shortcuts);
        Assert.Empty(AppCommands.OpenWindow.Shortcuts);
    }

    [Fact]
    public void ATooltipNamesTheFirstKeyInTheMacsForm()
    {
        Assert.Equal("Refresh (Ctrl+R)", AppCommands.Refresh.Tip);
        Assert.Equal("Quit Agent Queue", AppCommands.Quit.Tip);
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
