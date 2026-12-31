using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Core.Supervision;

namespace AgentQueue.Core.Tests;

/// <summary>
/// Setup before <c>supervise</c> (ADR 0014, decision 6): Go's answer is read strictly, a sound install is asked once and shown nothing, and
/// <c>supervise</c> starts only when Go says there is nothing to do.
/// </summary>
public sealed class SetupTests
{
    private const string None = """{"schemaVersion":1,"action":"none"}""";
    private const string Wait = """{"schemaVersion":1,"action":"wait","reason":"The previous version of Agent Queue is still exiting…"}""";
    private const string Ask = """{"schemaVersion":1,"action":"ask","reason":"Agent Queue has a file that cannot be verified","issues":[{"id":"app-file","title":"Agent Queue has a file that cannot be verified","detail":"agent-remote.exe: gone","path":"C:\\Agent Queue\\agent-remote.exe","actions":[{"id":"download-release","title":"Download current release","destructive":false},{"id":"reveal","title":"Show affected file","destructive":false}]}]}""";

    // ---- the answer

    [Fact]
    public void AnswersAreReadStrictly()
    {
        Assert.Equal(SetupAction.None, SetupAnswer.Parse(None).Action);
        var wait = SetupAnswer.Parse(Wait);
        Assert.Equal(SetupAction.Wait, wait.Action);
        Assert.Equal("The previous version of Agent Queue is still exiting…", wait.Reason);
        var ask = SetupAnswer.Parse(Ask);
        var issue = Assert.Single(ask.Issues!);
        Assert.Equal("app-file", issue.Id);
        Assert.Equal("C:\\Agent Queue\\agent-remote.exe", issue.Path);
        Assert.Equal(["download-release", "reveal"], issue.Actions.Select(a => a.Id));
        Assert.All(issue.Actions, a => Assert.False(a.Destructive));
        var jobs = SetupAnswer.Parse("""{"schemaVersion":1,"action":"ask","issues":[{"id":"managed-jobs","title":"t","detail":"d","actions":[],"jobs":[{"id":4,"label":"build","status":"Running"}]}]}""");
        Assert.Equal(4, jobs.Issues![0].Jobs![0].Id);
        var repair = SetupAnswer.Parse("""{"schemaVersion":1,"action":"repair","repair":{"action":"cleanup-job","jobId":3}}""");
        Assert.Equal(3, repair.Repair!.JobId);
    }

    // What Go itself writes (TestWindowsSetupNextContractGolden), read by the same parser the app uses.
    [Fact]
    public void WhatGoWritesOnWindowsIsRead()
    {
        Assert.Equal(SetupAction.None, SetupAnswer.Parse(Repository.Fixture("setup-next-windows-none.json")).Action);
        var ask = SetupAnswer.Parse(Repository.Fixture("setup-next-windows-ask.json"));
        Assert.Equal(SetupAction.Ask, ask.Action);
        var issue = Assert.Single(ask.Issues!);
        Assert.Equal("app-file", issue.Id);
        Assert.EndsWith(@"\Agent Queue\agent-remote.exe", issue.Path, StringComparison.Ordinal);
        Assert.Equal(["download-release", "reveal"], issue.Actions.Select(a => a.Id));
    }

    [Theory]
    [InlineData("""{"schemaVersion":2,"action":"none"}""")]
    [InlineData("""{"schemaVersion":1,"action":"later"}""")]
    [InlineData("""{"schemaVersion":1,"action":"None"}""")]
    [InlineData("""{"schemaVersion":1,"action":"none","extra":1}""")]
    [InlineData("""{"action":"none"}""")]
    [InlineData("""{"schemaVersion":1}""")]
    [InlineData("""{"schemaVersion":1,"action":"ask","issues":[{"id":"a","title":"t","detail":"d"}]}""")]
    [InlineData("""{"schemaVersion":1,"action":"ask","issues":[{"id":"a","title":"t","detail":"d","actions":[{"id":"x","title":"y"}]}]}""")]
    [InlineData("""{"schemaVersion":1,"action":"ask","issues":[null]}""")]
    [InlineData("""{"schemaVersion":1,"action":"ask","issues":[{"id":"a","title":"t","detail":"d","actions":[],"unknown":true}]}""")]
    [InlineData("not json")]
    [InlineData("")]
    public void AnAnswerOutsideTheContractIsRefused(string raw) => Assert.Throws<ContractException>(() => SetupAnswer.Parse(raw));

    // ---- the check

    private sealed class ScriptedRunner(params (int Exit, string? Output)[] answers) : IProcessRunner
    {
        private readonly Queue<(int Exit, string? Output)> script = new(answers);
        public List<string> Calls { get; } = [];
        public int Asked => Calls.Count(c => c == "setup next --json");

        public Task<ProcessResult> RunAsync(string executable, IReadOnlyList<string> arguments, string? input, TimeSpan timeout, CancellationToken cancellation)
        {
            var call = string.Join(' ', arguments);
            Calls.Add(call);
            if (call == "version --build") return Task.FromResult(new ProcessResult(0, "7\n"));
            Assert.Equal(SetupCheck.Deadline, timeout);
            var (exit, output) = script.Count > 1 ? script.Dequeue() : script.Peek(); // the last answer repeats
            return output is null ? throw new ClientException("Could not start agent-heavy.exe: gone") : Task.FromResult(new ProcessResult(exit, output));
        }
    }

    private static Task<SetupState> Ask_(params (int, string?)[] answers) => new SetupCheck(new ScriptedRunner(answers), "agent-heavy.exe").AskAsync();

    [Fact]
    public async Task GoSaysNoneAndTheInstallIsReady()
    {
        var state = await Ask_((0, None));
        Assert.Equal(SetupKind.Ready, state.Kind);
        Assert.True(state.AllowsStart);
        Assert.Empty(state.Issues);
    }

    [Fact]
    public async Task GoSaysWaitAndAskCarryTheirWordsAndIssues()
    {
        var wait = await Ask_((0, Wait));
        Assert.Equal((SetupKind.Waiting, "The previous version of Agent Queue is still exiting…"), (wait.Kind, wait.Message));
        Assert.False(wait.AllowsStart);
        var ask = await Ask_((0, Ask));
        Assert.Equal(SetupKind.Attention, ask.Kind);
        Assert.Equal("Agent Queue has a file that cannot be verified", ask.Message);
        Assert.Equal("agent-remote.exe: gone", Assert.Single(ask.Issues).Detail);
        Assert.False(ask.AllowsStart);
    }

    [Theory]
    [InlineData(125, "agent-heavy: Cannot tell where Agent Queue is installed: x", "Setup failed: agent-heavy: Cannot tell where Agent Queue is installed: x")]
    [InlineData(2, "", "Setup failed: agent-heavy ended with exit code 2.")]
    [InlineData(0, "garbage", "Setup failed: Setup answered with a response this app does not understand: ")]
    [InlineData(0, """{"schemaVersion":1,"action":"install","reason":"Setting up"}""", "Setup failed: Setup asked this app to install, which Windows setup never does.")]
    [InlineData(0, """{"schemaVersion":1,"action":"repair","repair":{"action":"x"}}""", "Setup failed: Setup asked this app to repair, which Windows setup never does.")]
    public async Task AnythingElseIsUnavailableNeverNothingToDo(int exit, string output, string message)
    {
        var state = await Ask_((exit, output));
        Assert.Equal(SetupKind.Unavailable, state.Kind);
        Assert.StartsWith(message, state.Message, StringComparison.Ordinal);
        Assert.False(state.AllowsStart);
    }

    [Fact]
    public async Task ATimeoutIsWordedForTheInstallationCheck()
    {
        var state = await new SetupCheck(new TimedOut(), "agent-heavy.exe").AskAsync();
        Assert.Equal((SetupKind.Unavailable, "Setup failed: The installation check did not answer within 20 seconds."), (state.Kind, state.Message));
    }

    private sealed class TimedOut : IProcessRunner
    {
        public Task<ProcessResult> RunAsync(string executable, IReadOnlyList<string> arguments, string? input, TimeSpan timeout, CancellationToken cancellation) =>
            throw new ClientException("The queue did not respond within 20 seconds. Jobs continue independently. Refresh to check whether the change was applied.");
    }

    [Fact]
    public async Task AProcessThatCannotStartIsUnavailable()
    {
        var state = await Ask_((0, null));
        Assert.Equal(SetupKind.Unavailable, state.Kind);
        Assert.Equal("Setup failed: Could not start agent-heavy.exe: gone", state.Message);
    }

    // ---- before supervise

    private sealed class Session : ISuperviseSession
    {
        private readonly TaskCompletionSource<int> exited = new(TaskCreationOptions.RunContinuationsAsynchronously);
        public List<string> Sent { get; } = [];
        public TextReader Output { get; } = new StringReader("");
        public int ProcessId => 100;
        public bool Confined => true;
        public Task<int> Exited => exited.Task;
        public Task SendAsync(string line)
        {
            Sent.Add(line);
            if (line == SuperviseProtocol.Command.Stop) exited.TrySetResult(0);
            return Task.CompletedTask;
        }
        public void Kill() => exited.TrySetResult(-1);
        public ValueTask DisposeAsync() => ValueTask.CompletedTask;
    }

    private sealed class Launcher : ISuperviseLauncher
    {
        public List<Session> Launched { get; } = [];
        public TaskCompletionSource FirstLaunch { get; } = new(TaskCreationOptions.RunContinuationsAsynchronously);
        public ISuperviseSession Launch(string executable)
        {
            var session = new Session();
            Launched.Add(session);
            FirstLaunch.TrySetResult();
            return session;
        }
    }

    // The supervisor over a scripted `setup next` and the throttle held by the test: a poll between two questions passes at once, and the wait before an
    // automatic try again passes when the test says (Retry), so each of these runs through the same steps every time.
    private sealed class Rig : IDisposable
    {
        private readonly SemaphoreSlim throttle = new(0);
        public Launcher Launcher { get; } = new();
        public ScriptedRunner Runner { get; }
        public List<TimeSpan> Delays { get; } = [];
        public HelperSupervisor Supervisor { get; }

        public Rig(params (int, string?)[] answers) : this(null, answers) { }

        public Rig(SemaphoreSlim? launchGate, params (int, string?)[] answers)
        {
            Runner = new ScriptedRunner(answers);
            var check = new SetupCheck(Runner, "C:\\Agent Queue\\agent-heavy.exe");
            Supervisor = new HelperSupervisor("C:\\Agent Queue", 7, Launcher, Runner,
                delay: (span, token) =>
                {
                    Delays.Add(span);
                    return span == HelperSupervisor.SetupPoll ? Task.CompletedTask : throttle.WaitAsync(token);
                },
                setup: check.AskAsync, launchGate: launchGate, launchWait: TimeSpan.FromSeconds(30));
        }

        /// <summary>The throttle's wait ends: the next automatic try runs.</summary>
        public void Retry() => throttle.Release();

        public void Dispose() => throttle.Dispose();
    }

    // Condition-based, as the supervisor's own tests are: the work runs on the pool and publishes state; the loop yields until it does.
    private static async Task Eventually(Func<bool> condition, string what)
    {
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(10));
        while (!condition())
        {
            if (timeout.IsCancellationRequested) throw new TimeoutException("never: " + what);
            await Task.Yield();
        }
    }

    [Fact]
    public async Task ASoundInstallIsAskedOnceAfterTheBuildCheckAndShowsNothing()
    {
        var rig = new Rig((0, None));
        var seen = new List<SetupKind>();
        rig.Supervisor.Changed += () => { if (rig.Supervisor.Setup is { } setup) seen.Add(setup.Kind); };
        await rig.Supervisor.StartAsync();
        Assert.Equal(["version --build", "setup next --json"], rig.Runner.Calls);
        Assert.Single(rig.Launcher.Launched);
        Assert.Equal(SetupKind.Ready, rig.Supervisor.Setup!.Kind);
        Assert.Equal(Startup.Starting, rig.Supervisor.Startup);
        // The only states anyone could show are the all-clear; an automatic question publishes nothing before its answer, and neither state is a page.
        Assert.All(seen, kind => Assert.Equal(SetupKind.Ready, kind));
        Assert.False(SetupState.Checking.ShowsPage(asked: false, visible: false));
        Assert.False(SetupState.Ready.ShowsPage(asked: false, visible: false));
        Assert.True(rig.Supervisor.SetupTook >= TimeSpan.Zero);
        Assert.Empty(rig.Delays);
    }

    [Fact]
    public async Task ABuildThatDiffersIsSaidFirstAndSetupIsNeverAskedOfAnOlderHelper()
    {
        // An older helper has no `setup next`: it would answer 125 for ever. The build check comes first, says what is wrong, and ends the attempt.
        var runner = new ScriptedRunner((125, "agent-heavy: setup next is not available on Windows yet"));
        var launcher = new Launcher();
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new BuildOf(runner, "6\n"), setup: new SetupCheck(runner, "agent-heavy.exe").AskAsync);
        await supervisor.StartAsync();
        Assert.Equal(Startup.Failed, supervisor.Startup);
        Assert.Contains("build 6 but this app is build 7", supervisor.Message, StringComparison.Ordinal);
        Assert.Equal(0, runner.Asked);
        Assert.Empty(launcher.Launched);
        Assert.Null(supervisor.Setup);
    }

    // The build probe answers its own build; every other question goes to the scripted setup.
    private sealed class BuildOf(ScriptedRunner others, string build) : IProcessRunner
    {
        public Task<ProcessResult> RunAsync(string executable, IReadOnlyList<string> arguments, string? input, TimeSpan timeout, CancellationToken cancellation) =>
            arguments is ["version", "--build"] ? Task.FromResult(new ProcessResult(0, build)) : others.RunAsync(executable, arguments, input, timeout, cancellation);
    }

    [Fact]
    public async Task ARequirementStopsTheStartAndIsAskedAgainUntilItClears()
    {
        var rig = new Rig((0, Ask), (0, None));
        await rig.Supervisor.StartAsync();
        Assert.Empty(rig.Launcher.Launched);
        Assert.Equal(Startup.Failed, rig.Supervisor.Startup);
        Assert.Equal("Setup needs attention: Agent Queue has a file that cannot be verified", rig.Supervisor.Message);
        Assert.Equal(SetupKind.Attention, rig.Supervisor.Setup!.Kind);
        // No press of a button: the supervisor's own pace asks again, and the helpers start as soon as the answer is none.
        rig.Retry();
        await rig.Launcher.FirstLaunch.Task.WaitAsync(TimeSpan.FromSeconds(10));
        await Eventually(() => rig.Supervisor.Setup!.Kind == SetupKind.Ready, "the all-clear");
        Assert.Equal(2, rig.Runner.Asked);
    }

    [Fact]
    public async Task AnUnchangedAnswerChangesNothingAndIsTheSameObject()
    {
        var rig = new Rig((0, Ask));
        var changes = 0;
        await rig.Supervisor.StartAsync();
        var first = rig.Supervisor.Setup!;
        rig.Supervisor.Changed += () => Interlocked.Increment(ref changes);
        rig.Retry();
        await Eventually(() => rig.Runner.Asked == 2 && rig.Supervisor.Startup == Startup.Failed, "the second question");
        await Eventually(() => rig.Runner.Calls.Count(c => c == "version --build") == 2, "the second attempt");
        // The same answer is not published again, so a page showing it is not rebuilt, and the startup line is not flipped to Starting in between.
        Assert.Equal(0, changes);
        Assert.Same(first, rig.Supervisor.Setup);
        // A person's Check again does publish the question, and what comes back is the very same answer.
        await rig.Supervisor.CheckAgainAsync();
        Assert.Same(first, rig.Supervisor.Setup);
    }

    [Fact]
    public async Task CheckAgainStartsTheHelpersOnceTheRequirementIsGone()
    {
        var rig = new Rig((0, Ask), (0, None));
        await rig.Supervisor.StartAsync();
        Assert.Empty(rig.Launcher.Launched);
        await rig.Supervisor.CheckAgainAsync();
        Assert.Single(rig.Launcher.Launched);
        Assert.Equal(SetupKind.Ready, rig.Supervisor.Setup!.Kind);
        Assert.Equal(2, rig.Runner.Asked);
    }

    [Fact]
    public async Task CheckAgainWithSuperviseRunningOnlyAsks()
    {
        var rig = new Rig((0, None));
        await rig.Supervisor.StartAsync();
        await rig.Supervisor.CheckAgainAsync();
        Assert.Single(rig.Launcher.Launched);
        Assert.Equal(2, rig.Runner.Asked);
        Assert.Equal(1, rig.Runner.Calls.Count(c => c == "version --build"));
        Assert.Empty(rig.Launcher.Launched[0].Sent);
    }

    [Fact]
    public async Task OneQuestionIsAskedAtATime()
    {
        var running = 0;
        var most = 0;
        var launcher = new Launcher();
        var runner = new ScriptedRunner((0, None));
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, runner, setup: async token =>
        {
            most = Math.Max(most, Interlocked.Increment(ref running));
            await Task.Yield();
            await Task.Yield();
            Interlocked.Decrement(ref running);
            return SetupState.Ready;
        });
        await supervisor.StartAsync();
        await Task.WhenAll(Enumerable.Range(0, 6).Select(_ => supervisor.CheckAgainAsync()));
        Assert.Equal(1, most);
    }

    [Fact]
    public async Task AWaitIsAskedAgainQuietlyAndTheHelpersStartWhenItClears()
    {
        var rig = new Rig((0, Wait), (0, Wait), (0, None));
        await rig.Supervisor.StartAsync();
        Assert.Equal(3, rig.Runner.Asked);
        Assert.Equal([HelperSupervisor.SetupPoll, HelperSupervisor.SetupPoll], rig.Delays);
        Assert.Single(rig.Launcher.Launched);
        Assert.Equal(SetupKind.Ready, rig.Supervisor.Setup!.Kind);
    }

    [Fact]
    public async Task AWaitThatRunsOutBecomesAStalledRequirementAndEndsByItself()
    {
        var rig = new Rig([.. Enumerable.Repeat((0, (string?)Wait), HelperSupervisor.SetupPolls + 1), (0, None)]);
        await rig.Supervisor.StartAsync();
        Assert.Equal(HelperSupervisor.SetupPolls + 1, rig.Runner.Asked);
        Assert.Equal(HelperSupervisor.SetupPolls, rig.Delays.Count(d => d == HelperSupervisor.SetupPoll));
        Assert.Equal(TimeSpan.FromSeconds(30), HelperSupervisor.SetupPoll * HelperSupervisor.SetupPolls);
        Assert.Empty(rig.Launcher.Launched);
        Assert.Equal(SetupKind.Stalled, rig.Supervisor.Setup!.Kind);
        Assert.Equal(Startup.Failed, rig.Supervisor.Startup);
        Assert.StartsWith("Setup is waiting: ", rig.Supervisor.Message, StringComparison.Ordinal);
        // Whatever held it up is gone: the next automatic question says none and the helpers start, with no button pressed.
        rig.Retry();
        await rig.Launcher.FirstLaunch.Task.WaitAsync(TimeSpan.FromSeconds(10));
        await Eventually(() => rig.Supervisor.Setup!.Kind == SetupKind.Ready, "the all-clear");
    }

    [Fact]
    public async Task ACheckThatCannotAnswerIsNotAnAllClearAndIsAskedAgainLater()
    {
        var rig = new Rig((125, "agent-heavy: nope"), (0, None));
        await rig.Supervisor.StartAsync();
        Assert.Empty(rig.Launcher.Launched);
        Assert.Equal(SetupKind.Unavailable, rig.Supervisor.Setup!.Kind);
        Assert.StartsWith("Setup failed: agent-heavy: nope", rig.Supervisor.Message, StringComparison.Ordinal);
        rig.Retry(); // the throttle's pace has passed
        await rig.Launcher.FirstLaunch.Task.WaitAsync(TimeSpan.FromSeconds(10));
    }

    [Fact]
    public async Task QuitDuringAWaitStartsNothing()
    {
        var launcher = new Launcher();
        var runner = new ScriptedRunner((0, Wait));
        HelperSupervisor? supervisor = null;
        supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, runner,
            delay: (_, _) => { _ = supervisor!.StopAsync(); return Task.CompletedTask; }, setup: new SetupCheck(runner, "agent-heavy.exe").AskAsync);
        await supervisor.StartAsync();
        Assert.Empty(launcher.Launched);
        Assert.Equal(1, runner.Asked);
        Assert.NotEqual(Startup.Failed, supervisor.Startup);
    }

    [Fact]
    public async Task QuitEndsAQuestionInFlight()
    {
        var launcher = new Launcher();
        var asked = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new ScriptedRunner((0, None)), setup: async token =>
        {
            asked.SetResult();
            await Task.Delay(Timeout.Infinite, token); // a question that never answers, as a stuck process does
            return SetupState.Ready;
        });
        var starting = supervisor.StartAsync();
        await asked.Task.WaitAsync(TimeSpan.FromSeconds(10));
        _ = await supervisor.StopAsync();
        await starting.WaitAsync(TimeSpan.FromSeconds(10)); // ends, quietly, rather than waiting out the question's own 20 seconds
        Assert.Empty(launcher.Launched);
    }

    [Fact]
    public async Task TheLaunchWaitsForTheGateAfterTheQuestionAndQuitDuringItStartsNothing()
    {
        // Another launch holds the app's gate: the question is not behind it (it runs before, holding nothing), and the supervise launch is.
        var held = new SemaphoreSlim(0, 1);
        var rig = new Rig(held, (0, None));
        var starting = rig.Supervisor.StartAsync();
        await Eventually(() => rig.Runner.Asked == 1, "the question, with the gate held");
        Assert.Empty(rig.Launcher.Launched);
        held.Release(); // the other launch finished
        await rig.Launcher.FirstLaunch.Task.WaitAsync(TimeSpan.FromSeconds(10));
        await starting;

        var blocked = new SemaphoreSlim(0, 1);
        var second = new Rig(blocked, (0, None));
        var waiting = second.Supervisor.StartAsync();
        await Eventually(() => second.Runner.Asked == 1, "the question, with the gate held");
        _ = await second.Supervisor.StopAsync();
        await waiting.WaitAsync(TimeSpan.FromSeconds(10));
        Assert.Empty(second.Launcher.Launched);
    }

    [Fact]
    public async Task ARunWithNoSetupCheckStartsAsBefore()
    {
        var launcher = new Launcher();
        var runner = new ScriptedRunner((0, None));
        await using var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, runner);
        await supervisor.StartAsync();
        Assert.Equal(["version --build"], runner.Calls);
        Assert.Single(launcher.Launched);
        Assert.Null(supervisor.Setup);
    }

    [Theory]
    [InlineData(SetupKind.Attention, false, false, true)]
    [InlineData(SetupKind.Stalled, false, false, true)]
    [InlineData(SetupKind.Unavailable, false, false, true)]
    [InlineData(SetupKind.Checking, false, false, false)]
    [InlineData(SetupKind.Ready, false, false, false)]
    [InlineData(SetupKind.Checking, true, false, true)]  // --setup, or a press of Check again: the page shows while it checks
    [InlineData(SetupKind.Ready, true, false, true)]     // and says all is well
    [InlineData(SetupKind.Checking, false, true, true)]  // a page that is up stays up while it asks again
    [InlineData(SetupKind.Ready, false, true, false)]    // but one that came up by itself leaves by itself
    [InlineData(SetupKind.Waiting, true, true, false)]   // a quiet wait is never shown as a page
    public void ThePageIsUpOnlyWhereItIsWanted(SetupKind kind, bool asked, bool visible, bool shown) =>
        Assert.Equal(shown, new SetupState(kind, "", []).ShowsPage(asked, visible));

    private static SetupState Needs() => new(SetupKind.Attention, "r", SetupAnswer.Parse(Ask).Issues!);

    [Fact]
    public void APageAPersonAskedForStaysWhenTheAnswerIsNone()
    {
        var page = new SetupPageState();
        page.Request(); // --setup
        Assert.True(page.Update(SetupState.Checking));
        var ready = SetupState.Ready;
        Assert.True(page.Update(ready));
        Assert.True(page.Update(ready)); // a helper line publishes it again: still there
        Assert.True(page.Update(SetupState.Ready));
        Assert.True(page.EverShown);
        // Until Done, which takes it down, and asking for it again brings it back with the answer it had.
        page.Dismiss(ready);
        Assert.False(page.Update(ready));
        page.Request();
        Assert.True(page.Update(ready));
    }

    [Fact]
    public void APageThatCameUpByItselfLeavesByItselfOnceTheAnswerIsNone()
    {
        var page = new SetupPageState();
        Assert.True(page.Update(Needs()));
        Assert.True(page.Update(SetupState.Asking("The installer is still running…"))); // asking again keeps it, with the reason on it
        Assert.False(page.Update(SetupState.Ready));
        Assert.False(page.Visible);
    }

    [Fact]
    public void APressOfCheckAgainMakesThePageThePersons()
    {
        var page = new SetupPageState();
        Assert.True(page.Update(Needs()));
        page.Press();
        Assert.True(page.Update(SetupState.Checking));
        Assert.True(page.Update(SetupState.Ready)); // all is well, in words, until Done
        page.Dismiss(SetupState.Ready);
        Assert.False(page.Update(SetupState.Checking)); // an automatic question is nobody's page
        Assert.False(page.Update(SetupState.Ready));
    }

    [Fact]
    public void DoneKeepsARequirementDownUntilTheAnswerChanges()
    {
        var page = new SetupPageState();
        var needs = Needs();
        Assert.True(page.Update(needs));
        page.Dismiss(needs);
        Assert.False(page.Update(needs)); // a helper line says it again
        Assert.False(page.Update(SetupState.Checking)); // a new question forgets that it was put down
        Assert.True(page.Update(needs));
    }

    [Fact]
    public void ASoundStartNeverShowsThePage()
    {
        var page = new SetupPageState();
        Assert.False(page.Update(SetupState.Checking));
        Assert.False(page.Update(SetupState.Ready));
        Assert.False(page.EverShown);
    }

    [Fact]
    public void AnAnswerIsTheSameWhenItSaysTheSame()
    {
        var one = SetupAnswer.Parse(Ask);
        var first = new SetupState(SetupKind.Attention, "r", one.Issues!);
        Assert.True(first.Same(new SetupState(SetupKind.Attention, "r", SetupAnswer.Parse(Ask).Issues!)));
        Assert.False(first.Same(new SetupState(SetupKind.Attention, "other", one.Issues!)));
        Assert.False(first.Same(new SetupState(SetupKind.Stalled, "r", one.Issues!)));
        Assert.False(first.Same(new SetupState(SetupKind.Attention, "r", [])));
        Assert.False(first.Same(null));
    }

    // ---- the words

    [Fact]
    public void TheMacsWordsAreTheMacs()
    {
        var swift = File.ReadAllText(Path.Combine(Repository.Root, "native", "Setup", "AgentBootstrap.swift"));
        foreach (var word in new[] { SetupWords.Title, SetupWords.Subtitle, SetupWords.Checking, SetupWords.Review, SetupWords.Quit, SetupWords.CheckAgain })
            Assert.Contains('"' + word + '"', swift, StringComparison.Ordinal);
    }

    [Theory]
    [InlineData(0, "Review these requirements before continuing.")]
    [InlineData(1, "Review these requirements before continuing. 1 requirement needs your attention.")]
    [InlineData(3, "Review these requirements before continuing. 3 requirements need your attention.")]
    public void AResultIsAnnouncedWithItsCount(int issues, string said) => Assert.Equal(said, SetupWords.Announcement(SetupWords.Review, issues));

    // ---- Show affected file

    [Fact]
    public void OnlyTheThreeProgramsOfTheInstallationAreShown()
    {
        var directory = Path.Combine(Path.GetTempPath(), "Agent Queue");
        foreach (var name in InstalledProgram.Names)
        {
            Assert.Equal(Path.Combine(directory, name), InstalledProgram.Expected(Path.Combine(directory, name), directory));
            // What is shown is the path this app computed: a different case, a trailing separator on the folder, a `.` segment all name the same file.
            Assert.Equal(Path.Combine(directory, name), InstalledProgram.Expected(Path.Combine(directory, ".", name.ToUpperInvariant()), directory + Path.DirectorySeparatorChar));
        }
        string?[] refused =
        [
            "", "agent-heavy.exe", @"\\host\share\agent-heavy.exe", "//host/share/agent-heavy.exe",
            Path.Combine(directory, "notes.txt"), Path.Combine(directory, "agent-heavy.exe.old"), Path.Combine(directory, "agent-heavy.old-7f3a.exe"),
            Path.Combine(directory, "sub", "agent-heavy.exe"), Path.Combine(Path.GetTempPath(), "Agent Queue 2", "agent-heavy.exe"),
            Path.Combine(directory, "..", "agent-heavy.exe"), directory, Path.Combine(directory, "agent-heavy.exe\"") + "\"",
        ];
        foreach (var path in refused) Assert.Null(InstalledProgram.Expected(path!, directory));
    }
}
