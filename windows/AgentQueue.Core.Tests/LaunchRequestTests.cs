using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>What a launch may ask of the running app, and what it can never ask.</summary>
public class LaunchRequestTests
{
    private static LaunchRequest Parse(params string[] args)
    {
        Assert.True(LaunchRequest.TryParse(args, out var request, out var refusal), refusal);
        return request;
    }

    private static string Refusal(params string[] args)
    {
        Assert.False(LaunchRequest.TryParse(args, out _, out var refusal));
        return refusal;
    }

    [Fact]
    public void NoArgumentsAsksForTheWindow()
    {
        var request = Parse();
        Assert.True(request.WantsWindow);
        Assert.Equal(new LaunchRequest(null, false, false, false), request);
    }

    [Fact]
    public void ASignInLaunchAsksForNothingUnlessItNamesAWindow()
    {
        Assert.False(Parse("--background").WantsWindow);
        Assert.True(Parse("--background", "--open-window").WantsWindow);
        Assert.True(Parse("--background", "--page", "general").WantsWindow);
        Assert.True(Parse("--background", "--setup").WantsWindow);
    }

    [Fact]
    public void EveryPageIsAPageAndNothingElseIs()
    {
        foreach (var destination in AppDestination.All) Assert.Equal(destination.Id, Parse("--page", destination.Id).Page);
        Assert.Contains("is not a page", Refusal("--page", "nowhere"));
        Assert.Contains("needs a value", Refusal("--page"));
        Assert.Contains("twice", Refusal("--page", "queue", "--page", "system"));
    }

    [Fact]
    public void SetupAndAPageAskForDifferentWindows() => Assert.Contains("different windows", Refusal("--setup", "--page", "queue"));

    [Theory]
    [InlineData("--status-fixture")]
    [InlineData("--advice-fixture")]
    [InlineData("--settings-fixture")]
    [InlineData("--login-fixture")]
    [InlineData("--smoke-report")]
    [InlineData("--command-log")]
    [InlineData("--theme")]
    [InlineData("--confirm")]
    [InlineData("--open-job")]
    [InlineData("--startup-fixture")]
    [InlineData("--prove-system")]
    [InlineData("--quit-when-job-runs")]
    [InlineData("--nonsense")]
    public void AnOptionOfTheStartingProcessIsRefusedWhereverItIs(string option)
    {
        Assert.Contains(option, Refusal(option, "x"));
        Assert.Contains(option, Refusal("--page", "queue", option, "x"));
        Assert.False(LaunchRequest.TryFromWire("v1\n" + option + "\nx", out _, out var onTheWire));
        Assert.Contains(option, onTheWire);
    }

    [Fact]
    public void ARequestIsNeverEmptyOnTheWire() => Assert.Equal("v1", Parse().ToWire());

    [Fact]
    public void ARequestSurvivesTheWire()
    {
        foreach (var request in new[] { Parse(), Parse("--background"), Parse("--open-window"), Parse("--setup"), Parse("--page", "phoneAccess"), Parse("--background", "--open-window", "--page", "system") })
        {
            Assert.True(LaunchRequest.TryFromWire(request.ToWire(), out var read, out var refusal), refusal);
            Assert.Equal(request, read);
        }
    }

    [Fact]
    public void AForwardedLineIsParsedLikeACommandLine()
    {
        Assert.False(LaunchRequest.TryFromWire("v1\n--status-fixture\nC:\\x.json", out _, out _));
        Assert.False(LaunchRequest.TryFromWire("v1\n--page\nqueue\n--smoke-report\nC:\\x.json", out _, out _));
        Assert.False(LaunchRequest.TryFromWire("v1\n--page queue", out _, out _)); // one argument, not two
        // Without the version it is not a request at all, whatever follows.
        Assert.False(LaunchRequest.TryFromWire("--page\nqueue", out _, out _));
        Assert.False(LaunchRequest.TryFromWire("", out _, out _));
    }

    [Fact]
    public void ARepliesWordsSurviveTheWire()
    {
        foreach (var reply in new[] { LaunchReply.Served, LaunchReply.Quitting, LaunchReply.Refused("two\nlines") })
            Assert.Equal(reply, LaunchReply.FromWire(reply.ToWire()));
        Assert.Null(LaunchReply.FromWire("Served"));
        Assert.Null(LaunchReply.FromWire("Nothing\nsaid"));
        Assert.Null(LaunchReply.FromWire("7\nsaid"));
    }
}
