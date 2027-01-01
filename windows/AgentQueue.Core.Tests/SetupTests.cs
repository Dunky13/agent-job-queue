using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Core.Supervision;

namespace AgentQueue.Core.Tests;

/// <summary>
/// Setup before <c>supervise</c> (ADR 0014, decision 6): Go's answer is read strictly, a sound install is asked once and shown nothing, and
/// <c>supervise</c> starts only when Go says there is nothing to do.
/// </summary>
// Outside the "Process launch" collection, so no supervisor here may use the process-wide launch gate, which those tests hold in parallel: each one is
// given a gate of its own that is free.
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
        public bool Fail { get; set; }
        public ISuperviseSession Launch(string executable)
        {
            if (Fail) throw new IOException("The helpers could not be confined.");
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
        public System.Collections.Concurrent.ConcurrentQueue<TimeSpan> Delays { get; } = new();
        public HelperSupervisor Supervisor { get; }

        public Rig(params (int, string?)[] answers) : this(null, answers) { }

        public Rig(SemaphoreSlim? launchGate, params (int, string?)[] answers) : this(launchGate, null, answers) { }

        public Rig(SemaphoreSlim? launchGate, TimeSpan? launchWait, params (int, string?)[] answers)
        {
            Runner = new ScriptedRunner(answers);
            var check = new SetupCheck(Runner, "C:\\Agent Queue\\agent-heavy.exe");
            Supervisor = new HelperSupervisor("C:\\Agent Queue", 7, Launcher, Runner,
                delay: (span, token) =>
                {
                    Delays.Enqueue(span);
                    return span == HelperSupervisor.SetupPoll ? Task.CompletedTask : throttle.WaitAsync(token);
                },
                setup: check.AskAsync, launchGate: launchGate ?? new SemaphoreSlim(1, 1), launchWait: launchWait ?? TimeSpan.FromSeconds(30));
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
        using var rig = new Rig((0, None));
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
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new BuildOf(runner, "6\n"), setup: new SetupCheck(runner, "agent-heavy.exe").AskAsync, launchGate: new SemaphoreSlim(1, 1));
        await supervisor.StartAsync();
        Assert.Equal(Startup.Failed, supervisor.Startup);
        Assert.Contains("build 6 but this app is build 7", supervisor.Message, StringComparison.Ordinal);
        Assert.Equal(0, runner.Asked);
        Assert.Empty(launcher.Launched);
        Assert.Equal(SetupKind.Mismatch, supervisor.Setup!.Kind); // said on the page too, in the same words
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
        using var rig = new Rig((0, Ask), (0, None));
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
        using var rig = new Rig((0, Ask));
        var changes = 0;
        await rig.Supervisor.StartAsync();
        var first = rig.Supervisor.Setup!;
        await Eventually(() => rig.Delays.Any(d => d != HelperSupervisor.SetupPoll), "the first wait for the next try");
        rig.Supervisor.Changed += () => Interlocked.Increment(ref changes);
        rig.Retry();
        // The second try is over once it has waited for a third: it asked, found the same answer, and published nothing.
        await Eventually(() => rig.Delays.Count(d => d != HelperSupervisor.SetupPoll) >= 2, "the second wait for the next try");
        Assert.Equal(2, rig.Runner.Asked);
        Assert.Equal(0, changes);
        Assert.Same(first, rig.Supervisor.Setup);
        Assert.Equal(Startup.Failed, rig.Supervisor.Startup);
        // A person's Check again does publish the question, and what comes back is the very same answer, published again.
        await rig.Supervisor.CheckAgainAsync();
        Assert.Same(first, rig.Supervisor.Setup);
        Assert.True(changes >= 2);
    }

    [Fact]
    public async Task CheckAgainStartsTheHelpersOnceTheRequirementIsGone()
    {
        using var rig = new Rig((0, Ask), (0, None));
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
        using var rig = new Rig((0, None));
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
        }, launchGate: new SemaphoreSlim(1, 1));
        await supervisor.StartAsync();
        await Task.WhenAll(Enumerable.Range(0, 6).Select(_ => supervisor.CheckAgainAsync()));
        Assert.Equal(1, most);
    }

    [Fact]
    public async Task AWaitIsAskedAgainQuietlyAndTheHelpersStartWhenItClears()
    {
        using var rig = new Rig((0, Wait), (0, Wait), (0, None));
        await rig.Supervisor.StartAsync();
        Assert.Equal(3, rig.Runner.Asked);
        Assert.Equal([HelperSupervisor.SetupPoll, HelperSupervisor.SetupPoll], rig.Delays);
        Assert.Single(rig.Launcher.Launched);
        Assert.Equal(SetupKind.Ready, rig.Supervisor.Setup!.Kind);
    }

    [Fact]
    public async Task AWaitThatRunsOutBecomesAStalledRequirementAskedOncePerTryAndEndsByItself()
    {
        using var rig = new Rig([.. Enumerable.Repeat((0, (string?)Wait), HelperSupervisor.SetupPolls + 2), (0, None)]);
        await rig.Supervisor.StartAsync();
        Assert.Equal(HelperSupervisor.SetupPolls + 1, rig.Runner.Asked);
        Assert.Equal(HelperSupervisor.SetupPolls, rig.Delays.Count(d => d == HelperSupervisor.SetupPoll));
        Assert.Equal(TimeSpan.FromSeconds(30), HelperSupervisor.SetupPoll * HelperSupervisor.SetupPolls);
        Assert.Empty(rig.Launcher.Launched);
        var stalled = rig.Supervisor.Setup!;
        Assert.Equal(SetupKind.Stalled, stalled.Kind);
        Assert.Equal(Startup.Failed, rig.Supervisor.Startup);
        Assert.StartsWith("Setup is waiting: ", rig.Supervisor.Message, StringComparison.Ordinal);
        // The next try, at the restart pace, asks once and stays Stalled: no new series of questions, no flip to "Checking…", no flip to "Starting…".
        var published = new List<SetupKind>();
        rig.Supervisor.Changed += () => published.Add(rig.Supervisor.Setup!.Kind);
        rig.Retry();
        await Eventually(() => rig.Delays.Count(d => d != HelperSupervisor.SetupPoll) >= 2, "the second wait for the next try");
        Assert.Equal(HelperSupervisor.SetupPolls + 2, rig.Runner.Asked);
        Assert.Equal(HelperSupervisor.SetupPolls, rig.Delays.Count(d => d == HelperSupervisor.SetupPoll));
        Assert.Same(stalled, rig.Supervisor.Setup);
        Assert.Empty(published);
        Assert.Equal(Startup.Failed, rig.Supervisor.Startup);
        // Whatever held it up is gone: the next automatic question says none and the helpers start, with no button pressed.
        rig.Retry();
        await rig.Launcher.FirstLaunch.Task.WaitAsync(TimeSpan.FromSeconds(10));
        await Eventually(() => rig.Supervisor.Setup!.Kind == SetupKind.Ready, "the all-clear");
    }

    [Fact]
    public async Task ACheckThatCannotAnswerIsNotAnAllClearAndIsAskedAgainLater()
    {
        using var rig = new Rig((125, "agent-heavy: nope"), (0, None));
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
            delay: (_, _) => { _ = supervisor!.StopAsync(); return Task.CompletedTask; }, setup: new SetupCheck(runner, "agent-heavy.exe").AskAsync, launchGate: new SemaphoreSlim(1, 1));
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
        }, launchGate: new SemaphoreSlim(1, 1));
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
        using var rig = new Rig(held, (0, None));
        var starting = rig.Supervisor.StartAsync();
        await Eventually(() => rig.Runner.Asked == 1, "the question, with the gate held");
        Assert.Empty(rig.Launcher.Launched);
        held.Release(); // the other launch finished
        await rig.Launcher.FirstLaunch.Task.WaitAsync(TimeSpan.FromSeconds(10));
        await starting;

        var blocked = new SemaphoreSlim(0, 1);
        using var second = new Rig(blocked, (0, None));
        var waiting = second.Supervisor.StartAsync();
        await Eventually(() => second.Runner.Asked == 1, "the question, with the gate held");
        _ = await second.Supervisor.StopAsync();
        await waiting.WaitAsync(TimeSpan.FromSeconds(10));
        Assert.Empty(second.Launcher.Launched);
    }

    // Every way an attempt can end leaves one outcome that the page and the startup line both read: never the question, whether or not a person asked for the page.
    public enum Ending { BuildMissing, BuildUnreadable, BuildDiffers, SetupRequirement, SetupWaitRanOut, SetupCannotAnswer, SetupCannotStartAProcess, GateNotFree, LaunchFailed, Started }

    private static (HelperSupervisor Supervisor, Launcher Launcher) AttemptEndingIn(Ending ending)
    {
        var launcher = new Launcher { Fail = ending == Ending.LaunchFailed };
        var script = ending switch
        {
            Ending.SetupRequirement => new ScriptedRunner((0, Ask)),
            Ending.SetupWaitRanOut => new ScriptedRunner((0, Wait)),
            Ending.SetupCannotAnswer => new ScriptedRunner((125, "agent-heavy: nope")),
            _ => new ScriptedRunner((0, None)),
        };
        IProcessRunner runner = ending switch
        {
            Ending.BuildMissing => new ThrowsFor(script, build: new ClientException("Could not start agent-heavy.exe: gone")),
            Ending.BuildUnreadable => new BuildOf(script, "not a number"),
            Ending.BuildDiffers => new BuildOf(script, "8\n"),
            Ending.SetupCannotStartAProcess => new ThrowsFor(script, setup: new System.ComponentModel.Win32Exception("Access is denied")),
            _ => script,
        };
        var check = new SetupCheck(runner, "agent-heavy.exe");
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, runner,
            delay: (span, token) => span == HelperSupervisor.SetupPoll ? Task.CompletedTask : Task.Delay(Timeout.Infinite, token),
            setup: check.AskAsync,
            launchGate: ending == Ending.GateNotFree ? new SemaphoreSlim(0, 1) : new SemaphoreSlim(1, 1), launchWait: TimeSpan.FromMilliseconds(1),
            exists: _ => ending != Ending.BuildMissing); // the program is there for every ending but the one that says it is not
        return (supervisor, launcher);
    }

    // Answers the build probe or the setup question with an exception, as a process that cannot be started or ended does.
    private sealed class ThrowsFor(ScriptedRunner others, Exception? build = null, Exception? setup = null) : IProcessRunner
    {
        public Task<ProcessResult> RunAsync(string executable, IReadOnlyList<string> arguments, string? input, TimeSpan timeout, CancellationToken cancellation)
        {
            if (arguments is ["version", "--build"]) return build is null ? Task.FromResult(new ProcessResult(0, "7\n")) : Task.FromException<ProcessResult>(build);
            return setup is null ? others.RunAsync(executable, arguments, input, timeout, cancellation) : Task.FromException<ProcessResult>(setup);
        }
    }

    [Theory]
    [InlineData(Ending.BuildMissing)]
    [InlineData(Ending.BuildUnreadable)]
    [InlineData(Ending.BuildDiffers)]
    [InlineData(Ending.SetupRequirement)]
    [InlineData(Ending.SetupWaitRanOut)]
    [InlineData(Ending.SetupCannotAnswer)]
    [InlineData(Ending.SetupCannotStartAProcess)]
    [InlineData(Ending.GateNotFree)]
    [InlineData(Ending.LaunchFailed)]
    [InlineData(Ending.Started)]
    public async Task EveryEndingLeavesAnOutcomeNotTheQuestion(Ending ending)
    {
        var (supervisor, launcher) = AttemptEndingIn(ending);
        // With --setup the window shows the question first; the supervisor's part is that its attempt ends in a state that replaces it, and a person who pressed during it is told.
        var told = new List<SetupState>();
        supervisor.Changed += () => { if (supervisor.Setup is { } now) told.Add(now); };
        await supervisor.StartAsync();
        var page = supervisor.Setup;
        if (ending is Ending.GateNotFree or Ending.LaunchFailed)
        {
            // The helpers' failure, not setup's: the startup line says it and no page is published for it.
            Assert.Null(page);
            Assert.Equal(Startup.Failed, supervisor.Startup);
            Assert.Equal("Agent Queue could not prepare to start its helpers.", supervisor.Message);
            Assert.Empty(launcher.Launched);
            await supervisor.StopAsync();
            return;
        }
        Assert.NotNull(page);
        Assert.NotEqual(SetupKind.Checking, page!.Kind);
        var expected = ending switch
        {
            Ending.BuildMissing => SetupKind.Attention,
            Ending.BuildUnreadable => SetupKind.Unavailable,
            Ending.BuildDiffers => SetupKind.Mismatch,
            Ending.SetupRequirement => SetupKind.Attention,
            Ending.SetupWaitRanOut => SetupKind.Stalled,
            Ending.Started => SetupKind.Ready,
            _ => SetupKind.Unavailable,
        };
        Assert.Equal(expected, page.Kind);
        if (ending == Ending.Started)
        {
            Assert.Single(launcher.Launched);
            Assert.Equal(Startup.Starting, supervisor.Startup);
        }
        else
        {
            Assert.Empty(launcher.Launched);
            Assert.Equal(Startup.Failed, supervisor.Startup);
            Assert.NotEmpty(supervisor.Message);
        }
        // The page's words for a build that is missing or differs are the startup line's, so the reason is never hidden behind a spinner.
        if (ending is Ending.BuildUnreadable or Ending.BuildDiffers) Assert.Equal(supervisor.Message, page.Message);
        Assert.DoesNotContain(told, state => state.Kind == SetupKind.Checking && state.Message == SetupWords.Checking); // the wait's reason is the one Checking a page may carry
        Assert.True(new SetupState(page.Kind, page.Message, page.Issues).ShowsPage(asked: false, visible: false) == (ending != Ending.Started));
        await supervisor.StopAsync();
    }

    [Fact]
    public async Task AMissingAgentHeavyNamesTheFileAndOffersTheRecoveriesGoOffersForOne()
    {
        // Go cannot be asked without agent-heavy.exe, so the app says it, with the words and the two recoveries Go has for a file of the installation that is not there.
        var runner = new ThrowsFor(new ScriptedRunner((0, None)), build: new ClientException("Could not start agent-heavy.exe: The system cannot find the file specified."));
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, new Launcher(), runner, delay: (_, token) => Task.Delay(Timeout.Infinite, token), launchGate: new SemaphoreSlim(1, 1), exists: _ => false);
        await supervisor.StartAsync();
        var page = supervisor.Setup!;
        Assert.Equal(SetupKind.Attention, page.Kind);
        var issue = Assert.Single(page.Issues);
        Assert.Equal(("Agent Queue is missing a file", "agent-heavy.exe is missing from the install folder. Run the installer again to put it back."), (issue.Title, issue.Detail));
        Assert.Equal(Path.Combine("C:\\Agent Queue", "agent-heavy.exe"), issue.Path);
        Assert.Equal(["download-release", "reveal"], issue.Actions.Select(a => a.Id));
        Assert.Equal(["Download current release", "Show affected file"], issue.Actions.Select(a => a.Title));
        Assert.Equal("Setup needs attention: Agent Queue is missing a file", supervisor.Message);
        await supervisor.StopAsync();
    }

    [Theory]
    [InlineData(false)]
    [InlineData(true)]
    public async Task APersonsRequestDuringAnAttemptIsAnsweredByItsResult(bool answerIsNone)
    {
        // The attempt's question is held open; a press of Check again (or --setup's) arrives meanwhile and is remembered, not dropped, and the result is published for the
        // person who asked.
        var hold = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var asked = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var runner = new ScriptedRunner((0, answerIsNone ? None : Ask));
        var check = new SetupCheck(runner, "agent-heavy.exe");
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, new Launcher(), runner, delay: (_, token) => Task.Delay(Timeout.Infinite, token), setup: async token =>
        {
            asked.TrySetResult();
            await hold.Task;
            return await check.AskAsync(token);
        }, launchGate: new SemaphoreSlim(1, 1));
        var changes = 0;
        supervisor.Changed += () => Interlocked.Increment(ref changes);
        var starting = supervisor.StartAsync();
        await asked.Task.WaitAsync(TimeSpan.FromSeconds(10));
        await supervisor.CheckAgainAsync(); // remembered by the attempt that is running, and the question is shown at once
        Assert.Equal(SetupKind.Checking, supervisor.Setup!.Kind);
        var before = Volatile.Read(ref changes);
        hold.SetResult();
        await starting;
        Assert.Equal(answerIsNone ? SetupKind.Ready : SetupKind.Attention, supervisor.Setup!.Kind);
        Assert.True(Volatile.Read(ref changes) > before, "the result was not published for the person who asked");
        Assert.Equal(1, runner.Asked); // the one question of that attempt answered both
        await supervisor.StopAsync();
    }

    // The helpers' failure is the helpers', not setup's: as on main, the startup line over a window that still works. A person who asked for the page is told once, in the
    // helpers' own words, with nothing to download.
    [Theory]
    [InlineData(false)]
    [InlineData(true)]
    public async Task AFailedLaunchIsTheHelpersFailureNotSetups(bool gateNotFree)
    {
        using var rig = new Rig(gateNotFree ? new SemaphoreSlim(0, 1) : null, TimeSpan.FromMilliseconds(1), (0, None));
        rig.Launcher.Fail = !gateNotFree;
        var published = new System.Collections.Concurrent.ConcurrentQueue<SetupState>();
        rig.Supervisor.Changed += () => { if (rig.Supervisor.Setup is { } now) published.Enqueue(now); };
        await rig.Supervisor.StartAsync();
        Assert.Equal(Startup.Failed, rig.Supervisor.Startup);
        Assert.Equal("Agent Queue could not prepare to start its helpers.", rig.Supervisor.Message);
        Assert.All(published, state => Assert.False(state.ShowsPage(asked: false, visible: false), $"a page nobody asked for: {state.Kind}"));
        // The next try, at the restart pace, publishes nothing: no flip, nothing told again.
        var count = published.Count;
        await Eventually(() => rig.Delays.Any(d => d != HelperSupervisor.SetupPoll), "the wait for the next try");
        rig.Retry();
        await Eventually(() => rig.Delays.Count(d => d != HelperSupervisor.SetupPoll) >= 2, "the second wait for the next try");
        Assert.Equal(count, published.Count);
        // A person who asked for the page is told, in the helpers' words.
        await rig.Supervisor.CheckAgainAsync();
        Assert.Equal(SetupKind.NotStarted, rig.Supervisor.Setup!.Kind);
        Assert.Equal("Agent Queue could not prepare to start its helpers.", rig.Supervisor.Setup.Message);
        Assert.DoesNotContain(published, state => state.Kind == SetupKind.Unavailable);
    }

    // A press of Check again on the page for a build that is missing or differs is shown and answered, though the result is the one already there.
    [Theory]
    [InlineData("not a number", SetupKind.Unavailable)]
    [InlineData("8\n", SetupKind.Mismatch)]
    public async Task CheckAgainOnTheBuildPageShowsTheQuestionAndTellsTheResult(string build, SetupKind kind)
    {
        var runner = new ScriptedRunner((0, None));
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, new Launcher(), new BuildOf(runner, build), delay: (_, token) => Task.Delay(Timeout.Infinite, token),
            setup: new SetupCheck(runner, "agent-heavy.exe").AskAsync, launchGate: new SemaphoreSlim(1, 1));
        await supervisor.StartAsync();
        var first = supervisor.Setup!;
        Assert.Equal(kind, first.Kind);
        var seen = new System.Collections.Concurrent.ConcurrentQueue<SetupState>();
        supervisor.Changed += () => { if (supervisor.Setup is { } now) seen.Enqueue(now); };
        await supervisor.CheckAgainAsync();
        // The question, then the result (the startup line changes in between, which says the same state again).
        var kinds = new List<SetupKind>();
        foreach (var state in seen)
        {
            if (kinds.Count == 0 || kinds[^1] != state.Kind) kinds.Add(state.Kind);
        }
        Assert.Equal([SetupKind.Checking, kind], kinds);
        Assert.Same(first, supervisor.Setup);
        await supervisor.StopAsync();
    }

    [Fact]
    public async Task AProcessThatCannotBeEndedIsACheckThatCouldNotAnswer()
    {
        // Check again with the helpers running asks outside an attempt: an error from ending a stuck question must not escape to the window's thread and end the app.
        var calls = 0;
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, new Launcher(), new ScriptedRunner((0, None)), setup: _ =>
            Interlocked.Increment(ref calls) == 1 ? Task.FromResult(SetupState.Ready) : throw new System.ComponentModel.Win32Exception("Access is denied"), launchGate: new SemaphoreSlim(1, 1));
        await supervisor.StartAsync();
        await supervisor.CheckAgainAsync();
        Assert.Equal(SetupKind.Unavailable, supervisor.Setup!.Kind);
        await supervisor.StopAsync();
    }

    [Fact]
    public async Task AHelperCrashChangesTheStartupLineAndNothingElse()
    {
        using var rig = new Rig((0, None));
        await rig.Supervisor.StartAsync();
        var ready = rig.Supervisor.Setup!;
        var published = new System.Collections.Concurrent.ConcurrentQueue<SetupState>();
        rig.Supervisor.Changed += () => { if (rig.Supervisor.Setup is { } now && !ReferenceEquals(now, ready)) published.Enqueue(now); };
        rig.Launcher.Launched[0].Kill(); // supervise ends, as when it crashes
        await Eventually(() => rig.Supervisor.Message.Contains("Restarting", StringComparison.Ordinal), "the line that says the helpers are restarting");
        rig.Retry();
        await Eventually(() => rig.Launcher.Launched.Count == 2, "the second start");
        Assert.Empty(published); // no page state of its own, now or when the helpers start again
        Assert.Same(ready, rig.Supervisor.Setup);
    }

    [Fact]
    public async Task OnceTheRefusalClearsTheStartupLineSaysWhatIsUnderWay()
    {
        using var rig = new Rig((0, Ask), (0, None));
        await rig.Supervisor.StartAsync();
        Assert.StartsWith("Setup needs attention", rig.Supervisor.Message, StringComparison.Ordinal);
        rig.Retry();
        await rig.Launcher.FirstLaunch.Task.WaitAsync(TimeSpan.FromSeconds(10));
        await Eventually(() => rig.Supervisor.Setup!.Kind == SetupKind.Ready, "the all-clear");
        Assert.Equal((Startup.Starting, "Starting…"), (rig.Supervisor.Startup, rig.Supervisor.Message));
    }

    [Fact]
    public async Task CheckAgainWhileTheHelpersRunEndsOnQuit()
    {
        var launcher = new Launcher();
        var asking = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var runner = new ScriptedRunner((0, None));
        var question = 0;
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, runner, setup: async token =>
        {
            if (Interlocked.Increment(ref question) == 1) return SetupState.Ready; // the start
            asking.SetResult();
            await Task.Delay(Timeout.Infinite, token); // a question that never answers
            return SetupState.Ready;
        }, launchGate: new SemaphoreSlim(1, 1));
        await supervisor.StartAsync();
        var checking = supervisor.CheckAgainAsync();
        await asking.Task.WaitAsync(TimeSpan.FromSeconds(10));
        _ = await supervisor.StopAsync();
        await checking.WaitAsync(TimeSpan.FromSeconds(10)); // ends with Quit, not with its own 20 seconds
    }

    [Fact]
    public async Task ARunWithNoSetupCheckStartsAsBefore()
    {
        var launcher = new Launcher();
        var runner = new ScriptedRunner((0, None));
        await using var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, runner, launchGate: new SemaphoreSlim(1, 1));
        await supervisor.StartAsync();
        Assert.Equal(["version --build"], runner.Calls);
        Assert.Single(launcher.Launched);
        Assert.Null(supervisor.Setup);
    }

    [Theory]
    [InlineData(SetupKind.Attention, false, false, true)]
    [InlineData(SetupKind.Stalled, false, false, true)]
    [InlineData(SetupKind.Unavailable, false, false, true)]
    [InlineData(SetupKind.Mismatch, false, false, true)]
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
    public void ARequirementPutDownWithDoneStaysDownWhenTheHelpersCrash()
    {
        // A crash of the helpers is not a setup outcome: it changes the startup line and nothing else, so it does not open a page that was put down, with the old answer.
        var page = new SetupPageState();
        var needs = Needs();
        Assert.True(page.Update(needs));
        page.Dismiss(needs);
        Assert.False(page.Update(needs));
        // What brings it back is an attempt that setup refuses for it, which publishes it as blocking.
        Assert.True(page.Update(needs with { Blocking = true }));
    }

    [Theory]
    [InlineData(SetupKind.Ready, false, false)]
    [InlineData(SetupKind.Ready, true, true)]
    [InlineData(SetupKind.Attention, false, true)]
    [InlineData(SetupKind.Attention, true, true)]
    [InlineData(SetupKind.Stalled, false, true)]
    [InlineData(SetupKind.Unavailable, false, true)]
    [InlineData(SetupKind.Unavailable, true, true)]
    [InlineData(SetupKind.Mismatch, false, true)]
    [InlineData(SetupKind.Mismatch, true, true)]
    public void EveryOutcomeReplacesTheQuestionOnThePage(SetupKind outcome, bool setupAsked, bool shown)
    {
        // With --setup the page begins on the question; whatever the attempt ends in is what the page then shows, and without it nothing but a refusal is ever shown.
        var page = new SetupPageState();
        if (setupAsked) page.Request();
        Assert.Equal(setupAsked, page.Update(SetupState.Checking));
        Assert.Equal(shown, page.Update(new SetupState(outcome, "m", [])));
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

    // ---- the keyboard on arrival

    [Fact]
    public void AWishThatArrivesBeforeTheWindowIsActiveIsGrantedOnceItIsAndOnlyOnce()
    {
        // The losing order: the page asks for the keyboard, then the window activates (and the framework puts focus on the title bar), then the page is laid out.
        var wish = new FocusWish();
        var gave = 0;
        bool Give() { gave++; return true; }
        wish.Wish();
        wish.Try(FocusHolder.Default, Give);
        Assert.True(wish.Pending);
        Assert.Equal("pending: the window is not active", wish.State);
        wish.WindowActive = true;
        wish.Try(FocusHolder.Default, Give);
        Assert.Equal("pending: the page is not laid out", wish.State);
        wish.PageReady = true;
        wish.Try(FocusHolder.Default, Give);
        Assert.False(wish.Pending);
        Assert.Equal("given", wish.State);
        Assert.True(wish.Settled.IsCompleted);
        wish.Try(FocusHolder.Default, Give); // exactly once per arrival: a later event does not take it back
        Assert.Equal(1, gave);
    }

    [Fact]
    public void AWishNeverTakesTheKeyboardFromWhereThePersonPutIt()
    {
        var wish = new FocusWish { WindowActive = true, PageReady = true };
        wish.Wish();
        wish.Try(FocusHolder.Other, () => throw new InvalidOperationException("the keyboard was taken"));
        Assert.False(wish.Pending);
        Assert.Equal("dropped: the keyboard was moved elsewhere", wish.State);
        // A page that already has it needs nothing given.
        wish.Wish();
        wish.Try(FocusHolder.Page, () => throw new InvalidOperationException("the keyboard was taken"));
        Assert.Equal("given", wish.State);
    }

    [Theory]
    [InlineData(false, false, false, false, FocusHolder.Default)] // nothing has it
    [InlineData(true, false, true, false, FocusHolder.Default)]   // the title bar, where it starts
    [InlineData(true, true, false, false, FocusHolder.Page)]
    [InlineData(true, false, false, true, FocusHolder.Default)]   // an element of the navigation view, the startup bar or the hint, which the page hid as it arrived
    [InlineData(true, false, false, false, FocusHolder.Other)]    // somewhere in what is shown: where a person put it
    public void TheKeyboardIsWhereItStartsInAnythingThePageHid(bool anyElement, bool inPage, bool inTitleBar, bool hiddenAncestor, FocusHolder expected) =>
        Assert.Equal(expected, FocusWish.Classify(anyElement, inPage, inTitleBar, hiddenAncestor));

    [Fact]
    public void AControlThatCannotTakeTheKeyboardYetIsAskedAgainAtTheNextEvent()
    {
        var wish = new FocusWish { WindowActive = true, PageReady = true };
        var ready = false;
        wish.Wish();
        wish.Try(FocusHolder.Default, () => ready);
        Assert.Equal("pending: the control could not take it", wish.State);
        ready = true;
        wish.Try(FocusHolder.Default, () => ready);
        Assert.Equal("given", wish.State);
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
            // Go names a file by where it really is; the app's folder may be spelled through a junction. The name decides, and the app's own folder is what is shown.
            Assert.Equal(Path.Combine(directory, name), InstalledProgram.Expected(Path.Combine(Path.GetTempPath(), "Real place", "Programs", "Agent Queue", name), directory));
        }
        string[] refused =
        [
            "", "agent-heavy.exe", @"\\host\share\agent-heavy.exe", "//host/share/agent-heavy.exe",
            Path.Combine(directory, "notes.txt"), Path.Combine(directory, "agent-heavy.exe.old"), Path.Combine(directory, "agent-heavy.old-7f3a.exe"),
            directory, Path.Combine(directory, "agent-heavy.exe\"") + "\"",
        ];
        foreach (var path in refused) Assert.Null(InstalledProgram.Expected(path, directory));
    }
}
