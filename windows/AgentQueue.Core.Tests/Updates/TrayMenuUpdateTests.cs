using AgentQueue.Core.Shell;
using AgentQueue.Core.Updates;

namespace AgentQueue.Core.Tests.Updates;

public sealed class TrayMenuUpdateTests
{
    [Fact]
    public void TheUpdateLinesSitAboveEverythingElseAsOnTheMacAndOnlyWhenThereAreAny()
    {
        var plain = TrayMenuItems.For("", false);
        Assert.Equal(plain.Select(i => i.Kind), TrayMenuItems.For("", false, TrayUpdateLines.None).Select(i => i.Kind));
        var install = TrayMenuItems.For("Starting…", false, new TrayUpdateLines("Install Update 0.2.0 · build 7…", null));
        Assert.Equal([TrayMenuKind.InstallUpdate, TrayMenuKind.Separator, TrayMenuKind.Startup], install.Take(3).Select(i => i.Kind));
        var waiting = TrayMenuItems.For("", false, new TrayUpdateLines(null, UpdateWords.WaitingRefused));
        Assert.Equal((TrayMenuKind.UpdateWaiting, UpdateWords.WaitingRefused, false), (waiting[0].Kind, waiting[0].Text, waiting[0].Enabled));
        Assert.Equal(TrayMenuKind.Separator, waiting[1].Kind);
        Assert.True(TrayMenuItems.For("", false, new TrayUpdateLines("x", null))[0].Enabled);
    }
}
