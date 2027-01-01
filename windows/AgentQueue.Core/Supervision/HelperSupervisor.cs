using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Supervision;

/// <summary>One running <c>agent-heavy supervise</c>: its status channel, its command channel and its end.</summary>
public interface ISuperviseSession : IAsyncDisposable
{
    /// <summary>The status channel, one JSON object per line, until the process ends.</summary>
    TextReader Output { get; }

    Task SendAsync(string line);

    int ProcessId { get; }

    /// <summary>Whether the process was confined to the app's kill-on-close job, the guard behind the lifeline.</summary>
    bool Confined { get; }

    /// <summary>Completes with the exit code when the process has ended.</summary>
    Task<int> Exited { get; }

    /// <summary>
    /// Ends <c>supervise</c> and the helpers still in its job, now, and nothing else: a queue job's worker has left that
    /// job on purpose and must survive, so this never walks the process tree.
    /// </summary>
    void Kill();
}

/// <summary>Starts <c>supervise</c> under the app: the platform's lifeline and kill-on-close guard live behind this.</summary>
public interface ISuperviseLauncher
{
    /// <summary>Throws when the process cannot be started or confined; the caller reports it.</summary>
    ISuperviseSession Launch(string executable);
}

public enum Startup { NotStarted, Starting, Ready, Failed }

/// <summary>
/// How a stop ended: with nothing running when it began (<see cref="NotRunning"/>, which is also what a stop says when it ended a process that was still being started,
/// or gave up waiting for a start that did not return), after <c>supervise</c> finished its helpers, or by force at the grace.
/// </summary>
public enum StopOutcome { NotRunning, Graceful, Forced }

/// <summary>A helper as <c>supervise</c> last reported it: its phase, its pid while running, and why when it failed.</summary>
public sealed record HelperState(string Phase, int? Pid, string? Reason);

/// <summary>
/// The app's side of <c>agent-heavy supervise</c> (ADR 0014, decision 8), the one helper it starts: it pins the build,
/// launches <c>supervise</c> under a lifeline, reads its status channel strictly and keeps the state the tray and the
/// window show ("Starting…", a failure and its reason, Retry). The restart policy, adoption and logs are Go's; this class
/// restarts only <c>supervise</c> itself, as the Mac does: ten seconds after its previous start when it died or the
/// build could not be read, never for a build that really differs (an update must finish first).
/// </summary>
public sealed class HelperSupervisor : IAsyncDisposable
{
    public static readonly TimeSpan GracefulStop = TimeSpan.FromSeconds(12); // supervise forces helpers after 8 s and gives up 2 s later
    public static readonly TimeSpan Throttle = TimeSpan.FromSeconds(10);

    /// <summary>
    /// How long the status channel is read after <c>supervise</c> has exited, for Mac parity (it bounds its drain the same
    /// way): whatever lines are still in the pipe are read, and the rest is given up. It is a bound, not the fix for a hang:
    /// the exit itself is the process handle's, because standard error is not redirected.
    /// </summary>
    public static readonly TimeSpan ExitDrain = TimeSpan.FromSeconds(2);

    /// <summary>
    /// How often a <c>wait</c> from <c>setup next</c> is asked again, and for how many asks: thirty seconds at most (ADR 0014, the Windows holder
    /// note), after which the wait is a requirement the operator sees (<see cref="SetupKind.Stalled"/>).
    /// </summary>
    public static readonly TimeSpan SetupPoll = TimeSpan.FromSeconds(2);
    public const int SetupPolls = 15;

    private const string Unreadable = "The build of the helpers on disk cannot be read, so they were not started. Trying again.";
    private const string CouldNotPrepare = "Agent Queue could not prepare to start its helpers."; // the Mac's sentence; the cause is in Diagnostic
    private const string Restarting = "Agent Queue's helpers stopped unexpectedly. Restarting them.";

    private readonly TimeSpan exitDrain;
    // Runs before every attempt: puts back a helper an installer left renamed and, once, deletes the old images that remain.
    // It returns why a helper could not be put back, or null.
    private readonly Func<string?>? prepare;
    // Asked before every start of supervise (ADR 0014, decision 6): supervise starts only when Go says there is nothing to do. Null for a run that has no helpers.
    private readonly Func<CancellationToken, Task<SetupState>>? setup;
    // Tells a build that cannot be read because agent-heavy.exe is not there from one that cannot be read for another reason. Null for a run that does not ask.
    private readonly Func<string, bool>? exists;
    private readonly string installDirectory;
    private readonly int ownBuild;
    private readonly ISuperviseLauncher launcher;
    private readonly IProcessRunner runner;
    private readonly Func<DateTimeOffset> now;
    private readonly Func<TimeSpan, CancellationToken, Task> delay;
    // The app's launch gate (see ProcessLaunch): waited for before the supervisor's own lock is taken, never inside it, so the window's thread, which takes that lock for the
    // properties, Retry and Quit, is never kept waiting for another launch.
    private readonly SemaphoreSlim launchGate;
    private readonly TimeSpan launchWait;
    private CancellationTokenSource? attemptCancel;
    private readonly SemaphoreSlim askGate = new(1, 1);
    private SetupState? lastAnswer, stalled;
    private bool setupRefused, personAsked;
    // Ends the questions that are asked outside an attempt (Check again while the helpers run) when Quit comes; an attempt has its own.
    private CancellationTokenSource lifetime = new();
    private readonly object gate = new();
    private readonly Dictionary<string, HelperState> helpers = [];
    private readonly List<string> lines = [];
    private ISuperviseSession? session;
    private Task reading = Task.CompletedTask;
    private CancellationTokenSource? waiting;
    private DateTimeOffset? lastStart;
    private bool wanted, stopping, attempting;
    private Task<StopOutcome>? stop;
    // Completes when the attempt that is starting supervise has put the process in `session` or ended it; null when none is starting.
    private Task? launching;

    public HelperSupervisor(string installDirectory, int ownBuild, ISuperviseLauncher launcher, IProcessRunner runner,
        Func<DateTimeOffset>? now = null, Func<TimeSpan, CancellationToken, Task>? delay = null, TimeSpan? exitDrain = null,
        Func<string?>? prepare = null, Func<CancellationToken, Task<SetupState>>? setup = null, SemaphoreSlim? launchGate = null, TimeSpan? launchWait = null,
        Func<string, bool>? exists = null)
    {
        this.exists = exists;
        this.launchGate = launchGate ?? ProcessLaunch.Gate;
        this.launchWait = launchWait ?? TimeSpan.FromSeconds(10);
        this.prepare = prepare;
        this.setup = setup;
        this.exitDrain = exitDrain ?? ExitDrain;
        this.installDirectory = installDirectory;
        this.ownBuild = ownBuild;
        this.launcher = launcher;
        this.runner = runner;
        this.now = now ?? (() => DateTimeOffset.UtcNow);
        this.delay = delay ?? Task.Delay;
    }

    public Startup Startup { get; private set; } = Startup.NotStarted;

    /// <summary>The last answer of <c>setup next</c>: null until the first question, <see cref="SetupKind.Checking"/> while one is asked.</summary>
    public SetupState? Setup { get; private set; }

    /// <summary>How long the last setup question took, waits included: what a start with a sound install costs before <c>supervise</c> launches.</summary>
    public TimeSpan SetupTook { get; private set; }

    /// <summary>The sentence under Starting and Failed; empty otherwise.</summary>
    public string Message { get; private set; } = "";

    public IReadOnlyDictionary<string, HelperState> Helpers
    {
        get { lock (gate) return new Dictionary<string, HelperState>(helpers); }
    }

    /// <summary>What went wrong when the helpers could not be prepared, for the log and the launch check (the sentence shown is the Mac's).</summary>
    public string Diagnostic { get; private set; } = "";

    /// <summary>The status lines received since the last launch, for diagnosis.</summary>
    public IReadOnlyList<string> Lines
    {
        get { lock (gate) return [.. lines]; }
    }

    /// <summary>The process id of the running <c>supervise</c>, or 0 when none runs.</summary>
    public int SuperviseProcessId
    {
        get { lock (gate) return session?.ProcessId ?? 0; }
    }

    /// <summary>Whether the running <c>supervise</c> is in the app's kill-on-close job.</summary>
    public bool SuperviseConfined
    {
        get { lock (gate) return session?.Confined ?? false; }
    }

    /// <summary>Raised from the reader thread after any state change.</summary>
    public event Action? Changed;

    private string Executable => Path.Combine(installDirectory, "agent-heavy.exe");

    public Task StartAsync(CancellationToken cancellation = default)
    {
        lock (gate)
        {
            wanted = true;
            stopping = false;
            stop = null;
            if (lifetime.IsCancellationRequested) lifetime = new CancellationTokenSource();
        }
        // Off the caller's thread, whatever it is: the restore, the build probe and the question start processes and read files.
        return Task.Run(() => AttemptAsync(cancellation), CancellationToken.None);
    }

    // Puts back a helper an installer left renamed; the reason it could not is returned, never thrown.
    private string? Prepare()
    {
        try
        {
            return prepare?.Invoke();
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            return error.Message;
        }
    }

    // One launch attempt, in this order: put back what an installer renamed, check the build on disk (a mismatch is the clearest thing to say, and an older helper may not
    // know the next question), ask setup, wait for the launch gate, then supervise. Never two at once, never after a stop began. One cancellation, which Quit
    // cancels, covers every wait in it: the build probe, the question, the poll between questions and the gate. byPerson is a press of Check again or Retry.
    //
    // Every way it ends is one outcome that the startup line and the setup page both read: the build missing or unreadable, a build that differs, setup's answer, a launch that
    // failed, a stop, or the helpers started (Refuse and the Ready that setup's own answer is). So no path leaves the page on "Checking…", and a request made while an attempt
    // runs (--setup, Check again) is remembered (personAsked) and answered by that attempt's result, which is then published even when it says what the last one did.
    private async Task AttemptAsync(CancellationToken cancellation, bool byPerson = false)
    {
        CancellationTokenSource? cancel = null;
        var running = false;
        TaskCompletionSource? launched = null; // completed by the last finally, when this attempt is no longer `attempting`
        lock (gate)
        {
            if (!wanted || stopping) return;
            if (session is not null)
            {
                running = byPerson; // supervise started meanwhile: a person's press is then the question of Check again with the helpers running
            }
            else if (attempting)
            {
                if (byPerson)
                {
                    personAsked = true;
                    PublishSetup(SetupState.Checking, force: false); // the person sees the question at once; the attempt that is running answers it
                }
            }
            else
            {
                attempting = true;
                personAsked = false; // this attempt answers what was asked before it began
                waiting?.Cancel();
                waiting = null;
                cancel = attemptCancel = CancellationTokenSource.CreateLinkedTokenSource(cancellation);
                // The question is shown before the build is read, so a press on the page for a missing or differing build is seen at once; an automatic try again of a
                // setup refusal leaves what the person reads as it is, instead of flipping it to "Starting…" every ten seconds.
                if (byPerson) PublishSetup(SetupState.Checking, force: false);
                if (byPerson || !setupRefused) Set(Startup.Starting, "Starting…");
            }
        }
        if (cancel is null)
        {
            if (running) _ = await AskSetupAsync(starting: false, byPerson: true, publish: true, CancellationToken.None).ConfigureAwait(false);
            return;
        }
        var token = cancel.Token;
        try
        {
            var notRestored = Prepare();
            int? onDisk = null;
            try
            {
                var result = await runner.RunAsync(Executable, ["version", "--build"], null, TimeSpan.FromSeconds(10), token).ConfigureAwait(false);
                if (result.ExitCode == 0) onDisk = BuildPin.ParseOutput(result.Output);
            }
            catch (ClientException)
            {
                // A build that cannot be read is the same refusal as an unreadable answer.
            }
            var refusal = BuildPin.Refusal(onDisk, ownBuild);
            if (refusal is not null)
            {
                // An unreadable build (a program missing, quarantined or damaged) is tried again at the throttle's pace and offers the way out, running the installer again; a real
                // mismatch waits for the update to finish (Retry, or the next launch, tries again).
                var unreadable = onDisk is null;
                if (unreadable && exists is { } present && !present(Executable))
                {
                    // Go cannot be asked without agent-heavy.exe, so the page says in its own voice which file is missing and offers Go's two recoveries.
                    var missing = SetupState.MissingFile("agent-heavy.exe", Executable);
                    Refuse(byPerson, missing, SetupWords.TrayAttention(missing.Message), notRestored, retry: true, giveUp: false);
                    return;
                }
                Refuse(byPerson, new SetupState(unreadable ? SetupKind.Unavailable : SetupKind.Mismatch, refusal, [], Blocking: true), refusal, notRestored, retry: unreadable, giveUp: !unreadable);
                return;
            }
            if (setup is not null)
            {
                var state = await AskSetupAsync(starting: true, byPerson, publish: false, token).ConfigureAwait(false);
                if (state is null) return; // a stop began meanwhile
                if (!state.AllowsStart)
                {
                    // supervise does not start, and is asked again at the throttle's pace until Go says there is nothing to do: a requirement the person clears, a wait that
                    // ran out and a check that could not answer all end by themselves, with no press of a button (the Linux app does the same).
                    Refuse(byPerson, state with { Blocking = true }, state.Kind switch
                    {
                        SetupKind.Attention => SetupWords.TrayAttention(state.Message),
                        SetupKind.Stalled => SetupWords.TrayWaiting(state.Message),
                        _ => state.Message,
                    }, notRestored, retry: true, giveUp: false);
                    return;
                }
                lock (gate)
                {
                    if (setupRefused)
                    {
                        setupRefused = false;
                        Set(Startup.Starting, "Starting…"); // the refusal is over: the startup line says what is now under way, not the old refusal
                    }
                }
            }
            // The gate is taken after the questions, never during them: the launches they make wait on it themselves.
            var holding = false;
            switch (await TakeLaunchGateAsync(token).ConfigureAwait(false))
            {
                case GateResult.Ended:
                    return; // a stop began, or this attempt was cancelled, while another launch was finishing: nothing launches
                case GateResult.TimedOut:
                    // Another launch did not finish in time: a failed attempt like any other, tried again at the throttle's pace.
                    RefuseLaunch(byPerson, "Another launch has not finished.");
                    return;
                default:
                    holding = true;
                    break;
            }
            // The process is started outside the supervisor's lock, which the window's thread takes for the properties, Retry and Quit: a slow start (a scanner holding the
            // image) must not freeze the window. Never two at once: this attempt is still `attempting`, and holds the launch gate, until the process is in `session`.
            // Nothing is left running after a stop began: a stop that comes while the process starts finds no session, so it waits for `launched`, and this attempt ends the process
            // it started as it finds the stop.
            launched = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
            ISuperviseSession started;
            var orphan = false;
            try
            {
                lock (gate)
                {
                    lastStart = now();
                    if (!wanted || stopping) return;
                    Diagnostic = notRestored ?? ""; // a helper that could not be put back is still said, though supervise runs
                    launching = launched.Task;
                }
                try
                {
                    started = launcher.Launch(Executable);
                }
                catch (Exception error) when (error is IOException or System.ComponentModel.Win32Exception or InvalidOperationException)
                {
                    // Launching can fail for lack of the job (a failed AssignProcessToJobObject is fatal here: without it only the
                    // lifeline would guard supervise) and is tried again at the throttle's pace.
                    RefuseLaunch(byPerson, error.Message);
                    return;
                }
                lock (gate)
                {
                    if (!wanted || stopping)
                    {
                        orphan = true;
                    }
                    else
                    {
                        session = started;
                        reading = Task.Run(() => ReadAsync(started), CancellationToken.None);
                        // Started: setup's all-clear is published now, and a request that came in meanwhile is answered with it.
                        stalled = null;
                        if (setup is not null) PublishSetup(SetupState.Ready, ConsumePersonAsked() || byPerson);
                    }
                }
                if (orphan)
                {
                    started.Kill();
                    await started.DisposeAsync().ConfigureAwait(false);
                }
            }
            finally
            {
                if (holding) launchGate.Release();
            }
        }
        catch (OperationCanceledException) when (token.IsCancellationRequested)
        {
            // Quit ended the question, the wait between two of them or the wait for the gate: nothing launches.
        }
        catch (Exception error) when (error is System.ComponentModel.Win32Exception or AggregateException or IOException or InvalidOperationException)
        {
            // A process that could not be started or ended (a scanner holding it, say) is a failed attempt like any other, tried again at the throttle's pace.
            var said = SetupWords.CouldNotCheck(error.Message);
            Refuse(byPerson, new SetupState(SetupKind.Unavailable, said, [], Blocking: true), said, error.Message, retry: true, giveUp: false);
        }
        finally
        {
            bool again;
            lock (gate)
            {
                attempting = false;
                if (launched is not null && ReferenceEquals(launching, launched.Task)) launching = null;
                if (ReferenceEquals(attemptCancel, cancel)) attemptCancel = null;
                again = personAsked && wanted && !stopping; // a press that came after this attempt had answered: nobody has read it, so it is asked again
            }
            launched?.TrySetResult(); // a stop that waited for the start is over only now, so a start that follows it is not dropped as "already attempting"
            cancel.Dispose();
            if (again) _ = Task.Run(() => CheckAgainAsync(), CancellationToken.None);
        }
    }

    // An attempt that setup or the build check refuses ends here. The page state, the startup line, the diagnostic and whether the next try is scheduled or the attempt
    // gives up are decided together, and published as blocking (so a requirement that was put down with Done comes back for it, and a crash of the helpers, which is not an
    // attempt that is refused, never brings it back). A person's press, or one remembered, is answered by it.
    private void Refuse(bool byPerson, SetupState page, string startupLine, string? diagnostic, bool retry, bool giveUp)
    {
        lock (gate)
        {
            lastStart = now();
            if (!wanted || stopping) return;
            Diagnostic = diagnostic ?? "";
            setupRefused = true;
            if (giveUp) wanted = false;
            PublishSetup(page, ConsumePersonAsked() || byPerson);
            Set(Startup.Failed, startupLine);
            if (retry) Schedule();
        }
    }

    // The helpers could not be launched (the launch gate was not free, or supervise could not be started): their failure, not setup's, so the startup line says it, as on
    // main, and the page is not opened for it. A page that a requirement put up leaves, once, for setup's all-clear; a person who asked for the page is told in the helpers' words.
    private void RefuseLaunch(bool byPerson, string diagnostic)
    {
        lock (gate)
        {
            lastStart = now();
            if (!wanted || stopping) return;
            Diagnostic = diagnostic;
            setupRefused = false;
            if (ConsumePersonAsked() || byPerson) PublishSetup(new SetupState(SetupKind.NotStarted, CouldNotPrepare, []), force: true);
            else if (Setup is { Kind: SetupKind.Attention or SetupKind.Stalled or SetupKind.Unavailable or SetupKind.Mismatch }) PublishSetup(SetupState.Ready, force: false);
            Set(Startup.Failed, CouldNotPrepare);
            Schedule();
        }
    }

    private bool ConsumePersonAsked()
    {
        lock (gate)
        {
            var asked = personAsked;
            personAsked = false;
            return asked;
        }
    }

    /// <summary>
    /// Asks <c>setup next</c>, one question at a time, and publishes the answer in <see cref="Setup"/>. A <c>wait</c> is asked again every <see cref="SetupPoll"/> up to
    /// <see cref="SetupPolls"/> times, quietly (the startup line and, where the page is up, its note say why); the last one is <see cref="SetupKind.Stalled"/>, and once a wait has
    /// run out it is asked one question per attempt, and stays Stalled while the answer is still a wait, so the page does not flip between two states. The question being asked
    /// is published only for a person who pressed a button, so an automatic try again never flips the page. publish: whether the answer is published here; an attempt
    /// publishes it itself, once it knows how it ends. Null when a stop began.
    /// </summary>
    private async Task<SetupState?> AskSetupAsync(bool starting, bool byPerson, bool publish, CancellationToken cancellation)
    {
        if (setup is null) return SetupState.Ready;
        await askGate.WaitAsync(cancellation).ConfigureAwait(false);
        try
        {
            var clock = System.Diagnostics.Stopwatch.StartNew();
            if (byPerson) PublishSetup(SetupState.Checking, force: false);
            for (var poll = 0; ; poll++)
            {
                // Quit can arrive before the question and while it is asked; nothing starts after it.
                lock (gate)
                {
                    if (stopping) return null;
                }
                SetupState state;
                try
                {
                    state = await setup(cancellation).ConfigureAwait(false);
                }
                catch (Exception error) when (error is System.ComponentModel.Win32Exception or AggregateException or IOException or InvalidOperationException)
                {
                    // A process that could not be started or ended is a check that could not answer, for the attempt and for Check again alike.
                    state = new SetupState(SetupKind.Unavailable, SetupWords.CouldNotCheck(error.Message), []);
                }
                lock (gate)
                {
                    if (stopping) return null;
                }
                if (state.Kind == SetupKind.Waiting)
                {
                    if (stalled is null && poll < SetupPolls)
                    {
                        if (starting) Set(Startup.Starting, state.Message);
                        PublishSetup(SetupState.Asking(state.Message), force: false);
                        await delay(SetupPoll, cancellation).ConfigureAwait(false);
                        continue;
                    }
                    state = stalled = state with { Kind = SetupKind.Stalled };
                }
                else
                {
                    stalled = null;
                }
                lock (gate) SetupTook = clock.Elapsed;
                if (publish) PublishSetup(state, ConsumePersonAsked() || byPerson);
                return state;
            }
        }
        finally
        {
            askGate.Release();
        }
    }

    // An answer that says what the last one said is that one, so nothing that shows it is rebuilt or announced again; Checking is never an answer. force: a person asked,
    // so the answer is published, and Changed raised, even when it is the one already there.
    private void PublishSetup(SetupState state, bool force)
    {
        lock (gate)
        {
            if (state.Kind != SetupKind.Checking)
            {
                if (lastAnswer is { } before && before.Same(state)) state = before;
                lastAnswer = state;
            }
            if (!force && Setup is { } current && current.Same(state)) return;
            Setup = state;
        }
        Changed?.Invoke();
    }

    /// <summary>
    /// The setup page's Check again. With no <c>supervise</c> running it is a Retry, which asks first and starts the helpers once Go says there
    /// is nothing to do; with one running (the page was asked for by <c>--setup</c>) it only asks. The work is off the caller's thread either way, and Quit ends it.
    /// </summary>
    public async Task CheckAgainAsync()
    {
        bool running;
        CancellationToken token;
        lock (gate)
        {
            running = session is not null;
            token = lifetime.Token;
        }
        if (!running)
        {
            await RetryAsync().ConfigureAwait(false);
            return;
        }
        try
        {
            _ = await Task.Run(() => AskSetupAsync(starting: false, byPerson: true, publish: true, token), CancellationToken.None).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (token.IsCancellationRequested)
        {
            // Quit ended the question.
        }
    }

    private enum GateResult { Acquired, TimedOut, Ended }

    // Waits for the launch gate, bounded, and ended by the attempt's cancellation. Holds nothing of the supervisor while it waits.
    private async Task<GateResult> TakeLaunchGateAsync(CancellationToken cancellation)
    {
        lock (gate)
        {
            if (!wanted || stopping) return GateResult.Ended;
        }
        try
        {
            return await launchGate.WaitAsync(launchWait, cancellation).ConfigureAwait(false) ? GateResult.Acquired : GateResult.TimedOut;
        }
        catch (OperationCanceledException)
        {
            return GateResult.Ended;
        }
    }

    // The next attempt, ten seconds after the previous start (at once if it ran longer). Caller holds the gate.
    private void Schedule()
    {
        if (!wanted || stopping || waiting is not null) return;
        var wait = lastStart is { } started ? Throttle - (now() - started) : TimeSpan.Zero;
        var cancellation = waiting = new CancellationTokenSource();
        _ = Task.Run(async () =>
        {
            try
            {
                if (wait > TimeSpan.Zero) await delay(wait, cancellation.Token).ConfigureAwait(false);
                lock (gate)
                {
                    // A Retry or a stop that ended this wait just as its delay ran out has taken over: its own attempt runs, and this one would start cancelled and be dropped.
                    if (cancellation.IsCancellationRequested || !ReferenceEquals(waiting, cancellation)) return;
                    waiting = null;
                }
                await AttemptAsync(cancellation.Token).ConfigureAwait(false);
            }
            catch (OperationCanceledException)
            {
                // Retry or a stop ended the wait.
            }
        }, CancellationToken.None);
    }

    /// <summary>Ends a throttle wait or a failure now; with no running supervise it launches one.</summary>
    public async Task RetryAsync()
    {
        ISuperviseSession? current;
        lock (gate)
        {
            if (stop is not null) return; // a Retry must not undo a Quit that has begun
            current = session;
            if (current is null)
            {
                wanted = true;
                stopping = false;
                stop = null;
                if (lifetime.IsCancellationRequested) lifetime = new CancellationTokenSource();
                waiting?.Cancel();
                waiting = null;
            }
        }
        if (current is null) await Task.Run(() => AttemptAsync(CancellationToken.None, byPerson: true), CancellationToken.None).ConfigureAwait(false);
        else
        {
            // supervise restarts a helper it cannot start; a helper that is missing is put back first, so Retry can work.
            var notRestored = await Task.Run(Prepare, CancellationToken.None).ConfigureAwait(false);
            lock (gate) Diagnostic = notRestored ?? ""; // a running supervise has launched, so the only thing to say is the restore's
            await current.SendAsync(SuperviseProtocol.Command.Retry).ConfigureAwait(false);
        }
    }

    /// <summary>
    /// Whether Stop waiting does something now: the app is stopping its helpers and one is finishing before it is forced. Go refuses the command at any other
    /// time, also while only the phone service stops.
    /// </summary>
    public bool CanStopWaiting
    {
        get { lock (gate) return stopping && session is not null && helpers.Values.Any(h => h.Phase == "stopping"); }
    }

    public async Task StopWaitingAsync()
    {
        ISuperviseSession? current;
        lock (gate) current = session;
        if (current is not null) await current.SendAsync(SuperviseProtocol.Command.StopWaiting).ConfigureAwait(false);
    }

    public async Task SetPhoneAccessAsync(bool enabled)
    {
        ISuperviseSession? current;
        lock (gate) current = session;
        if (current is not null) await current.SendAsync(SuperviseProtocol.Command.PhoneAccess(enabled)).ConfigureAwait(false);
    }

    /// <summary>
    /// The graceful stop: <c>supervise</c> finishes its helpers, then ends. A <c>supervise</c> that does not end within
    /// the grace is ended with its job, and nothing else. Running jobs are not the app's to stop. Safe to call twice.
    /// </summary>
    public Task<StopOutcome> StopAsync(TimeSpan? grace = null)
    {
        lock (gate)
        {
            // Quit twice, or Quit while disposing, is one stop.
            return stop ??= StopCoreAsync(grace);
        }
    }

    private async Task<StopOutcome> StopCoreAsync(TimeSpan? grace)
    {
        ISuperviseSession? current;
        Task finished;
        Task? launch;
        lock (gate)
        {
            wanted = false;
            stopping = true;
            waiting?.Cancel();
            waiting = null;
            lifetime.Cancel(); // a question asked outside an attempt (Check again while the helpers run) ends too
            attemptCancel?.Cancel(); // an attempt that is asking, waiting between questions or waiting for another launch to finish launches nothing
            current = session;
            finished = reading;
            launch = launching;
        }
        if (current is null)
        {
            // A process that is being started as the stop begins is ended by the attempt starting it; the stop is over when that has happened.
            if (launch is not null)
            {
                try
                {
                    await launch.WaitAsync(grace ?? GracefulStop).ConfigureAwait(false);
                }
                catch (TimeoutException)
                {
                    // The start does not return; Quit goes on, and the app's kill-on-close job and lifeline end whatever it starts.
                }
            }
            return StopOutcome.NotRunning;
        }
        var outcome = StopOutcome.Graceful;
        try
        {
            await current.SendAsync(SuperviseProtocol.Command.Stop).ConfigureAwait(false);
        }
        catch (IOException)
        {
            // The pipe is already closed: supervise is ending.
        }
        try
        {
            await current.Exited.WaitAsync(grace ?? GracefulStop).ConfigureAwait(false);
        }
        catch (TimeoutException)
        {
            current.Kill(); // supervise did not finish its helpers in time
            outcome = StopOutcome.Forced;
        }
        // The reader owns the session's disposal: it ends once the output closes, and disposes it then.
        await finished.ConfigureAwait(false);
        return outcome;
    }

    public async ValueTask DisposeAsync() => await StopAsync().ConfigureAwait(false);

    private async Task ReadAsync(ISuperviseSession reading)
    {
        string? unreadable = null;
        var drained = reading.Exited.ContinueWith(_ => Task.Delay(exitDrain), TaskScheduler.Default).Unwrap();
        try
        {
            while (true)
            {
                var next = reading.Output.ReadLineAsync();
                if (await Task.WhenAny(next, drained).ConfigureAwait(false) != next) break; // supervise ended and its pipe stayed open
                if (await next.ConfigureAwait(false) is not { } text) break;
                if (text.Length == 0) continue;
                unreadable ??= Apply(text);
                if (unreadable is not null)
                {
                    // A line outside the contract means this supervise is not the one this app was built for.
                    reading.Kill();
                    break;
                }
            }
        }
        catch (IOException)
        {
            // The pipe broke because supervise ended; the exit below says why.
        }
        var code = await reading.Exited.ConfigureAwait(false);
        bool relaunch;
        lock (gate)
        {
            if (ReferenceEquals(session, reading)) session = null;
            helpers.Clear();
            relaunch = wanted && !stopping;
            if (stopping) Set(Startup.NotStarted, "");
            else if (unreadable is not null) wanted = false; // a supervise this app does not understand is not started again
            else Set(Startup.Failed, relaunch ? Restarting : $"The queue helpers stopped (exit code {code}).");
            if (relaunch && unreadable is null) Schedule();
        }
        if (unreadable is not null) Set(Startup.Failed, unreadable);
        await reading.DisposeAsync().ConfigureAwait(false);
    }

    // Applies one line; returns a sentence when the line is outside the contract.
    private string? Apply(string text)
    {
        SuperviseLine line;
        try
        {
            line = SuperviseProtocol.ParseLine(text);
        }
        catch (ContractException error)
        {
            return "Agent Queue received an answer from its helpers that it does not understand: " + error.Message;
        }
        lock (gate)
        {
            lines.Add(text);
            if (lines.Count > 200) lines.RemoveAt(0);
        }
        switch (line.Type)
        {
            case "startup":
                switch (line.State)
                {
                    case "starting": Set(Startup.Starting, "Starting…"); break;
                    case "ready": Set(Startup.Ready, ""); break;
                    default: Set(Startup.Failed, line.Message ?? "The queue could not start. Select Retry."); break;
                }
                break;
            case "helper":
                lock (gate) helpers[line.Helper!] = new HelperState(line.Phase!, line.Pid, line.Reason);
                Changed?.Invoke();
                break;
        }
        return null;
    }

    private void Set(Startup startup, string message)
    {
        lock (gate)
        {
            if (Startup == startup && Message == message) return;
            (Startup, Message) = (startup, message);
        }
        Changed?.Invoke();
    }
}
