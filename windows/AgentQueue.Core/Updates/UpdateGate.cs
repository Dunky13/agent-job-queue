using System.Diagnostics;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Updates;

/// <summary>One line of the gate's progress channel (<c>agent-heavy update-gate run --json</c>, ADR 0014 decision 7): draining, waiting, ready or cancelled.</summary>
public sealed class UpdateGateLine
{
    public required string Phase { get; init; }
    public string? Message { get; init; }
    public bool? Adoptable { get; init; }
}

public enum GateResult { Ready, Ended }

/// <summary>
/// Go's restart gate. It drains intake, asks the daemon to prepare a restart so running jobs are re-adopted (ADR 0005), retries a refusal every minute and reports each
/// phase; every rule is Go's and this only holds the session. <see cref="CancelAsync"/> ends a session that did not restart and <see cref="ReleaseAsync"/> ends the
/// drain once the restarted queue is up, each only for a drain this flow began.
/// </summary>
public interface IUpdateGate
{
    /// <summary>Runs the gate until it reports ready (<see cref="GateResult.Ready"/>) or ends without it. Cancelling ends the run.</summary>
    Task<GateResult> RunAsync(string session, Action<UpdateGateLine> onLine, CancellationToken cancellation);

    Task CancelAsync(string session);

    Task ReleaseAsync();
}

/// <summary>The real gate: <c>agent-heavy update-gate</c> of the installed helpers, one process per run, read line by line.</summary>
public sealed class UpdateGateProcess(string heavy, IProcessRunner runner) : IUpdateGate, IDisposable
{
    // Every gate run is in this job, which ends with the app however the app ends: a gate that outlived it would keep closing the queue and asking the next daemon to prepare
    // for a restart nobody wants. Disposing it, or the process ending, ends the run.
    private readonly Cli.KillOnCloseJob? job = OperatingSystem.IsWindows() ? new Cli.KillOnCloseJob() : null;

    public void Dispose() => job?.Dispose();

    private const int LineLimit = 65_536;
    private static readonly TimeSpan Short = TimeSpan.FromSeconds(60);

    public async Task<GateResult> RunAsync(string session, Action<UpdateGateLine> onLine, CancellationToken cancellation)
    {
        var info = ProcessRunner.StartInfo(heavy, ["update-gate", "run", "--json", "--session", session]);
        using var process = new Process { StartInfo = info };
        // The launch lock keeps the pipe ends this makes from reaching another start (see ProcessLaunch); the start runs off the caller's thread.
        await ProcessLaunch.Gate.WaitAsync(cancellation).ConfigureAwait(false);
        try
        {
            await Task.Run(process.Start, CancellationToken.None).ConfigureAwait(false);
        }
        catch (Exception error) when (error is System.ComponentModel.Win32Exception or InvalidOperationException)
        {
            throw new UpdateRefusal("The queue's update gate could not be started: " + error.Message);
        }
        finally
        {
            ProcessLaunch.Gate.Release();
        }
        job?.Add(process);
        process.StandardInput.Close();
        // Cancelling ends the gate; Go's cancel then lifts the drain it began.
        await using var ending = cancellation.Register(() => End(process));
        var drain = process.StandardError.ReadToEndAsync(CancellationToken.None);
        var ready = false;
        try
        {
            while (await process.StandardOutput.ReadLineAsync(cancellation).ConfigureAwait(false) is { } line)
            {
                if (line.Length == 0 || line.Length > LineLimit) continue;
                UpdateGateLine parsed;
                try
                {
                    parsed = StrictJson.Parse<UpdateGateLine>(line, "update gate line");
                }
                catch (ContractException)
                {
                    continue;
                }
                onLine(parsed);
                ready |= parsed.Phase == "ready";
            }
            await process.WaitForExitAsync(cancellation).ConfigureAwait(false);
        }
        catch (OperationCanceledException)
        {
            End(process);
            throw;
        }
        _ = await drain.ConfigureAwait(false);
        return ready && process.ExitCode == 0 ? GateResult.Ready : GateResult.Ended;
    }

    private static void End(Process process)
    {
        try
        {
            if (!process.HasExited) process.Kill(entireProcessTree: true);
        }
        catch (Exception error) when (error is InvalidOperationException or System.ComponentModel.Win32Exception)
        {
            // Already gone: nothing is left to end.
        }
    }

    public async Task CancelAsync(string session) => await Run(["update-gate", "cancel", "--session", session]).ConfigureAwait(false);

    public async Task ReleaseAsync() => await Run(["update-gate", "release"]).ConfigureAwait(false);

    private async Task Run(string[] arguments)
    {
        var result = await runner.RunAsync(heavy, arguments, null, Short, CancellationToken.None).ConfigureAwait(false);
        if (result.ExitCode != 0) throw new ClientException(result.Output.Trim().Length == 0 ? $"update-gate {arguments[1]} failed ({result.ExitCode})." : result.Output.Trim());
    }
}
