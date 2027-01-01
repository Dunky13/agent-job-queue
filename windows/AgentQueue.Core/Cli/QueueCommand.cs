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

    // A record prints every member, which for a command that carries a password would be the password: what is printed of a command (a log line, a
    // failure's text) names the controller and its arguments, never its standard input.
    private bool PrintMembers(System.Text.StringBuilder builder)
    {
        builder.Append("Controller = ").Append(Controller).Append(", Arguments = ").Append(string.Join(' ', Arguments));
        return true;
    }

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
    /// <summary>The password, for a command that carries one on its standard input: what no failure, log or error text may show.</summary>
    public string? Secret { get; init; }

    /// <summary>The phone-access status, a read of Go's own files (the page's poll).</summary>
    public static QueueCommand RemoteStatus { get; } = new()
    {
        Controller = Controller.Remote,
        Arguments = ["status", "--json"],
        Timeout = TimeSpan.FromSeconds(8),
        DecodesStructuredErrors = true,
    };

    /// <summary>
    /// The status after Go looked at Windows Firewall again, which runs PowerShell and is why it is not the poll: the page asks when it opens and on Refresh.
    /// Go bounds that read at a minute (<c>appservices.FirewallReadTimeout</c>); this is that and a margin.
    /// </summary>
    public static QueueCommand RemoteStatusChecked { get; } = new()
    {
        Controller = Controller.Remote,
        Arguments = ["status", "--json", "--check-firewall"],
        Timeout = TimeSpan.FromSeconds(RemoteCheckSeconds),
        DecodesStructuredErrors = true,
    };

    // The Mac gives enable, disable and configure 125 seconds. On Windows Go adds the whole firewall step to its own deadline (firewallStep): a read of the
    // rule, the administrator prompt, the elevated run and a read after it. This is Go's lifecycle (120 s) plus those (a minute for each read, two minutes for the
    // run) plus three minutes the app lets the person take over the prompt (the app's own limit, not a Windows number), plus what comes before Go's deadline starts: the process (5 s), the password hash of `configure` (bcrypt cost 14, about 1.1 s on a fast core, allowed 15 s) and the wait for the lock (at most 5 s).
    // internal/appservices/deadlines.go has the same sum (RemoteChangeTimeout, RemoteCheckTimeout) and a Go test fails when these two numbers drift from it.
    public const int RemoteChangeSeconds = 565, RemoteCheckSeconds = 75;

    /// <summary>Turns phone access on (Windows asks for administrator approval to allow the port, once) or off (and takes the rule back).</summary>
    public static QueueCommand RemoteEnabled(bool enabled) => new()
    {
        Controller = Controller.Remote,
        Arguments = [enabled ? "enable" : "disable"],
        Timeout = TimeSpan.FromSeconds(RemoteChangeSeconds),
        DecodesStructuredErrors = true,
    };

    /// <summary>
    /// Saves the password. It is JSON on the controller's private standard input, never an argument, a variable or a file (the Mac sends it the same way),
    /// and <see cref="Secret"/> keeps it out of anything this client shows of the controller's output.
    /// </summary>
    public static QueueCommand RemoteConfigure(string password) => new()
    {
        Controller = Controller.Remote,
        Arguments = ["configure"],
        Input = System.Text.Json.JsonSerializer.Serialize(new Dictionary<string, string> { ["password"] = password }),
        Timeout = TimeSpan.FromSeconds(RemoteChangeSeconds),
        DecodesStructuredErrors = true,
        Secret = password,
    };

    /// <summary>
    /// Accepted changes ask for --json and answer with the sentence to show. Actions are next, last, start, cancel, pause-job and
    /// resume-job. A pause is the one slow action: the daemon gives up on a job that does not settle after 10 seconds (and rolls
    /// back), inside the 15 seconds the CLI allows the daemon and the 25 allowed here, so the answer arrives in time. If it does
    /// not, the runner's message says to refresh, and the page reads the queue again either way.
    /// </summary>
    public static QueueCommand JobAction(string action, int id) => new() { Arguments = [action, id.ToString(System.Globalization.CultureInfo.InvariantCulture), "--json"] };

    /// <summary>Moves several waiting jobs to the front (<c>next</c>) or end (<c>last</c>) of their lanes in one change: all of them, or none when one no longer waits.</summary>
    public static QueueCommand Move(bool toFront, IReadOnlyList<int> ids) => new() { Arguments = [toFront ? "next" : "last", .. ids.Select(id => id.ToString(System.Globalization.CultureInfo.InvariantCulture)), "--json"] };

    public static QueueCommand Drain(int minutes) => new() { Arguments = ["drain", "--for", $"{minutes.ToString(System.Globalization.CultureInfo.InvariantCulture)}m", "--json"] };

    public static QueueCommand Limit(int limit) => new() { Arguments = ["limit", limit.ToString(System.Globalization.CultureInfo.InvariantCulture), "--json"] };

    /// <summary>One headroom, saved: <c>settings set headroom.memory|headroom.cpu PERCENT</c>, answering with the sentence to show.</summary>
    public static QueueCommand Headroom(HeadroomKey key, int percent) => new()
    {
        Arguments = ["settings", "set", key == HeadroomKey.Memory ? "headroom.memory" : "headroom.cpu", percent.ToString(System.Globalization.CultureInfo.InvariantCulture), "--json"],
    };

    public static QueueCommand Scheduling(string mode) => new() { Arguments = ["scheduling", mode, "--json"] };

    /// <summary>
    /// Ask agent's report, the exact text and command, and how the short ids map back (<c>assist prepare</c>). A read: it runs no harness. Asking again for a runner or for
    /// names builds a fresh report. The Mac's <c>assistPrepare</c>.
    /// </summary>
    public static QueueCommand AssistPrepare(string? runner, bool names)
    {
        List<string> arguments = ["assist", "prepare"];
        if (runner is not null) arguments.AddRange(["--runner", runner]);
        if (names) arguments.Add("--names");
        arguments.Add("--json");
        return new() { Arguments = arguments };
    }

    /// <summary>Decodes a harness's answer, which is in a private file, strictly (<c>assist parse FILE</c>). It runs no harness. The Mac's <c>assistParse</c>.</summary>
    public static QueueCommand AssistParse(string path) => new() { Arguments = ["assist", "parse", path, "--json"] };

    /// <summary>
    /// <c>profiles list</c>: one page of learned groups with the search and the filters (the Mac's <c>profilesList</c>). A read, so a failure is Go's own sentence when it has one.
    /// The page is never negative; a filter that is any is not sent.
    /// </summary>
    public static QueueCommand ProfilesList(int offset, int limit, string query, LearningFilter filter)
    {
        var inv = System.Globalization.CultureInfo.InvariantCulture;
        List<string> arguments = ["profiles", "list", "--offset", Math.Max(0, offset).ToString(inv), "--limit", limit.ToString(inv), "--query", query];
        if (filter.Project is { } project) arguments.AddRange(["--project", project]);
        if (filter.Tool is { } tool) arguments.AddRange(["--tool", tool]);
        if (filter.Confidence is { } confidence) arguments.AddRange(["--confidence", confidence]);
        if (filter.Significant) arguments.Add("--significant");
        arguments.Add("--json");
        return new() { Arguments = arguments, DecodesStructuredErrors = true };
    }

    /// <summary><c>profiles show ID</c>: one group, and with a workload search (<paramref name="members"/>) that page of its workloads. The Mac's <c>profilesShow</c>.</summary>
    public static QueueCommand ProfilesShow(string id, (string Query, int Offset)? members = null)
    {
        List<string> arguments = ["profiles", "show", id];
        if (members is { } page) arguments.AddRange(["--members-query", page.Query, "--members-offset", Math.Max(0, page.Offset).ToString(System.Globalization.CultureInfo.InvariantCulture)]);
        arguments.Add("--json");
        return new() { Arguments = arguments, DecodesStructuredErrors = true };
    }

    /// <summary>
    /// One workload correction of Learning (<c>profiles merge|split|edit|significance ID</c>), whose JSON request is on the controller's private standard input and
    /// carries the revision it was made against, so a change made elsewhere since refuses as stale. The Mac's <c>profilesChange</c>.
    /// </summary>
    public static QueueCommand ProfilesChange(string operation, string id, string payload) => new()
    {
        Arguments = ["profiles", operation, id, "--json"],
        Input = payload,
        DecodesStructuredErrors = true,
    };
}
