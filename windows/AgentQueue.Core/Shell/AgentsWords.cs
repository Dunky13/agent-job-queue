using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>
/// The words of Settings > Agents, as the Mac writes them (<c>AgentIntegrationSettings</c> in <c>AgentIntegration.swift</c>). <c>native/tests/fixtures/ui-copy.json</c>
/// (<c>agentsPage</c>) is the shared record, and the tests compare these against it. Go decides which agents there are, where each file is, whether the
/// queue's section is in it, what a change did and every reason and error (ADR 0014); the page shows what Go says. A constant here is the Mac's sentence;
/// <see cref="Account"/> and <see cref="OtherText"/> word it for this machine where it names the Mac or the registry file.
/// </summary>
public static class AgentsWords
{
    public const string Title = "Queue instructions", MacAccount = "For this macOS account";
    public const string Checking = "Checking instruction files…", Updating = "Updating…";
    public const string Installed = "Installed", NotInstalled = "Not installed";
    public const string PathUnavailable = "Instruction path unavailable";
    public const string Caption = "Turning an agent on adds a marked queue section to its instructions and backs up the file; existing instructions stay in place. Turning it off removes only that section. These are instructions, not enforcement: agents can still run commands directly. Start new sessions afterwards.";
    public const string Saved = "Instructions saved. Start a new agent session to load them.";
    public const string Retry = "{} Refresh status before retrying; some changes may have been saved.";
    public const string OtherTitle = "Other harness", Disclosure = "Queue instructions";

    /// <summary>The registry file as the Mac's text names it; Go's own path replaces it (<see cref="OtherText"/>).</summary>
    public const string MacRegistry = "~/.config/agent-heavy/runners.json";

    public const string MacOther = "Copy the queue instructions into the harness's shared instructions, or list it in ~/.config/agent-heavy/runners.json to manage it here.";

    // Windows only, and pending owner review: the Mac's text can be selected where this page has a button, so the words are not in the Mac's source
    // and not in the shared record. They name the button for a screen reader; the Queue page's Copy command is the same kind of button and says nothing more.
    public const string CopyInstructions = "Copy instructions";

    /// <summary>The Queue page's form for a request the desktop refused ("Cannot copy the command: ..."), for the instructions.</summary>
    public const string CopyFailed = "Cannot copy the instructions: {}";

    /// <summary>"For this Windows account": the Mac's subtitle in this platform's words (spec section 1).</summary>
    public static string Account() => MacAccount.Replace("macOS", "Windows", StringComparison.Ordinal);

    /// <summary>
    /// The "Other harness" text with the registry file Go reads on this machine (<c>registry</c> in its answer). With none from Go the clause that names the
    /// Mac's file is left out, never replaced by the Mac's Unix path, which names nothing on this machine.
    /// </summary>
    public static string OtherText(string? registry) =>
        registry is { Length: > 0 } ? MacOther.Replace(MacRegistry, registry, StringComparison.Ordinal) : MacOther[..MacOther.IndexOf(", or list it in", StringComparison.Ordinal)] + ".";

    public static string StateWord(AgentRunner runner) => runner.Configured ? Installed : NotInstalled;

    /// <summary>The line under an agent's name: the file Go reads, or the Mac's words when Go gave none.</summary>
    public static string PathLine(AgentRunner runner) => runner.Path ?? PathUnavailable;

    /// <summary>What a screen reader hears after the agent's name: its state and its file. Go's reason, when it cannot be changed, is the switch's status.</summary>
    public static string Help(AgentRunner runner) => $"{StateWord(runner)}. {PathLine(runner)}";

    /// <summary>The failure line: Go's words, then the Mac's hint that some changes may have been saved.</summary>
    public static string RetryAfter(string reason) => Words.Fill(Retry, reason);
}
