using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Supervision;

/// <summary>
/// Where <c>setup next</c> leaves the app. <see cref="Waiting"/> is Go asking for time (an installer inside, or the previous version's daemon still
/// exiting) and is waited out quietly; <see cref="Stalled"/> is the wait that ran out; <see cref="Attention"/> is a requirement for the operator;
/// <see cref="Unavailable"/> is a check that could not answer, which is never read as "nothing to do".
/// </summary>
public enum SetupKind { Checking, Ready, Waiting, Stalled, Attention, Unavailable }

/// <summary>A check's outcome: Go's reason (or this app's words for a check that failed), the requirements, and what an operator may do.</summary>
public sealed record SetupState(SetupKind Kind, string Message, IReadOnlyList<SetupIssue> Issues)
{
    public static readonly SetupState Checking = new(SetupKind.Checking, SetupWords.Checking, []);

    public static SetupState Ready => new(SetupKind.Ready, "", []);

    /// <summary>Whether <c>supervise</c> may start: only after Go said there is nothing to do.</summary>
    public bool AllowsStart => Kind == SetupKind.Ready;

    /// <summary>
    /// Whether the setup page is up for this state. A requirement, a wait that ran out and a check that could not answer always show it; the question being asked
    /// and the all-clear show it only for a person who asked for the page (<c>--setup</c>) or has it up already (Check again, until Done). So a start with a sound
    /// install, whose states are only those two, shows nothing.
    /// </summary>
    public bool ShowsPage(bool requested, bool visible) =>
        Kind is SetupKind.Attention or SetupKind.Stalled or SetupKind.Unavailable || (Kind is SetupKind.Checking or SetupKind.Ready && (requested || visible));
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
            return Unavailable(error.Message);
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
