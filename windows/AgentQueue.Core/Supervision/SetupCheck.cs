using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Supervision;

/// <summary>
/// Where <c>setup next</c> leaves the app. <see cref="Waiting"/> is Go asking for time (an installer inside, or the previous version's daemon still
/// exiting) and is waited out quietly; <see cref="Stalled"/> is the wait that ran out; <see cref="Attention"/> is a requirement for the operator;
/// <see cref="Unavailable"/> is a check that could not answer, which is never read as "nothing to do", and <see cref="Mismatch"/> is a build on disk that is not this app's, which
/// the page says, so that no way an attempt can end leaves it on the question. <see cref="NotStarted"/> is the helpers' own failure (the launch gate was not free, or <c>supervise</c>
/// could not be launched), which setup did not cause: only a person who asked for the page is shown it, with no way out to offer.
/// </summary>
public enum SetupKind { Checking, Ready, Waiting, Stalled, Attention, Unavailable, Mismatch, NotStarted }

/// <summary>A check's outcome: Go's reason (or this app's words for a check that failed), the requirements, and what an operator may do.</summary>
public sealed record SetupState(SetupKind Kind, string Message, IReadOnlyList<SetupIssue> Issues, bool Blocking = false)
{
    public static readonly SetupState Checking = new(SetupKind.Checking, SetupWords.Checking, []);

    public static SetupState Ready => new(SetupKind.Ready, "", []);

    /// <summary>The question under way while Go asks for time: the page, if it is up, says why (a wait shows nowhere else).</summary>
    public static SetupState Asking(string reason) => new(SetupKind.Checking, reason, []);

    /// <summary>
    /// A program of the installation that is not there, said as Go says it (a requirement with the two recoveries Windows has) for the one case Go cannot be asked: <c>agent-heavy.exe</c>
    /// itself is gone, so <c>setup next</c> cannot run.
    /// </summary>
    public static SetupState MissingFile(string name, string path) => new(SetupKind.Attention, SetupWords.MissingFileTitle,
        [new SetupIssue
        {
            Id = "app-file",
            Title = SetupWords.MissingFileTitle,
            Detail = SetupWords.MissingFileDetail(name),
            Path = path,
            Actions = [new SetupRecovery { Id = "download-release", Title = SetupWords.DownloadRelease, Destructive = false }, new SetupRecovery { Id = "reveal", Title = SetupWords.ShowFile, Destructive = false }],
        }], Blocking: true);

    /// <summary>Whether <c>supervise</c> may start: only after Go said there is nothing to do.</summary>
    public bool AllowsStart => Kind == SetupKind.Ready;

    /// <summary>
    /// Whether the setup page is up for this state. A requirement, a wait that ran out and a check that could not answer always show it. The question being asked keeps a page that
    /// is up, and shows one for a person who asked; the all-clear shows it only for a person who asked: <paramref name="asked"/> is <c>--setup</c> or a press of Check again. So a
    /// start with a sound install, whose states are only those two, shows nothing, and a page that came up by itself leaves by itself once Go says there is nothing to do.
    /// </summary>
    public bool ShowsPage(bool asked, bool visible) =>
        Kind is SetupKind.Attention or SetupKind.Stalled or SetupKind.Unavailable or SetupKind.Mismatch || (Kind is SetupKind.Checking or SetupKind.NotStarted && (asked || visible)) || (Kind == SetupKind.Ready && asked);

    /// <summary>Whether this says what <paramref name="other"/> says (Blocking: an attempt was refused for it, which a requirement put down with Done is not): the same kind, words and requirements (with their recoveries), however they were asked for.</summary>
    public bool Same(SetupState? other) =>
        other is not null && Kind == other.Kind && Message == other.Message && Blocking == other.Blocking && Issues.Count == other.Issues.Count
        && Issues.Zip(other.Issues).All(pair => pair.First.Id == pair.Second.Id && pair.First.Title == pair.Second.Title && pair.First.Detail == pair.Second.Detail
            && pair.First.Path == pair.Second.Path && pair.First.Actions.Select(a => a.Id).SequenceEqual(pair.Second.Actions.Select(a => a.Id)));
}

/// <summary>
/// Asks Go what is left to do before <c>supervise</c> starts (ADR 0014, decision 6) and reads the answer strictly. It decides nothing: a
/// <c>none</c> is Ready, a <c>wait</c> is Waiting, an <c>ask</c> is Attention with Go's requirements, and anything else, from a process that
/// would not start or a deadline to a reply outside the contract, is Unavailable.
/// </summary>
public sealed class SetupCheck(IProcessRunner runner, string executable)
{
    /// <summary>The bound on one question: it reads three files and the lock holders, so a quiet process is a stuck one.</summary>
    public static readonly TimeSpan Deadline = TimeSpan.FromSeconds(20);

    public static readonly IReadOnlyList<string> Arguments = ["setup", "next", "--json"];

    public async Task<SetupState> AskAsync(CancellationToken cancellation = default)
    {
        ProcessResult result;
        try
        {
            result = await runner.RunAsync(executable, Arguments, null, Deadline, cancellation).ConfigureAwait(false);
        }
        catch (ClientException error)
        {
            // The runner's deadline sentence is about a queue change; this is a question about the installation.
            return Unavailable(error.Message.StartsWith("The queue did not respond within", StringComparison.Ordinal) ? $"The installation check did not answer within {(int)Deadline.TotalSeconds} seconds." : error.Message);
        }
        if (result.ExitCode != 0) return Unavailable(result.Output.Trim().Length > 0 ? result.Output.Trim() : $"agent-heavy ended with exit code {result.ExitCode}.");
        SetupAnswer answer;
        try
        {
            answer = SetupAnswer.Parse(result.Output);
        }
        catch (ContractException error)
        {
            return Unavailable("Setup answered with a response this app does not understand: " + error.Message);
        }
        var reason = answer.Reason ?? "";
        switch (answer.Action)
        {
            case SetupAction.None:
                return SetupState.Ready;
            case SetupAction.Wait:
                return new SetupState(SetupKind.Waiting, reason, []);
            case SetupAction.Ask:
                return new SetupState(SetupKind.Attention, reason, answer.Issues ?? []);
            default:
                // The Windows installer owns the files: Go never asks the app to install or repair, so an answer that does is not Go's for this platform.
                return Unavailable($"Setup asked this app to {answer.Action.Wire()}, which Windows setup never does.");
        }
    }

    private static SetupState Unavailable(string cause) => new(SetupKind.Unavailable, SetupWords.CouldNotCheck(cause), []);
}
