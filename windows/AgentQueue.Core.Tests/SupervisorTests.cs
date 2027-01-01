using System.Text.Json;
using System.Threading.Channels;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Supervision;

namespace AgentQueue.Core.Tests;

[Collection(LaunchGateTests.Collection)]
public sealed class SupervisorTests
{
    private sealed class FakeSession : ISuperviseSession
    {
        private readonly Channel<string?> lines = Channel.CreateUnbounded<string?>();
        private readonly TaskCompletionSource<int> exited = new(TaskCreationOptions.RunContinuationsAsynchronously);

        public List<string> Sent { get; } = [];
        public bool Killed { get; private set; }
        /// <summary>A stop that supervise is still working on: it ends when the test says.</summary>
        public bool HoldsStop { get; set; }
        public TextReader Output { get; }
        public int ProcessId => 100;
        public bool Confined => true;
        public Task<int> Exited => exited.Task;

        public FakeSession() => Output = new ChannelReader(lines.Reader);

        public void Emit(string line) => lines.Writer.TryWrite(line);

        public void End(int code)
        {
            lines.Writer.TryComplete();
            exited.TrySetResult(code);
        }

        public Task SendAsync(string line)
        {
            Sent.Add(line);
            if (line == SuperviseProtocol.Command.Stop && !HoldsStop) End(0); // a graceful stop ends supervise
            return Task.CompletedTask;
        }

        public void Kill()
        {
            Killed = true;
            End(-1);
        }

        public ValueTask DisposeAsync() => ValueTask.CompletedTask;

        private sealed class ChannelReader(System.Threading.Channels.ChannelReader<string?> reader) : TextReader
        {
            public override async Task<string?> ReadLineAsync() => await reader.WaitToReadAsync() && reader.TryRead(out var line) ? line : null;
        }
    }

    private sealed class FakeLauncher : ISuperviseLauncher
    {
        public List<FakeSession> Launched { get; } = [];
        public ISuperviseSession Launch(string executable)
        {
            var session = new FakeSession();
            Launched.Add(session);
            return session;
        }
    }

    private sealed class BuildRunner(string? output, int exit = 0) : IProcessRunner
    {
        public Task<ProcessResult> RunAsync(string executable, IReadOnlyList<string> arguments, string? input, TimeSpan timeout, CancellationToken cancellation) =>
            output is null ? throw new ClientException("no controller") : Task.FromResult(new ProcessResult(exit, output));
    }

    private static IReadOnlyList<string> Fixture()
    {
        using var document = JsonDocument.Parse(Repository.Fixture("supervise-status.json"));
        return [.. document.RootElement.EnumerateArray().Select(e => e.GetRawText())];
    }

    private static async Task<T> Eventually<T>(Func<T?> read) where T : class
    {
        // Condition-based: the reader thread publishes state, and the loop yields until it does.
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(10));
        while (read() is not { } value)
        {
            timeout.Token.ThrowIfCancellationRequested();
            await Task.Yield();
        }
        return read()!;
    }

    private static HelperSupervisor Supervisor(FakeLauncher launcher, string? build = "7\n", int own = 7) => new("C:\\Agent Queue", own, launcher, new BuildRunner(build));

    [Fact]
    public void EveryLineGoWritesParsesStrictly()
    {
        var lines = Fixture().Select(SuperviseProtocol.ParseLine).ToList();
        Assert.Equal(12, lines.Count);
        Assert.Equal(4242, lines[2].Pid);
        Assert.Equal("waiting-to-restart", lines[4].Phase);
        Assert.StartsWith("agent-remote.exe on disk is build 7", lines[5].Reason, StringComparison.Ordinal);
    }

    [Theory]
    [InlineData("{\"type\":\"helper\",\"helper\":\"queue\",\"phase\":\"running\"}")]
    [InlineData("{\"type\":\"helper\",\"helper\":\"queue\",\"phase\":\"starting\",\"pid\":3}")]
    [InlineData("{\"type\":\"helper\",\"helper\":\"nobody\",\"phase\":\"starting\"}")]
    [InlineData("{\"type\":\"helper\",\"helper\":\"queue\",\"phase\":\"sleeping\"}")]
    [InlineData("{\"type\":\"startup\",\"state\":\"warm\"}")]
    [InlineData("{\"type\":\"weather\"}")]
    [InlineData("{\"type\":\"stopped\",\"extra\":1}")]
    [InlineData("{\"type\":\"helper\",\"helper\":\"queue\",\"phase\":\"running\",\"pid\":0}")]
    [InlineData("not json")]
    public void ALineOutsideTheContractIsRefused(string line) => Assert.Throws<ContractException>(() => SuperviseProtocol.ParseLine(line));

    [Fact]
    public void CommandsAreTheJsonLinesSuperviseReads()
    {
        Assert.Equal("{\"command\":\"retry\"}\n", SuperviseProtocol.Command.Retry);
        Assert.Equal("{\"command\":\"phone-access\",\"enabled\":true}\n", SuperviseProtocol.Command.PhoneAccess(true));
        Assert.Equal("{\"command\":\"phone-access\",\"enabled\":false}\n", SuperviseProtocol.Command.PhoneAccess(false));
    }

    [Theory]
    [InlineData("7\n", 7, null)]
    [InlineData("0\n", 0, null)]
    public void MatchingBuildsMayStart(string output, int own, string? refusal) => Assert.Equal(refusal, BuildPin.Refusal(BuildPin.ParseOutput(output), own));

    [Fact]
    public void ADifferentOrUnreadableBuildIsRefusedInTheMacsWords()
    {
        Assert.Equal("The helpers on disk are build 8 but this app is build 7. Quit and reopen Agent Queue so the update can finish.", BuildPin.Refusal(8, 7));
        Assert.StartsWith("The build of the helpers on disk cannot be read", BuildPin.Refusal(null, 7), StringComparison.Ordinal);
        Assert.Null(BuildPin.ParseOutput("seven"));
        Assert.Equal(0, BuildPin.Parse("-3"));
        Assert.Equal(412, BuildPin.Parse(" 412 "));
    }

    [Fact]
    public async Task ARefusedBuildNeverLaunches()
    {
        var launcher = new FakeLauncher();
        await using var supervisor = Supervisor(launcher, build: "8\n");
        await supervisor.StartAsync();
        Assert.Empty(launcher.Launched);
        Assert.Equal(Startup.Failed, supervisor.Startup);
        Assert.Contains("build 8 but this app is build 7", supervisor.Message, StringComparison.Ordinal);
        var unreadable = Supervisor(launcher, build: null);
        await unreadable.StartAsync();
        Assert.Empty(launcher.Launched);
        Assert.Equal(Startup.Failed, unreadable.Startup);
    }

    [Fact]
    public async Task StartupStatesFollowTheStatusChannel()
    {
        var launcher = new FakeLauncher();
        await using var supervisor = Supervisor(launcher);
        await supervisor.StartAsync();
        Assert.Equal(Startup.Starting, supervisor.Startup);
        Assert.Equal("Starting…", supervisor.Message);
        var session = Assert.Single(launcher.Launched);
        var lines = Fixture();
        session.Emit(lines[1]);
        session.Emit(lines[2]);
        session.Emit(lines[8]); // startup ready
        await Eventually(() => supervisor.Startup == Startup.Ready ? supervisor : null);
        Assert.Equal(new HelperState("running", 4242, null), supervisor.Helpers["queue"]);
        session.Emit(lines[9]); // startup failed
        await Eventually(() => supervisor.Startup == Startup.Failed ? supervisor : null);
        Assert.Equal("The queue could not start.", supervisor.Message);
    }

    [Fact]
    public async Task ARetryIsSentToARunningSuperviseAndRelaunchesAfterItEnded()
    {
        var launcher = new FakeLauncher();
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new BuildRunner("7\n"), delay: (_, token) => Task.Delay(Timeout.Infinite, token));
        await supervisor.StartAsync();
        var first = launcher.Launched[0];
        first.Emit(Fixture()[9]);
        await Eventually(() => supervisor.Startup == Startup.Failed ? supervisor : null);
        await supervisor.RetryAsync();
        Assert.Contains(SuperviseProtocol.Command.Retry, first.Sent);
        first.End(1); // supervise dies
        await Eventually(() => supervisor.Message.Contains("Restarting them", StringComparison.Ordinal) ? supervisor : null);
        await supervisor.RetryAsync(); // ends the wait before the automatic restart
        Assert.Equal(2, launcher.Launched.Count);
    }

    [Fact]
    public async Task ALineOutsideTheContractFailsVisiblyAndEndsSupervise()
    {
        var launcher = new FakeLauncher();
        await using var supervisor = Supervisor(launcher);
        await supervisor.StartAsync();
        launcher.Launched[0].Emit("{\"type\":\"startup\",\"state\":\"warm\"}");
        await Eventually(() => supervisor.Startup == Startup.Failed ? supervisor : null);
        Assert.Contains("does not understand", supervisor.Message, StringComparison.Ordinal);
        Assert.True(launcher.Launched[0].Killed);
    }

    [Fact]
    public async Task AGracefulStopSendsStopAndLeavesNoFailure()
    {
        var launcher = new FakeLauncher();
        await using var supervisor = Supervisor(launcher);
        await supervisor.StartAsync();
        await supervisor.StopAsync();
        Assert.Equal([SuperviseProtocol.Command.Stop], launcher.Launched[0].Sent);
        Assert.False(launcher.Launched[0].Killed);
        await Eventually(() => supervisor.Startup == Startup.NotStarted ? supervisor : null);
    }

    [Fact]
    public async Task StopWaitingIsOfferedOnlyWhileAStopWaitsForAHelperAndSendsGosLine()
    {
        const string Stopping = "{\"type\":\"helper\",\"helper\":\"remote\",\"phase\":\"stopping\"}";
        var launcher = new FakeLauncher();
        await using var supervisor = Supervisor(launcher);
        await supervisor.StartAsync();
        var session = launcher.Launched[0];
        // The phone service alone stops when phone access is turned off; Go refuses stop-waiting then, so it is not offered.
        session.Emit(Stopping);
        await Eventually(() => supervisor.Helpers.ContainsKey("remote") ? supervisor : null);
        Assert.False(supervisor.CanStopWaiting);

        session.HoldsStop = true;
        var stop = supervisor.StopAsync(TimeSpan.FromMinutes(1));
        Assert.True(supervisor.CanStopWaiting);
        await supervisor.StopWaitingAsync();
        Assert.Equal([SuperviseProtocol.Command.Stop, "{\"command\":\"stop-waiting\"}\n"], session.Sent);
        session.Emit("{\"type\":\"helper\",\"helper\":\"remote\",\"phase\":\"stopped\"}");
        await Eventually(() => supervisor.CanStopWaiting ? null : supervisor);
        session.End(0);
        Assert.Equal(StopOutcome.Graceful, await stop);
        Assert.False(supervisor.CanStopWaiting);
    }

    [Fact]
    public async Task AStopThatIsNotAnsweredEndsSuperviseByForce()
    {
        var stubborn = new StubbornSession(); // ignores `stop` and only ends through Kill
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, new SingleLauncher(stubborn), new BuildRunner("7\n"));
        await supervisor.StartAsync();
        await supervisor.StopAsync(TimeSpan.FromMilliseconds(50));
        Assert.True(stubborn.Killed);
    }

    // A queue job's worker inherited supervise's output pipe and left its job: the pipe stays open after supervise ends.
    private sealed class OpenPipeSession : ISuperviseSession
    {
        private readonly TaskCompletionSource<int> exited = new(TaskCreationOptions.RunContinuationsAsynchronously);
        public int Disposals { get; private set; }
        public TextReader Output { get; } = new NeverEndingReader();
        public int ProcessId => 300;
        public bool Confined => true;
        public Task<int> Exited => exited.Task;
        public Task SendAsync(string line)
        {
            if (line == SuperviseProtocol.Command.Stop) exited.TrySetResult(0); // supervise stops; the pipe stays open
            return Task.CompletedTask;
        }
        public void Kill() => exited.TrySetResult(-1);
        public ValueTask DisposeAsync()
        {
            Disposals++;
            return ValueTask.CompletedTask;
        }

        private sealed class NeverEndingReader : TextReader
        {
            public override Task<string?> ReadLineAsync() => new TaskCompletionSource<string?>().Task;
        }
    }

    [Fact]
    public async Task ARetryCannotUndoAQuitThatHasBegun()
    {
        var launcher = new FakeLauncher();
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new BuildRunner("7\n"), delay: (_, token) => Task.Delay(Timeout.Infinite, token));
        await supervisor.StartAsync();
        Assert.Equal(StopOutcome.Graceful, await supervisor.StopAsync());
        await supervisor.RetryAsync();
        Assert.Single(launcher.Launched); // no second supervise after Quit
        Assert.NotEqual(Startup.Starting, supervisor.Startup);
    }

    [Fact]
    public async Task AStopSaysWhetherItWasGracefulOrForced()
    {
        var launcher = new FakeLauncher();
        var graceful = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new BuildRunner("7\n"));
        Assert.Equal(StopOutcome.NotRunning, await graceful.StopAsync());
        var stubborn = new HelperSupervisor("C:\\Agent Queue", 7, new SingleLauncher(new StubbornSession()), new BuildRunner("7\n"));
        await stubborn.StartAsync();
        Assert.Equal(StopOutcome.Forced, await stubborn.StopAsync(TimeSpan.FromMilliseconds(20)));
    }

    // The bound is parity with the Mac's drain. It is not what ends a Quit: that is the process handle's exit.
    [Fact]
    public async Task AStopFinishesEvenWhenASurvivingWorkerKeepsTheStatusPipeOpen()
    {
        var session = new OpenPipeSession();
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, new SingleLauncher(session), new BuildRunner("7\n"), exitDrain: TimeSpan.FromMilliseconds(50));
        await supervisor.StartAsync();
        await supervisor.StopAsync().WaitAsync(TimeSpan.FromSeconds(10)); // would hang on the open pipe without the bounded drain
        await Eventually(() => session.Disposals == 1 ? session : null);
    }

    private sealed class SingleLauncher(ISuperviseSession session) : ISuperviseLauncher
    {
        public ISuperviseSession Launch(string executable) => session;
    }

    private sealed class StubbornSession : ISuperviseSession
    {
        private readonly TaskCompletionSource<int> exited = new(TaskCreationOptions.RunContinuationsAsynchronously);
        public bool Killed => Kills > 0;
        public int Kills { get; private set; }
        public int Disposals { get; private set; }
        public TextReader Output { get; } = new StringReader("");
        public int ProcessId => 200;
        public bool Confined => true;
        public Task<int> Exited => exited.Task;
        public Task SendAsync(string line) => Task.CompletedTask;
        public void Kill()
        {
            Kills++;
            exited.TrySetResult(-1);
        }
        public ValueTask DisposeAsync()
        {
            Disposals++;
            return ValueTask.CompletedTask;
        }
    }

    private sealed class Clock
    {
        public DateTimeOffset Now { get; set; } = new(2026, 12, 19, 12, 0, 0, TimeSpan.Zero);
        public List<Pending> Delays { get; } = [];

        public sealed record Pending(TimeSpan Wait, TaskCompletionSource Release);

        public Task Delay(TimeSpan wait, CancellationToken cancellation)
        {
            var release = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
            cancellation.Register(() => release.TrySetCanceled(cancellation));
            lock (Delays) Delays.Add(new Pending(wait, release));
            return release.Task;
        }
    }

    [Fact]
    public async Task SuperviseThatDiedIsRestartedAtTheThrottlesPaceWithTheMacsSentence()
    {
        var launcher = new FakeLauncher();
        var clock = new Clock();
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new BuildRunner("7\n"), () => clock.Now, clock.Delay);
        await supervisor.StartAsync();
        clock.Now += TimeSpan.FromSeconds(4); // it ran four seconds
        launcher.Launched[0].End(1);
        await Eventually(() => supervisor.Message == "Agent Queue's helpers stopped unexpectedly. Restarting them." ? supervisor : null);
        var pending = await Eventually(() => { lock (clock.Delays) return clock.Delays.Count == 1 ? clock.Delays[0] : null; });
        Assert.Equal(TimeSpan.FromSeconds(6), pending.Wait); // ten seconds measured from its start, not from its exit
        pending.Release.SetResult();
        await Eventually(() => launcher.Launched.Count == 2 ? launcher : null);
        await supervisor.StopAsync();
    }

    [Fact]
    public async Task AnUnreadableBuildIsTriedAgainButADifferentOneIsNot()
    {
        var clock = new Clock();
        var launcher = new FakeLauncher();
        var unreadable = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new BuildRunner(null), () => clock.Now, clock.Delay);
        await unreadable.StartAsync();
        Assert.Equal("The build of the helpers on disk cannot be read, so they were not started. Trying again.", unreadable.Message);
        await Eventually(() => { lock (clock.Delays) return clock.Delays.Count == 1 ? clock.Delays : null; });
        var mismatch = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new BuildRunner("8\n"), () => clock.Now, clock.Delay);
        await mismatch.StartAsync();
        Assert.Equal(Startup.Failed, mismatch.Startup);
        lock (clock.Delays) Assert.Single(clock.Delays); // only the unreadable one waits for another try
        await unreadable.StopAsync();
    }

    [Fact]
    public async Task AMissingHelperIsPutBackBeforeEveryAttemptAndAFailureIsSaid()
    {
        var clock = new Clock();
        var attempts = 0;
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, new FakeLauncher(), new BuildRunner(null), () => clock.Now, clock.Delay,
            prepare: () => ++attempts == 1 ? "Could not put agent-heavy.old-1.exe back as agent-heavy.exe: access denied" : null);
        await supervisor.StartAsync();
        Assert.Equal(1, attempts);
        Assert.Equal("Could not put agent-heavy.old-1.exe back as agent-heavy.exe: access denied", supervisor.Diagnostic);
        await Eventually(() => { lock (clock.Delays) return clock.Delays.Count == 1 ? clock.Delays : null; });
        await supervisor.RetryAsync();
        Assert.Equal(2, attempts); // tried again before the second attempt, not once at launch
        Assert.Equal("", supervisor.Diagnostic); // the second attempt had nothing to say, so the first one's reason is gone
        await supervisor.StopAsync();
    }

    [Fact]
    public async Task AHelperThatCouldNotBePutBackIsSaidWhileSuperviseRunsAndRetriedWithRetry()
    {
        // agent-remote is missing and cannot be put back at launch: the build of agent-heavy reads fine, so supervise runs.
        var launcher = new FakeLauncher();
        var attempts = 0;
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new BuildRunner("7\n"), delay: (_, token) => Task.Delay(Timeout.Infinite, token),
            prepare: () => ++attempts == 1 ? "Could not put agent-remote.old-1.exe back as agent-remote.exe: access denied" : null);
        await supervisor.StartAsync();
        Assert.Single(launcher.Launched);
        Assert.Equal("Could not put agent-remote.old-1.exe back as agent-remote.exe: access denied", supervisor.Diagnostic);
        await supervisor.RetryAsync(); // supervise is running: the restore runs again before Retry is sent
        Assert.Equal(2, attempts);
        Assert.Contains(SuperviseProtocol.Command.Retry, launcher.Launched[0].Sent);
        Assert.Equal("", supervisor.Diagnostic);
        await supervisor.StopAsync();
    }

    [Fact]
    public void TheFirstRestoreIsNotSkippedWhenAnInstallerHoldsTheLockAndTheCleanupRunsOnce()
    {
        var directory = Directory.CreateTempSubdirectory("agent-queue-keeper").FullName;
        var name = @"Local\AgentQueue.Test." + Guid.NewGuid().ToString("N");
        try
        {
            File.WriteAllText(Path.Combine(directory, "agent-remote.exe"), "current");
            File.WriteAllText(Path.Combine(directory, "agent-heavy.old-2026122010000000002.exe"), "newest");
            File.WriteAllText(Path.Combine(directory, "agent-remote.old-2026122010000000003.exe"), "leftover");
            var keeper = new ImageKeeper(directory, name);

            using var held = new ManualResetEventSlim();
            using var release = new ManualResetEventSlim();
            var installer = new Thread(() =>
            {
                using var mutex = new Mutex(false, name);
                mutex.WaitOne();
                held.Set();
                release.Wait();
                mutex.ReleaseMutex();
            });
            installer.Start();
            try
            {
                held.Wait();
                // The installer is inside: nothing moves or goes, and the missing helper is said, not hidden.
                Assert.Contains("agent-heavy.exe is missing and the installer lock is held", keeper.Prepare(), StringComparison.Ordinal);
                Assert.False(File.Exists(Path.Combine(directory, "agent-heavy.exe")));
                Assert.Equal(2, OldImages.Find(directory).Count);
            }
            finally
            {
                release.Set(); // an assert above must not leave the installer thread waiting for ever
                installer.Join();
            }

            Assert.Null(keeper.Prepare()); // the lock is free: restored, and the leftover goes in the same call
            Assert.Equal("newest", File.ReadAllText(Path.Combine(directory, "agent-heavy.exe")));
            Assert.Empty(OldImages.Find(directory));
            File.WriteAllText(Path.Combine(directory, "agent-remote.old-2026122011000000009.exe"), "later leftover");
            Assert.Null(keeper.Prepare());
            Assert.Single(OldImages.Find(directory)); // the cleanup ran once, at the first call only
        }
        finally
        {
            Directory.Delete(directory, recursive: true);
        }
    }

    [Fact]
    public void CleanNeverMovesAnImageAndKeepsTheOnlyCopyOfAMissingHelper()
    {
        var directory = Directory.CreateTempSubdirectory("agent-queue-clean").FullName;
        try
        {
            File.WriteAllText(Path.Combine(directory, "agent-remote.exe"), "current");
            File.WriteAllText(Path.Combine(directory, "agent-heavy.old-2026121909000000001.exe"), "older");
            File.WriteAllText(Path.Combine(directory, "agent-heavy.old-2026122010000000002.exe"), "newest");
            File.WriteAllText(Path.Combine(directory, "agent-remote.old-2026122010000000003.exe"), "leftover");
            Assert.Equal(2, OldImages.Clean(directory)); // the older heavy image and the remote leftover go
            Assert.False(File.Exists(Path.Combine(directory, "agent-heavy.exe"))); // Clean puts nothing back: Restore does
            Assert.Equal(["agent-heavy.old-2026122010000000002.exe"], OldImages.Find(directory).Select(Path.GetFileName));
        }
        finally
        {
            Directory.Delete(directory, recursive: true);
        }
    }

    [Fact]
    public async Task NothingLaunchesAfterAStopBegan()
    {
        var launcher = new FakeLauncher();
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new GatedRunner());
        var starting = supervisor.StartAsync();
        await supervisor.StopAsync(); // Quit while the build is still being read
        GatedRunner.Release.SetResult(new ProcessResult(0, "7\n"));
        await starting;
        Assert.Empty(launcher.Launched);
        Assert.NotEqual(Startup.Ready, supervisor.Startup);
    }

    private sealed class GatedRunner : IProcessRunner
    {
        public static TaskCompletionSource<ProcessResult> Release { get; } = new(TaskCreationOptions.RunContinuationsAsynchronously);
        public Task<ProcessResult> RunAsync(string executable, IReadOnlyList<string> arguments, string? input, TimeSpan timeout, CancellationToken cancellation) => Release.Task;
    }

    [Fact]
    public async Task AStopTimeoutKillsOnlySuperviseAndTheSessionIsDisposedOnce()
    {
        var stubborn = new StubbornSession();
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, new SingleLauncher(stubborn), new BuildRunner("7\n"));
        await supervisor.StartAsync();
        await Task.WhenAll(supervisor.StopAsync(TimeSpan.FromMilliseconds(30)), supervisor.StopAsync(TimeSpan.FromMilliseconds(30)));
        Assert.Equal(1, stubborn.Kills);
        Assert.Equal(1, stubborn.Disposals);
    }

    [Fact]
    public async Task ALaunchThatCannotBeConfinedFailsVisibly()
    {
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, new ThrowingLauncher(), new BuildRunner("7\n"), delay: (_, token) => Task.Delay(Timeout.Infinite, token));
        await supervisor.StartAsync();
        Assert.Equal(Startup.Failed, supervisor.Startup);
        Assert.Equal("Agent Queue could not prepare to start its helpers.", supervisor.Message);
        Assert.Contains("could not join the app's job", supervisor.Diagnostic, StringComparison.Ordinal);
        await supervisor.StopAsync();
    }

    private sealed class ThrowingLauncher : ISuperviseLauncher
    {
        public ISuperviseSession Launch(string executable) => throw new InvalidOperationException("supervise could not join the app's job.");
    }

    [Theory]
    [InlineData("{\"type\":\"helper\",\"helper\":\"queue\",\"phase\":\"starting\",\"message\":\"x\"}")]
    [InlineData("{\"type\":\"startup\",\"state\":\"ready\",\"pid\":3}")]
    [InlineData("{\"type\":\"stopped\",\"state\":\"ready\"}")]
    [InlineData("{\"type\":\"startup\",\"state\":\"ready\",\"message\":null}")]
    public void MembersThatDoNotBelongToALinesTypeAndNullsAreRefused(string line) => Assert.Throws<ContractException>(() => SuperviseProtocol.ParseLine(line));

    [Fact]
    public void AnImageThatStillRunsIsKeptAndTheRestGo()
    {
        if (!OperatingSystem.IsWindows()) return; // only Windows refuses to delete an open file, which is the case being proved
        var directory = Directory.CreateTempSubdirectory("agent-queue-old").FullName;
        try
        {
            foreach (var current in new[] { "agent-heavy.exe", "agent-remote.exe" }) File.WriteAllText(Path.Combine(directory, current), "current");
            var running = Path.Combine(directory, "agent-heavy.old-run1.exe");
            File.WriteAllText(running, "image");
            File.WriteAllText(Path.Combine(directory, "agent-remote.old-gone.exe"), "image");
            using (new FileStream(running, FileMode.Open, FileAccess.Read, FileShare.Read)) // a running image is open without FILE_SHARE_DELETE
            {
                Assert.Equal(1, OldImages.Clean(directory));
                Assert.True(File.Exists(running));
            }
            Assert.Equal(1, OldImages.Clean(directory)); // once nothing runs it, it goes at the next launch
            Assert.Empty(OldImages.Find(directory));
        }
        finally
        {
            Directory.Delete(directory, recursive: true);
        }
    }

    [Fact]
    public void NoImageIsCleanedWhileAnInstallerHoldsItsMutex()
    {
        var name = @"Local\AgentQueue.Test." + Guid.NewGuid().ToString("N");
        Assert.StartsWith(@"Local\", InstallerLock.Name, StringComparison.Ordinal);
        var ran = false;
        Assert.True(InstallerLock.Run(() => ran = true, name)); // nothing holds it: the work runs
        Assert.True(ran);
        // An installer owns the mutex on its own thread (a mutex belongs to the thread that took it) while the app tries.
        using var held = new ManualResetEventSlim();
        using var release = new ManualResetEventSlim();
        var installer = new Thread(() =>
        {
            using var mutex = new Mutex(false, name);
            mutex.WaitOne();
            held.Set();
            release.Wait();
            mutex.ReleaseMutex();
        });
        installer.Start();
        held.Wait();
        ran = false;
        Assert.False(InstallerLock.Run(() => ran = true, name));
        Assert.False(ran);
        release.Set();
        installer.Join();
        Assert.True(InstallerLock.Run(() => ran = true, name)); // the installer finished: cleanup may run again
    }

    [Fact]
    public void OldImagesAreFoundAndRemovedOnlyWhenUnused()
    {
        var directory = Directory.CreateTempSubdirectory("agent-queue-old").FullName;
        try
        {
            foreach (var name in new[] { "agent-heavy.exe", "agent-remote.exe", "agent-heavy.old-a1b2.exe", "agent-remote.old-9z.exe", "AgentQueue.old-1.exe", "agent-heavy.old-.exe" })
                File.WriteAllText(Path.Combine(directory, name), "");
            Assert.Equal(["agent-heavy.old-a1b2.exe", "agent-remote.old-9z.exe"], OldImages.Find(directory).Select(Path.GetFileName).Order());
            Assert.Equal(2, OldImages.Clean(directory));
            Assert.Equal(4, Directory.GetFiles(directory).Length);
            Assert.Empty(OldImages.Find(directory));
        }
        finally
        {
            Directory.Delete(directory, recursive: true);
        }
    }

    [Fact]
    public void AnInstallerKilledAfterItsRenamesLeavesItsNewestImageToBeRestoredNotDeleted()
    {
        var directory = Directory.CreateTempSubdirectory("agent-queue-killed").FullName;
        try
        {
            // Two updates ago, then the update that was killed: the agent-remote copy never happened either.
            File.WriteAllText(Path.Combine(directory, "agent-heavy.old-2026121909000000001.exe"), "build 1");
            File.WriteAllText(Path.Combine(directory, "agent-heavy.old-2026122010000000002.exe"), "build 2");
            File.WriteAllText(Path.Combine(directory, "agent-remote.old-2026122010000000003.exe"), "remote 2");
            File.WriteAllText(Path.Combine(directory, "AgentQueue.exe"), "app");

            Assert.Equal(2, OldImages.Restore(directory).Images.Count); // a rename only: the older agent-heavy image is still there
            Assert.Equal("build 2", File.ReadAllText(Path.Combine(directory, "agent-heavy.exe")));
            Assert.Single(OldImages.Find(directory));
            Assert.Equal(1, OldImages.Clean(directory)); // only the older agent-heavy goes
            Assert.Equal("build 2", File.ReadAllText(Path.Combine(directory, "agent-heavy.exe")));
            Assert.Equal("remote 2", File.ReadAllText(Path.Combine(directory, "agent-remote.exe")));
            Assert.Empty(OldImages.Find(directory));

            // With every current file present, the old images are plain leftovers again.
            File.WriteAllText(Path.Combine(directory, "agent-heavy.old-1.exe"), "old");
            Assert.Equal(1, OldImages.Clean(directory));
            Assert.True(File.Exists(Path.Combine(directory, "agent-heavy.exe")));
        }
        finally
        {
            Directory.Delete(directory, recursive: true);
        }
    }

    // ---- The launch gate ---------------------------------------------------------------------------------------------------------------

    private static readonly TimeSpan Bound = TimeSpan.FromSeconds(60);

    [Fact]
    public async Task AnAttemptWaitingForAnotherLaunchHoldsNothingTheWindowNeedsAndAStopEndsIt()
    {
        var gate = new SemaphoreSlim(1, 1);
        await gate.WaitAsync();
        var launcher = new FakeLauncher();
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new BuildRunner("7\n"), launchGate: gate);
        var starting = supervisor.StartAsync();
        // Everything the window's thread takes the supervisor's lock for comes back whatever the launch is waiting for: each is read on another thread under a bound, so a call that
        // hangs fails the test and does not hang it.
        await Task.Run(() =>
        {
            _ = supervisor.Helpers;
            _ = supervisor.Lines;
            _ = supervisor.SuperviseProcessId;
            _ = supervisor.SuperviseConfined;
        }).WaitAsync(Bound);
        await supervisor.RetryAsync().WaitAsync(Bound);
        Assert.Equal(StopOutcome.NotRunning, await supervisor.StopAsync().WaitAsync(Bound));
        // The stop ended the wait, and nothing launched, then or when the gate is free again.
        await starting.WaitAsync(Bound);
        gate.Release();
        Assert.Empty(launcher.Launched);
        Assert.Equal(1, gate.CurrentCount);
    }

    [Fact]
    public async Task AWaitThatRunsOutIsAFailedAttemptTriedAgainByRetryAndNeverLeavesTheGateTaken()
    {
        var gate = new SemaphoreSlim(1, 1);
        await gate.WaitAsync();
        var launcher = new FakeLauncher();
        // The throttle's wait never ends here, so the next attempt is the test's Retry.
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new BuildRunner("7\n"), delay: (_, token) => Task.Delay(Timeout.Infinite, token), launchGate: gate, launchWait: TimeSpan.FromMilliseconds(50));
        await supervisor.StartAsync().WaitAsync(Bound);
        Assert.Equal(Startup.Failed, supervisor.Startup);
        Assert.Equal("Another launch has not finished.", supervisor.Diagnostic);
        Assert.Empty(launcher.Launched);
        gate.Release();
        await supervisor.RetryAsync().WaitAsync(Bound);
        Assert.Single(launcher.Launched);
        // The launch released the gate again.
        Assert.Equal(1, gate.CurrentCount);
        await supervisor.StopAsync().WaitAsync(Bound);
    }

    // A start that is held until the test lets it go: what a scanner holding the image does to Process.Start.
    private sealed class HeldLauncher : ISuperviseLauncher
    {
        private readonly TaskCompletionSource release = new(TaskCreationOptions.RunContinuationsAsynchronously);
        private readonly TaskCompletionSource entered = new(TaskCreationOptions.RunContinuationsAsynchronously);
        public List<FakeSession> Launched { get; } = [];
        public Task Entered => entered.Task;
        public bool FailWhenReleased { get; init; }
        public void Release() => release.TrySetResult();

        public ISuperviseSession Launch(string executable)
        {
            var session = new FakeSession();
            lock (Launched) Launched.Add(session);
            entered.TrySetResult();
            release.Task.Wait();
            return FailWhenReleased ? throw new InvalidOperationException("The held start failed.") : session;
        }
    }

    [Fact]
    public async Task ASlowStartHoldsNothingTheWindowNeedsAndNeverBecomesTwoStarts()
    {
        var launcher = new HeldLauncher();
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new BuildRunner("7\n"), delay: (_, token) => Task.Delay(Timeout.Infinite, token));
        var starting = supervisor.StartAsync();
        await launcher.Entered.WaitAsync(Bound);
        // The process is being started. Everything the window's thread takes the supervisor's lock for comes back at once, each read on another thread under a bound, so a call
        // that waits for the start fails the test and does not hang it.
        await Task.Run(() =>
        {
            _ = supervisor.Helpers;
            _ = supervisor.Lines;
            _ = supervisor.SuperviseProcessId;
            _ = supervisor.SuperviseConfined;
        }).WaitAsync(Bound);
        // Retry and Check again while it starts ask for nothing more: there is one start.
        await supervisor.RetryAsync().WaitAsync(Bound);
        await supervisor.CheckAgainAsync().WaitAsync(Bound);
        launcher.Release();
        await starting.WaitAsync(Bound);
        Assert.Single(launcher.Launched);
        Assert.Equal(100, supervisor.SuperviseProcessId);
        Assert.Equal(StopOutcome.Graceful, await supervisor.StopAsync().WaitAsync(Bound));
        Assert.Single(launcher.Launched);
    }

    [Fact]
    public async Task AProcessStartedAsAStopBeginsIsEndedAndNothingIsLeftRunning()
    {
        var launcher = new HeldLauncher();
        var gate = new SemaphoreSlim(1, 1);
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new BuildRunner("7\n"), delay: (_, token) => Task.Delay(Timeout.Infinite, token), launchGate: gate);
        var starting = supervisor.StartAsync();
        await launcher.Entered.WaitAsync(Bound);
        // The stop is begun on another thread under a bound, so a stop that waits for the start fails the test and does not hang it.
        Task<StopOutcome>? stopping = null;
        await Task.Run(() => { stopping = supervisor.StopAsync(); }).WaitAsync(Bound);
        // The stop is not over while the process is still being started: Quit must not leave before that process is ended.
        Assert.False(stopping!.IsCompleted, "the stop did not wait for the start in flight");
        launcher.Release();
        Assert.Equal(StopOutcome.NotRunning, await stopping.WaitAsync(Bound));
        var session = Assert.Single(launcher.Launched);
        Assert.True(session.Killed, "the process that started as the stop began was left running");
        await starting.WaitAsync(Bound);
        Assert.Equal(0, supervisor.SuperviseProcessId);
        Assert.NotEqual(Startup.Ready, supervisor.Startup);
        Assert.Equal(1, gate.CurrentCount);
    }

    [Fact]
    public async Task AQuitThatCannotWaitForAStartThatNeverReturnsStillEndsAndTheLateProcessIsKilled()
    {
        var launcher = new HeldLauncher();
        var gate = new SemaphoreSlim(1, 1);
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new BuildRunner("7\n"), delay: (_, token) => Task.Delay(Timeout.Infinite, token), launchGate: gate);
        var starting = supervisor.StartAsync();
        await launcher.Entered.WaitAsync(Bound);
        // The start does not return while Quit runs: Quit ends at its grace and says nothing was running.
        Assert.Equal(StopOutcome.NotRunning, await Task.Run(() => supervisor.StopAsync(TimeSpan.FromMilliseconds(50))).WaitAsync(Bound));
        Assert.False(starting.IsCompleted);
        // The start returns late: its process is killed and the gate is free again.
        launcher.Release();
        await starting.WaitAsync(Bound);
        Assert.True(Assert.Single(launcher.Launched).Killed, "the process that returned after the stop was left running");
        Assert.Equal(0, supervisor.SuperviseProcessId);
        Assert.Equal(1, gate.CurrentCount);
    }

    [Fact]
    public async Task AStartThatFailsAfterAStopBeganLeavesNothingAndFreesTheGate()
    {
        var launcher = new HeldLauncher { FailWhenReleased = true };
        var gate = new SemaphoreSlim(1, 1);
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new BuildRunner("7\n"), delay: (_, token) => Task.Delay(Timeout.Infinite, token), launchGate: gate);
        var starting = supervisor.StartAsync();
        await launcher.Entered.WaitAsync(Bound);
        Task<StopOutcome>? stopping = null;
        await Task.Run(() => { stopping = supervisor.StopAsync(); }).WaitAsync(Bound);
        launcher.Release();
        Assert.Equal(StopOutcome.NotRunning, await stopping!.WaitAsync(Bound));
        await starting.WaitAsync(Bound);
        Assert.Single(launcher.Launched);
        Assert.Equal(0, supervisor.SuperviseProcessId);
        Assert.NotEqual(Startup.Failed, supervisor.Startup); // a failure after Quit began is not shown
        Assert.Equal(1, gate.CurrentCount);
    }

    [Fact]
    public async Task AStartAfterAStopThatWaitedForAStartIsNotDropped()
    {
        var launcher = new HeldLauncher();
        var supervisor = new HelperSupervisor("C:\\Agent Queue", 7, launcher, new BuildRunner("7\n"), delay: (_, token) => Task.Delay(Timeout.Infinite, token), launchGate: new SemaphoreSlim(1, 1));
        var starting = supervisor.StartAsync();
        await launcher.Entered.WaitAsync(Bound);
        Task<StopOutcome>? stopping = null;
        await Task.Run(() => { stopping = supervisor.StopAsync(); }).WaitAsync(Bound);
        launcher.Release();
        await stopping!.WaitAsync(Bound);
        // The stop is over only when the attempt is, so the start that follows it is a new attempt and not "already attempting".
        await supervisor.StartAsync().WaitAsync(Bound);
        Assert.Equal(2, launcher.Launched.Count);
        Assert.Equal(100, supervisor.SuperviseProcessId);
        await supervisor.StopAsync().WaitAsync(Bound);
    }
}
