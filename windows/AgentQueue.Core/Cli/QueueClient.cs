using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Cli;

/// <summary>
/// The only path to the backend: it spawns <c>agent-heavy</c> and <c>agent-remote</c> from the install directory
/// (the app's own directory; the installer puts the helpers beside it) and parses their JSON strictly.
/// </summary>
public sealed class QueueClient(string installDirectory, IProcessRunner? runner = null)
{
    private readonly IProcessRunner runner = runner ?? new ProcessRunner();

    public string ExecutablePath(QueueCommand command)
    {
        var path = Path.Combine(installDirectory, command.ExecutableName);
        if (!File.Exists(path)) throw new ClientException($"The controller {command.ExecutableName} is missing. Download Agent Queue again and run its installer.");
        return path;
    }

    public async Task<string> RunAsync(QueueCommand command, CancellationToken cancellation = default)
    {
        if ((command.Input?.Length ?? 0) > 16_384) throw new ClientException("Controller input exceeds the private-pipe limit.");
        var result = await runner.RunAsync(ExecutablePath(command), command.Arguments, command.Input, command.Timeout, cancellation).ConfigureAwait(false);
        if (result.ExitCode != 0) throw Failure(command, result);
        return result.Output;
    }

    /// <summary>The parsed status and the text it came from, which the caller fingerprints to skip a redraw.</summary>
    public async Task<(Snapshot Snapshot, string Raw)> StatusAsync(CancellationToken cancellation = default)
    {
        var raw = await RunAsync(QueueCommand.Status, cancellation).ConfigureAwait(false);
        return (SnapshotParser.Parse(raw, "queue status"), raw);
    }

    /// <summary>The queue-length advice: what Go says about the parallel limit, over the last 7 days.</summary>
    public async Task<Advice> AdviceAsync(CancellationToken cancellation = default) =>
        StrictJson.Parse<Advice>(await RunAsync(QueueCommand.Advice, cancellation).ConfigureAwait(false), "queue advice");

    /// <summary>The headroom settings and the range Go accepts, which the Scheduling page reads when it opens and on Refresh.</summary>
    public async Task<ResourceSettings> SettingsAsync(CancellationToken cancellation = default) =>
        ResourceSettings.Parse(await RunAsync(QueueCommand.SettingsGet, cancellation).ConfigureAwait(false));

    /// <summary>The agents Go manages: <c>agents status</c>, or <c>agents install|remove</c>, which answer with the status after the change.</summary>
    public async Task<AgentIntegration> AgentsAsync(QueueCommand command, CancellationToken cancellation = default) =>
        AgentIntegration.Parse(await RunAsync(command, cancellation).ConfigureAwait(false));

    /// <summary>Runs an accepted change and returns the sentence Go wrote for it.</summary>
    public async Task<string> ChangeAsync(QueueCommand command, CancellationToken cancellation = default) =>
        StrictJson.Parse<ActionResult>(await RunAsync(command, cancellation).ConfigureAwait(false), "queue answer").Message;

    internal static ClientException Failure(QueueCommand command, ProcessResult result)
    {
        if (command.DecodesStructuredErrors)
        {
            try { return new ClientException(StrictJson.Parse<ControllerFailure>(result.Output, "controller error").Error); }
            catch (ContractException) { /* fall through to the raw output, as the Swift client does */ }
        }
        var text = result.Output.Length > 1_000 ? result.Output[..1_000] : result.Output;
        text = text.Trim();
        return new ClientException(text.Length == 0 ? $"Queue command failed ({result.ExitCode})." : text);
    }
}
