using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Supervision;

/// <summary>One running <c>agent-heavy supervise</c>: its status channel, its command channel and its end.</summary>
public interface ISuperviseSession : IAsyncDisposable
{
    /// <summary>The status channel, one JSON object per line, until the process ends.</summary>
    TextReader Output { get; }

    Task SendAsync(string line);

    int ProcessId { get; }

    /// <summary>Completes with the exit code when the process has ended.</summary>
    Task<int> Exited { get; }

    /// <summary>Ends the process and everything it started, now.</summary>
    void Kill();
}

/// <summary>Starts <c>supervise</c> under the app: the platform's lifeline and kill-on-close guard live behind this.</summary>
public interface ISuperviseLauncher
{
    ISuperviseSession Launch(string executable);
}

public enum Startup { NotStarted, Starting, Ready, Failed }

/// <summary>A helper as <c>supervise</c> last reported it: its phase, its pid while running, and why when it failed.</summary>
public sealed record HelperState(string Phase, int? Pid, string? Reason);

/// <summary>
/// The app's side of <c>agent-heavy supervise</c> (ADR 0014, decision 8), the one helper it starts: it pins the build,
/// launches <c>supervise</c> under a lifeline, reads its status channel strictly and keeps the state the tray and the
/// window show ("Starting…", a failure and its reason, Retry). The restart policy, adoption and logs are Go's.
/// </summary>
public sealed class HelperSupervisor(string installDirectory, int ownBuild, ISuperviseLauncher launcher, IProcessRunner runner) : IAsyncDisposable
{
    public static readonly TimeSpan GracefulStop = TimeSpan.FromSeconds(12); // supervise forces helpers after 8 s and gives up 2 s later

    private readonly object gate = new();
    private readonly Dictionary<string, HelperState> helpers = [];
    private ISuperviseSession? session;
    private bool stopping;

    public Startup Startup { get; private set; } = Startup.NotStarted;

    /// <summary>The sentence under Starting and Failed; empty otherwise.</summary>
    public string Message { get; private set; } = "";

    public IReadOnlyDictionary<string, HelperState> Helpers
    {
        get { lock (gate) return new Dictionary<string, HelperState>(helpers); }
    }

    /// <summary>The process id of the running <c>supervise</c>, or 0 when none runs.</summary>
    public int SuperviseProcessId
    {
        get { lock (gate) return session?.ProcessId ?? 0; }
    }

    /// <summary>Raised from the reader thread after any state change.</summary>
    public event Action? Changed;

    private string Executable => Path.Combine(installDirectory, "agent-heavy.exe");

    public async Task StartAsync(CancellationToken cancellation = default)
    {
        lock (gate)
        {
            if (session is not null) return;
            stopping = false;
            Set(Startup.Starting, "Starting…");
        }
        int? onDisk = null;
        try
        {
            var result = await runner.RunAsync(Executable, ["version", "--build"], null, TimeSpan.FromSeconds(10), cancellation).ConfigureAwait(false);
            if (result.ExitCode == 0) onDisk = BuildPin.ParseOutput(result.Output);
        }
        catch (ClientException)
        {
            // A build that cannot be read is the same refusal as an unreadable answer.
        }
        if (BuildPin.Refusal(onDisk, ownBuild) is { } refusal)
        {
            Set(Startup.Failed, refusal);
            return;
        }
        ISuperviseSession started;
        lock (gate)
        {
            if (session is not null) return;
            try
            {
                started = session = launcher.Launch(Executable);
            }
            catch (Exception error) when (error is IOException or System.ComponentModel.Win32Exception or InvalidOperationException)
            {
                Set(Startup.Failed, "Agent Queue could not start its helpers: " + error.Message);
                return;
            }
        }
        _ = Task.Run(() => ReadAsync(started), CancellationToken.None);
    }

    /// <summary>Ends a throttle wait or a failure now; with no running supervise it launches one.</summary>
    public async Task RetryAsync()
    {
        ISuperviseSession? current;
        lock (gate) current = session;
        if (current is null) await StartAsync().ConfigureAwait(false);
        else await current.SendAsync(SuperviseProtocol.Command.Retry).ConfigureAwait(false);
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

    /// <summary>The graceful stop: <c>supervise</c> finishes its helpers, then ends. Running jobs are not the app's to stop.</summary>
    public async Task StopAsync(TimeSpan? grace = null)
    {
        ISuperviseSession? current;
        lock (gate)
        {
            current = session;
            stopping = true;
        }
        if (current is null) return;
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
        }
        await current.DisposeAsync().ConfigureAwait(false);
    }

    public async ValueTask DisposeAsync() => await StopAsync().ConfigureAwait(false);

    private async Task ReadAsync(ISuperviseSession reading)
    {
        string? unreadable = null;
        try
        {
            while (await reading.Output.ReadLineAsync().ConfigureAwait(false) is { } text)
            {
                if (text.Length == 0) continue;
                if (unreadable is null) unreadable = Apply(text);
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
        lock (gate)
        {
            if (!ReferenceEquals(session, reading)) return;
            session = null;
            helpers.Clear();
            if (stopping) { Set(Startup.NotStarted, ""); return; }
        }
        Set(Startup.Failed, unreadable ?? $"The queue helpers stopped unexpectedly (exit code {code}). Select Retry to start them again.");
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
