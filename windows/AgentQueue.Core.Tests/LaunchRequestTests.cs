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
        Assert.True(Parse("--background", "--page", "General").WantsWindow);
        Assert.True(Parse("--background", "--setup").WantsWindow);
    }

    [Fact]
    public void EveryPageIsAPageAndNothingElseIs()
    {
        // By title, as on Linux ("--page System", "--page \"Phone access\""): the same words, matched exactly.
        foreach (var destination in AppDestination.All) Assert.Equal(destination.Id, Parse("--page", destination.Title).Page);
        Assert.Contains("is not a page", Refusal("--page", "nowhere"));
        Assert.Contains("is not a page", Refusal("--page", "system")); // an id is not a title, and the match is exact
        Assert.Contains("is not a page", Refusal("--page", "phoneAccess"));
        Assert.Contains("Phone access", Refusal("--page", "nowhere"));
        Assert.Contains("needs a value", Refusal("--page"));
        Assert.Contains("twice", Refusal("--page", "Queue", "--page", "System"));
    }

    [Fact]
    public void SetupAndAPageAskForDifferentWindows() => Assert.Contains("different windows", Refusal("--setup", "--page", "Queue"));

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
    [InlineData("--prove-scheduling")]
    [InlineData("--prove-general")]
    [InlineData("--agents-fixture")]
    [InlineData("--prove-agents")]
    [InlineData("--agents-unavailable")]
    [InlineData("--agents-journal")]
    [InlineData("--agents-hold")]
    [InlineData("--agents-refuse")]
    [InlineData("--debug-placeholder")]
    [InlineData("--quit-when-job-runs")]
    [InlineData("--nonsense")]
    public void AnOptionOfTheStartingProcessIsRefusedWhereverItIs(string option)
    {
        Assert.Contains(option, Refusal(option, "x"));
        Assert.Contains(option, Refusal("--page", "Queue", option, "x"));
        Assert.False(LaunchRequest.TryFromWire("v1\n" + option + "\nx", out _, out var onTheWire));
        Assert.Contains(option, onTheWire);
    }

    [Fact]
    public void ARequestIsNeverEmptyOnTheWire() => Assert.Equal("v1", Parse().ToWire());

    [Fact]
    public void ARequestSurvivesTheWire()
    {
        foreach (var request in new[] { Parse(), Parse("--background"), Parse("--open-window"), Parse("--setup"), Parse("--page", "Phone access"), Parse("--background", "--open-window", "--page", "System") })
        {
            Assert.True(LaunchRequest.TryFromWire(request.ToWire(), out var read, out var refusal), refusal);
            Assert.Equal(request, read);
        }
    }

    [Fact]
    public void AForwardedLineIsParsedLikeACommandLine()
    {
        Assert.False(LaunchRequest.TryFromWire("v1\n--status-fixture\nC:\\x.json", out _, out _));
        Assert.False(LaunchRequest.TryFromWire("v1\n--page\nQueue\n--smoke-report\nC:\\x.json", out _, out _));
        Assert.False(LaunchRequest.TryFromWire("v1\n--page Queue", out _, out _)); // one argument, not two
        Assert.True(LaunchRequest.TryFromWire("v1\n--page\nPhone access", out var spaced, out _) && spaced.Page == "phoneAccess"); // a title with a space is one argument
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
        Assert.Null(LaunchReply.FromWire("0\nsaid")); // a number is not a name
        Assert.Null(LaunchReply.FromWire("served\nsaid")); // and the names are exact
    }

    [Fact]
    public void ANotificationsLaunchIsTheRequestForTheUpdatesPageAndNothingElseIsTranslated()
    {
        var mapped = LaunchRequest.FromActivation(["----AppNotificationActivated:"]);
        Assert.Equal(["--page", "About and updates"], mapped);
        Assert.True(LaunchRequest.TryParse(mapped, out var request, out _));
        Assert.Equal(("updates", true), (request.Page, request.WantsWindow));
        // The same with a payload the system may add, and nothing else goes: another option beside it, a second argument, a longer or odd one, or a look-alike.
        Assert.Equal(["--page", "About and updates"], LaunchRequest.FromActivation(["----AppNotificationActivated:abc-123"]));
        foreach (var other in new[]
        {
            new[] { "----AppNotificationActivated:", "--smoke-report", "x" }, ["--setup", "----AppNotificationActivated:"], ["----AppNotificationActivated:", "----AppNotificationActivated:"],
            ["----AppNotificationActivated:" + new string('a', 65)], ["----AppNotificationActivated: x"], ["---AppNotificationActivated:"], ["--AppNotificationActivated:"], [],
        })
        {
            Assert.Equal(other, LaunchRequest.FromActivation(other));
        }
        // A launch that is not ours is still refused.
        Assert.False(LaunchRequest.TryParse(["----AppNotificationActivated:", "--status-fixture", "x"], out _, out var refusal));
        Assert.Contains("not an option", refusal, StringComparison.Ordinal);
    }
}
