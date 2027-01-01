using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>The request the installer and the uninstaller send the running app to make it quit (ADR 0015), and who it will quit for.</summary>
public class QuitCommandTests
{
    private static bool Reads(out TimeSpan wait, params string[] args) => QuitCommand.TryParse(args, out wait, out _);

    [Fact]
    public void QuitAloneWaitsTheInstallersDefault()
    {
        Assert.True(Reads(out var wait, "--quit"));
        Assert.Equal(TimeSpan.FromSeconds(60), wait);
        Assert.Equal(QuitCommand.DefaultWait, wait);
    }

    [Theory]
    [InlineData("0", 0)]
    [InlineData("3", 3)]
    [InlineData("86400", 86400)]
    public void AWaitIsAWholeNumberOfSeconds(string seconds, int expected)
    {
        Assert.True(Reads(out var wait, "--quit", "--wait-seconds", seconds));
        Assert.Equal(TimeSpan.FromSeconds(expected), wait);
    }

    [Theory]
    [InlineData("-1")]
    [InlineData("86401")]
    [InlineData("99999999999")]
    [InlineData("1.5")]
    [InlineData("abc")]
    [InlineData("")]
    [InlineData("+3")]
    public void AnythingElseAsAWaitIsRefused(string seconds)
    {
        Assert.False(QuitCommand.TryParse(["--quit", "--wait-seconds", seconds], out _, out var refusal));
        Assert.Contains("--wait-seconds", refusal);
    }

    [Fact]
    public void ARequestIsGivenAtLeastTimeToBeAnswered()
    {
        Assert.Equal(QuitCommand.MinimumWait, QuitCommand.Bounded(TimeSpan.Zero));
        Assert.Equal(QuitCommand.MinimumWait, QuitCommand.Bounded(TimeSpan.FromSeconds(1)));
        Assert.Equal(TimeSpan.FromSeconds(60), QuitCommand.Bounded(TimeSpan.FromSeconds(60)));
    }

    [Fact]
    public void TheFailuresAreNotTheStatusesAnOlderBuildEndsWith()
    {
        // An older build refuses --quit as an option and ends with 2 (a refused launch) or 1 (a second launch that could not reach the app).
        int[] older = [1, 2, 3];
        foreach (var status in new[] { QuitCommand.NotReached, QuitCommand.StillRunning, QuitCommand.Usage, QuitCommand.AlreadyGone })
            Assert.DoesNotContain(status, older);
        Assert.Equal(0, QuitCommand.Gone);
        Assert.Equal(5, new[] { QuitCommand.Gone, QuitCommand.NotReached, QuitCommand.StillRunning, QuitCommand.Usage, QuitCommand.AlreadyGone }.Distinct().Count());
    }

    [Fact]
    public void QuitTakesNothingElse()
    {
        Assert.False(Reads(out _, "--quit", "--page", "Queue"));
        Assert.False(Reads(out _, "--quit", "--wait-seconds"));
        Assert.False(Reads(out _, "--quit", "--wait-seconds", "3", "--open-window"));
        Assert.False(Reads(out _, "--background", "--quit"));
        Assert.False(Reads(out _));
    }

    [Fact]
    public void OnlyALaunchThatBeginsWithQuitIsTheCommand()
    {
        Assert.True(QuitCommand.IsCommand(["--quit"]));
        Assert.True(QuitCommand.IsCommand(["--quit", "--wait-seconds", "3"]));
        Assert.False(QuitCommand.IsCommand([]));
        Assert.False(QuitCommand.IsCommand(["--background"]));
        Assert.False(QuitCommand.IsCommand(["--background", "--quit"]));
    }

    [Fact]
    public void AQuitRequestIsAloneOnTheWireAndAsksForNoWindow()
    {
        Assert.True(LaunchRequest.TryParse(["--quit"], out var request, out var refusal), refusal);
        Assert.True(request.Quit);
        Assert.False(request.WantsWindow);
        Assert.Equal("v1\n--quit", request.ToWire());
        Assert.True(LaunchRequest.TryFromWire(request.ToWire(), out var read, out _));
        Assert.Equal(request, read);
        foreach (var other in new[] { new[] { "--quit", "--open-window" }, ["--quit", "--page", "Queue"], ["--setup", "--quit"], ["--background", "--quit"] })
        {
            Assert.False(LaunchRequest.TryParse(other, out _, out var why));
            Assert.Contains("--quit", why);
        }
        // A request that asks for nothing else is not one that quits.
        Assert.False(new LaunchRequest("queue", false, false, false).Quit);
        Assert.False(LaunchRequest.TryParse([], out var plain, out _) && plain.Quit);
    }

    [Fact]
    public void TheAppQuitsOnlyForItsOwnProgram()
    {
        const string own = @"C:\Users\someone\AppData\Local\Programs\Agent Queue\AgentQueue.exe";
        Assert.True(QuitCommand.IsThisProgram(own, own));
        Assert.True(QuitCommand.IsThisProgram(own.ToUpperInvariant(), own));
        Assert.False(QuitCommand.IsThisProgram(@"C:\Users\someone\AppData\Local\Temp\AgentQueue.exe", own));
        Assert.False(QuitCommand.IsThisProgram(@"C:\Users\someone\AppData\Local\Programs\Agent Queue\agent-heavy.exe", own));
        Assert.False(QuitCommand.IsThisProgram(@"C:\Users\someone\AppData\Local\Programs\Agent Queue2\AgentQueue.exe", own));
    }

    [Fact]
    public void AnUnknownRequesterIsNotTheApp()
    {
        const string own = @"C:\Agent Queue\AgentQueue.exe";
        Assert.False(QuitCommand.IsThisProgram(null, own));
        Assert.False(QuitCommand.IsThisProgram("", own));
        Assert.False(QuitCommand.IsThisProgram("  ", own));
        Assert.False(QuitCommand.IsThisProgram(own, null));
        Assert.False(QuitCommand.IsThisProgram("bad\0path", own));
    }
}
