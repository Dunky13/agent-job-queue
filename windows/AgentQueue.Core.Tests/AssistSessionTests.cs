using System.Text.Json.Nodes;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>
/// What Ask agent's session lets happen, over a stand-in for the controller and the harness: nothing runs before Send, Stop drops even an answer already on its
/// way, a stale report is ignored, and each suggestion applies once through its own operation. None of these waits on a clock: each waits for the event it needs
/// (the harness having started), with a bound that only makes a failure fail instead of hang.
/// </summary>
public sealed class AssistSessionTests
{
    private static readonly TimeSpan Bound = TimeSpan.FromSeconds(30);

    private sealed class Stand : IAssistBackend
    {
        public List<string> Controller { get; } = [];
        public List<QueueCommand> Changes { get; } = [];
        public List<AssistRun> Harnessed { get; } = [];
        public List<string> Parsed { get; } = [];
        public CancellationToken HarnessToken { get; private set; }
        public Func<QueueCommand, Task<string>> OnController { get; set; } = command => Task.FromResult(Reply(command));
        public Func<AssistRun, CancellationToken, Task<string>> OnHarness { get; set; } = (_, _) => Task.FromResult("the harness's answer");
        public Func<string, CancellationToken, Task<string>> OnParse { get; set; } = (_, _) => Task.FromResult(Repository.Fixture("assist-result.json"));

        public static string Reply(QueueCommand command) => command.Arguments[0] switch
        {
            "assist" => Repository.Fixture("assist-prepared.json"),
            "profiles" => Learning(command.Input is null ? 2 : System.Text.Json.Nodes.JsonNode.Parse(command.Input)!["revision"]!.GetValue<int>() + 1),
            _ => """{"message": "Done."}""",
        };

        /// <summary>What Go answers a learning change: the group after it, at a revision.</summary>
        public static string Learning(int revision)
        {
            var group = JsonNode.Parse(Repository.Fixture("learning-detail.json"))!.AsObject();
            group["revision"] = revision;
            return group.ToJsonString();
        }

        public Task<string> RunAsync(QueueCommand command, CancellationToken cancellation)
        {
            lock (Controller) Controller.Add(string.Join(' ', command.Arguments) + (command.Input is null ? "" : " " + command.Input));
            if (command.Arguments[0] != "assist") lock (Changes) Changes.Add(command);
            return OnController(command);
        }

        public Task<string> RunHarnessAsync(AssistRun run, CancellationToken cancellation)
        {
            lock (Harnessed) Harnessed.Add(run);
            HarnessToken = cancellation;
            return OnHarness(run, cancellation);
        }

        public Task<string> ParseAsync(string answer, CancellationToken cancellation)
        {
            lock (Parsed) Parsed.Add(answer);
            return OnParse(answer, cancellation);
        }
    }

    private static async Task<(AssistSession Session, Stand Stand)> Opened()
    {
        var stand = new Stand();
        var session = new AssistSession(stand);
        await session.OpenAsync();
        return (session, stand);
    }

    private static TaskCompletionSource Signal() => new(TaskCreationOptions.RunContinuationsAsynchronously);

    private static async Task Heard(TaskCompletionSource signal) => await signal.Task.WaitAsync(Bound);

    private static async Task<(AssistSession Session, Stand Stand)> Answered()
    {
        var (session, stand) = await Opened();
        await session.SendAsync();
        Assert.NotNull(session.Result);
        return (session, stand);
    }

    [Fact]
    public async Task NothingRunsBeforeSend()
    {
        var (session, stand) = await Opened();
        Assert.Equal(AssistPhase.Idle, session.Phase);
        Assert.NotNull(session.Prepared);
        Assert.Equal(["assist prepare --json"], stand.Controller);
        Assert.Empty(stand.Harnessed);
        Assert.Empty(stand.Parsed);
        Assert.Null(session.Result);
        // Nothing but the report was asked of Go, even after the report is built again with names.
        await session.SetIncludeNamesAsync(true);
        Assert.Equal(["assist prepare --json", "assist prepare --runner claude --names --json"], stand.Controller);
        Assert.Empty(stand.Harnessed);
    }

    [Fact]
    public async Task SendRunsExactlyTheShownCommandAndTextAndShowsGosDecodingOfTheAnswer()
    {
        var (session, stand) = await Opened();
        var changes = 0;
        session.Changed += () => Interlocked.Increment(ref changes);
        await session.SendAsync();
        var run = Assert.Single(stand.Harnessed);
        Assert.Equal(session.Prepared!.Command, run.Command);
        Assert.Equal(session.Prepared.Prompt, run.Prompt);
        Assert.Equal(["the harness's answer"], stand.Parsed);
        Assert.Equal(7, session.Result!.Suggestions.Count);
        Assert.Null(session.Error);
        Assert.Equal(AssistPhase.Idle, session.Phase);
        Assert.Equal(session.Prepared.Revision, session.Revision);
        Assert.True(changes >= 2);
    }

    [Fact]
    public async Task StopEndsTheRunAndDropsAnAnswerAlreadyOnItsWay()
    {
        var (session, stand) = await Opened();
        var started = Signal();
        var release = Signal();
        // A harness that ignores Stop and answers anyway, after it: the answer is in flight when Stop is pressed.
        stand.OnHarness = async (_, _) =>
        {
            started.TrySetResult();
            await release.Task;
            return "a late answer";
        };
        var sending = session.SendAsync();
        await Heard(started);
        Assert.Equal(AssistPhase.Running, session.Phase);
        session.Stop();
        Assert.True(stand.HarnessToken.IsCancellationRequested);
        Assert.Equal(AssistPhase.Idle, session.Phase);
        release.SetResult();
        await sending.WaitAsync(Bound);
        Assert.Null(session.Result);
        Assert.Null(session.Error);
        Assert.Null(session.RawOutput);
        Assert.Empty(stand.Parsed);
        Assert.Equal(AssistPhase.Idle, session.Phase);
        // Stopping is not a failure and the sheet can send again.
        await session.SendAsync();
        Assert.NotNull(session.Result);
    }

    [Fact]
    public async Task StopWhileGoDecodesTheAnswerDropsItsResult()
    {
        var (session, stand) = await Opened();
        var decoding = Signal();
        var release = Signal();
        stand.OnParse = async (_, _) =>
        {
            decoding.SetResult();
            await release.Task;
            return Repository.Fixture("assist-result.json");
        };
        var sending = session.SendAsync();
        await Heard(decoding);
        session.Stop();
        release.SetResult();
        await sending.WaitAsync(Bound);
        Assert.Null(session.Result);
        Assert.Null(session.Error);
        Assert.Equal(AssistPhase.Idle, session.Phase);
    }

    [Fact]
    public async Task AHarnessThatFailsShowsItsSentenceAndGoIsNotAsked()
    {
        var (session, stand) = await Opened();
        stand.OnHarness = (_, _) => throw new ClientException("The harness failed (status 3).\nboom");
        await session.SendAsync();
        Assert.Equal("The harness failed (status 3).\nboom", session.Error);
        Assert.Empty(stand.Parsed);
        Assert.Null(session.Result);
        Assert.Equal(AssistPhase.Idle, session.Phase);
    }

    [Fact]
    public async Task AnAnswerThatIsNotValidIsShownAsPlainTextAndNothingCanBeApplied()
    {
        var (session, stand) = await Opened();
        stand.OnHarness = (_, _) => Task.FromResult(new string('a', 5_000));
        stand.OnParse = (_, _) => throw new ClientException("The answer must hold exactly one suggestion JSON object");
        await session.SendAsync();
        Assert.Equal($"{AssistWords.NotValid} The answer must hold exactly one suggestion JSON object", session.Error);
        Assert.Equal(2_048, session.RawOutput!.Length);
        Assert.Null(session.Result);
        await session.ApplyAsync(0);
        Assert.Empty(stand.Changes);
    }

    [Fact]
    public async Task AKindGoDoesNotNameIsAnInvalidAnswerAndNotANote()
    {
        var (session, stand) = await Opened();
        stand.OnParse = (_, _) => Task.FromResult(Repository.Fixture("assist-result.json").Replace("\"kind\": \"note\"", "\"kind\": \"wipe\"", StringComparison.Ordinal));
        await session.SendAsync();
        Assert.Null(session.Result);
        Assert.StartsWith(AssistWords.NotValid, session.Error, StringComparison.Ordinal);
        Assert.Contains("wipe", session.Error, StringComparison.Ordinal);
    }

    [Fact]
    public async Task EachSuggestionAppliesOnceThroughItsOwnOperation()
    {
        var (session, stand) = await Answered();
        await session.ApplyAsync(3);
        Assert.Equal(["limit 2 --json"], stand.Changes.Select(c => string.Join(' ', c.Arguments)));
        Assert.True(session.IsApplied(3));
        Assert.Equal(AssistWords.Applied, session.Outcomes[3]);
        await session.ApplyAsync(3);
        Assert.Single(stand.Changes);
        // A headroom with both is two settings, in the Mac's order, and one click.
        await session.ApplyAsync(4);
        Assert.Equal(["limit 2 --json", "settings set headroom.memory 25 --json", "settings set headroom.cpu 15 --json"], stand.Changes.Select(c => string.Join(' ', c.Arguments)));
        // A note and a place outside the answer apply nothing.
        await session.ApplyAsync(5);
        await session.ApplyAsync(-1);
        await session.ApplyAsync(99);
        Assert.Equal(3, stand.Changes.Count);
        Assert.False(session.IsApplied(5));
    }

    [Fact]
    public async Task TheRevisionAdvancesOnlyWhenGosAnswerShowsTheSheetsOwnChange()
    {
        var (session, stand) = await Answered();
        var revisions = new List<int>();
        stand.OnController = command =>
        {
            revisions.Add(command.Input is null ? -1 : JsonNode.Parse(command.Input)!["revision"]!.GetValue<int>());
            // The merge is this sheet's own change (1 to 2); the split's answer shows a revision that another change moved (to 7).
            return Task.FromResult(command.Arguments[1] == "split" ? Stand.Learning(7) : Stand.Reply(command));
        };
        await session.ApplyAsync(0);
        Assert.Equal(2, session.Revision);
        await session.ApplyAsync(1);
        Assert.Equal(2, session.Revision);
        await session.ApplyAsync(2);
        Assert.Equal([1, 2, 2], revisions);
    }

    [Fact]
    public async Task AnAnswerThatCannotBeReadDoesNotFailAChangeGoAcceptedAndKeepsTheRevision()
    {
        var (session, stand) = await Answered();
        stand.OnController = _ => Task.FromResult("accepted");
        await session.ApplyAsync(0);
        Assert.True(session.IsApplied(0));
        Assert.Equal(1, session.Revision);
    }

    [Fact]
    public async Task AChangeGoRefusesShowsGosSentenceAndCanBeTriedAgain()
    {
        var (session, stand) = await Answered();
        var attempts = 0;
        stand.OnController = command => attempts++ == 0 ? throw new ClientException("The learning changed since this report was made.") : Task.FromResult(Stand.Reply(command));
        await session.ApplyAsync(0);
        Assert.Equal("The learning changed since this report was made.", session.Outcomes[0]);
        Assert.False(session.IsApplied(0));
        Assert.Equal(AssistPhase.Idle, session.Phase);
        await session.ApplyAsync(0);
        Assert.True(session.IsApplied(0));
    }

    [Fact]
    public async Task ASuggestionOfWhatTheReportDidNotHoldIsRefusedWithoutAskingGo()
    {
        var (session, stand) = await Opened();
        stand.OnParse = (_, _) => Task.FromResult("""{"version":1,"summary":"s","suggestions":[{"kind":"merge","groups":["g1","g9"],"rationale":"r","title":"t"}]}""");
        await session.SendAsync();
        await session.ApplyAsync(0);
        Assert.Equal(AssistWords.NoGroup, session.Outcomes[0]);
        Assert.Empty(stand.Changes);
    }

    [Fact]
    public async Task NothingAppliesWhileTheSheetIsBusy()
    {
        var (session, stand) = await Answered();
        var started = Signal();
        var release = Signal();
        stand.OnHarness = async (_, _) =>
        {
            started.SetResult();
            await release.Task;
            return "x";
        };
        var sending = session.SendAsync();
        await Heard(started);
        // The answer of the earlier send is cleared as the new one starts, and nothing applies meanwhile.
        await session.ApplyAsync(3);
        Assert.Empty(stand.Changes);
        session.Stop();
        release.SetResult();
        await sending.WaitAsync(Bound);
    }

    [Fact]
    public async Task ASlowerEarlierReportIsIgnored()
    {
        var stand = new Stand();
        var session = new AssistSession(stand);
        var first = Signal();
        var release = Signal();
        var calls = 0;
        stand.OnController = async command =>
        {
            if (Interlocked.Increment(ref calls) == 1)
            {
                first.SetResult();
                await release.Task;
                return Repository.Fixture("assist-prepared.json").Replace("\"runner\": \"claude\"", "\"runner\": \"codex\"", StringComparison.Ordinal);
            }
            return Stand.Reply(command);
        };
        var earlier = session.PrepareAsync("codex");
        await Heard(first);
        await session.PrepareAsync("claude");
        Assert.Equal("claude", session.Prepared!.Runner);
        release.SetResult();
        await earlier.WaitAsync(Bound);
        Assert.Equal("claude", session.Prepared!.Runner);
        Assert.Equal(AssistPhase.Idle, session.Phase);
    }

    [Fact]
    public async Task AReportGoCannotBuildShowsGosSentenceAndOffersNoSend()
    {
        var stand = new Stand { OnController = _ => throw new ClientException("No harness can answer Ask agent: install Claude Code or Codex") };
        var session = new AssistSession(stand);
        await session.OpenAsync();
        Assert.Null(session.Prepared);
        Assert.Equal("No harness can answer Ask agent: install Claude Code or Codex", session.Error);
        await session.SendAsync();
        Assert.Empty(stand.Harnessed);
    }

    [Fact]
    public async Task BuildingTheReportAgainDropsTheAnswerOfTheOldOne()
    {
        var (session, stand) = await Answered();
        await session.SetIncludeNamesAsync(true);
        Assert.Null(session.Result);
        Assert.True(session.IncludeNames);
        Assert.Equal("assist prepare --runner claude --names --json", stand.Controller[^1]);
    }

    [Fact]
    public async Task ClosingStopsTheRunAndKeepsNothing()
    {
        var (session, stand) = await Answered();
        await session.ApplyAsync(3);
        var started = Signal();
        stand.OnHarness = async (_, cancellation) =>
        {
            started.SetResult();
            await Task.Delay(Timeout.Infinite, cancellation);
            return "unreachable";
        };
        var sending = session.SendAsync();
        await Heard(started);
        session.Close();
        Assert.True(stand.HarnessToken.IsCancellationRequested);
        await sending.WaitAsync(Bound);
        Assert.Null(session.Prepared);
        Assert.Null(session.Result);
        Assert.Empty(session.Outcomes);
        Assert.Equal(AssistPhase.Idle, session.Phase);
    }

    [Fact]
    public async Task QuitWaitsUntilTheRunHasCleanedUp()
    {
        var (session, stand) = await Opened();
        var started = Signal();
        var cleaned = false;
        stand.OnHarness = async (_, cancellation) =>
        {
            started.SetResult();
            try
            {
                await Task.Delay(Timeout.Infinite, cancellation);
            }
            finally
            {
                // What the real harness does after Stop: end the processes and remove its directory, then let go.
                await Task.Yield();
                cleaned = true;
            }
            return "unreachable";
        };
        _ = session.SendAsync();
        await Heard(started);
        await session.QuitAsync().WaitAsync(Bound);
        Assert.True(cleaned);
        Assert.Equal(AssistPhase.Idle, session.Phase);
        Assert.Null(session.Prepared);
    }

    [Fact]
    public async Task ASystemFailureOfTheHarnessIsShownAndNeverEscapes()
    {
        var (session, stand) = await Opened();
        stand.OnHarness = (_, _) => throw new System.ComponentModel.Win32Exception(5);
        await session.SendAsync();
        Assert.StartsWith("Could not start the harness: ", session.Error, StringComparison.Ordinal);
        Assert.Equal(AssistPhase.Idle, session.Phase);
        Assert.Empty(stand.Parsed);
    }

    [Fact]
    public async Task IncludeNamesIsOffAgainOnceTheDialogHasClosed()
    {
        var (session, stand) = await Opened();
        await session.SetIncludeNamesAsync(true);
        Assert.True(session.IncludeNames);
        session.Close();
        Assert.False(session.IncludeNames);
        await session.OpenAsync();
        Assert.Equal("assist prepare --json", stand.Controller[^1]);
    }

    [Fact]
    public async Task TheStartOfAnInvalidAnswerEndsOnACharacterAndNotInTheMiddleOfOne()
    {
        var (session, stand) = await Opened();
        // Each euro sign is three bytes, so 2,048 bytes is not a whole number of them.
        stand.OnHarness = (_, _) => Task.FromResult(new string('\u20AC', 1_000));
        stand.OnParse = (_, _) => throw new ClientException("no");
        await session.SendAsync();
        Assert.Equal(682, session.RawOutput!.Length);
        Assert.DoesNotContain('\uFFFD', session.RawOutput);
    }
}
