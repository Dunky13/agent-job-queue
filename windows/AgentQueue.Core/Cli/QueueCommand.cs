using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Cli;

public enum Controller { Heavy, Remote }

/// <summary>
/// One controller invocation and its whole policy, as <c>QueueClient.Command</c> in the Swift app: call sites name
/// a factory below, and nothing downstream reads the arguments to decide how the command behaves.
/// </summary>
public sealed record QueueCommand
{
    public Controller Controller { get; init; } = Controller.Heavy;
    public required IReadOnlyList<string> Arguments { get; init; }
    public string? Input { get; init; }
    public TimeSpan Timeout { get; init; } = TimeSpan.FromSeconds(25);
    /// <summary>Decode <c>{"error": ...}</c> from a failed controller instead of showing its raw output.</summary>
    public bool DecodesStructuredErrors { get; init; }

    public string ExecutableName => Controller == Controller.Heavy ? "agent-heavy.exe" : "agent-remote.exe";

    // A snapshot is a read; accepted changes keep the 25-second default.
    public static QueueCommand Status { get; } = new() { Arguments = ["status", "--json"], Timeout = TimeSpan.FromSeconds(8) };
    /// <summary>The queue-length advice, a read like the status.</summary>
    public static QueueCommand Advice { get; } = new() { Arguments = ["advice", "--json"], Timeout = TimeSpan.FromSeconds(8) };
    /// <summary>The headroom and the range Go accepts for it, a read like the status. <c>settings get</c> prints JSON without a flag.</summary>
    public static QueueCommand SettingsGet { get; } = new() { Arguments = ["settings", "get"], Timeout = TimeSpan.FromSeconds(8) };
    /// <summary>
    /// Every coding agent Go manages, with its instruction file and whether the queue's section is in it. Not a poll: it reads the user's files, so
    /// the Agents page asks when it opens and on Refresh. The Mac's <c>agentsStatus</c>, with the 25 seconds the Mac allows it.
    /// </summary>
    public static QueueCommand AgentsStatus { get; } = new() { Arguments = ["agents", "status", "--json"] };

    /// <summary>Installs or removes the queue's marked section for one agent and answers with the status after the change (the Mac's <c>agents(_:runner:)</c>).</summary>
    public static QueueCommand Agents(string action, string runner) => new() { Arguments = ["agents", action, "--runner", runner, "--json"] };

    public static QueueCommand Version { get; } = new() { Arguments = ["version", "--json"] };
    /// <summary>The operator's Stop draining: it keeps the queue paused and answers with the sentence to show.</summary>
    public static QueueCommand UndrainKeepPaused { get; } = new() { Arguments = ["undrain", "--keep-paused", "--json"] };
    public static QueueCommand Resume { get; } = new() { Arguments = ["resume", "--json"] };
    public static QueueCommand RemoteStatus { get; } = new()
    {
        Controller = Controller.Remote,
        Arguments = ["status", "--json"],
        Timeout = TimeSpan.FromSeconds(8),
    };

    /// <summary>
    /// Accepted changes ask for --json and answer with the sentence to show. Actions are next, last, start, cancel, pause-job and
    /// resume-job. A pause is the one slow action: the daemon gives up on a job that does not settle after 10 seconds (and rolls
    /// back), inside the 15 seconds the CLI allows the daemon and the 25 allowed here, so the answer arrives in time. If it does
    /// not, the runner's message says to refresh, and the page reads the queue again either way.
    /// </summary>
    public static QueueCommand JobAction(string action, int id) => new() { Arguments = [action, id.ToString(System.Globalization.CultureInfo.InvariantCulture), "--json"] };

    public static QueueCommand Drain(int minutes) => new() { Arguments = ["drain", "--for", $"{minutes.ToString(System.Globalization.CultureInfo.InvariantCulture)}m", "--json"] };

    public static QueueCommand Limit(int limit) => new() { Arguments = ["limit", limit.ToString(System.Globalization.CultureInfo.InvariantCulture), "--json"] };

    /// <summary>One headroom, saved: <c>settings set headroom.memory|headroom.cpu PERCENT</c>, answering with the sentence to show.</summary>
    public static QueueCommand Headroom(HeadroomKey key, int percent) => new()
    {
        Arguments = ["settings", "set", key == HeadroomKey.Memory ? "headroom.memory" : "headroom.cpu", percent.ToString(System.Globalization.CultureInfo.InvariantCulture), "--json"],
    };

    public static QueueCommand Scheduling(string mode) => new() { Arguments = ["scheduling", mode, "--json"] };
}
