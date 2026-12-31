using System.Text;

namespace AgentQueue.Core.Cli;

/// <summary>One harness run: its argv (an absolute executable first) and the exact text for its standard input.</summary>
public sealed record AssistRun(IReadOnlyList<string> Command, string Prompt);

/// <summary>
/// Runs a harness the way ADR 0007 and spec section 8.3 say: only after the person's Send, with an absolute executable and no shell, the prompt on standard
/// input, an empty private directory, a minimal environment, a 5 minute timeout and a 1 MiB cap on what it prints. Stop ends the whole process tree.
/// </summary>
public interface IAssistHarness
{
    /// <summary>
    /// The harness's standard output. Throws <see cref="ClientException"/> with the sentence to show when it cannot start, fails, runs out of time or prints too much, and
    /// <see cref="OperationCanceledException"/> when <paramref name="cancellation"/> ends it (Stop). When it returns or throws, the processes are gone and the private directory is removed; the one exception is a process this app could not end, which leaves its directory where it is
    /// (the leftover log says so) and is the "could not be stopped" failure.
    /// </summary>
    Task<string> RunAsync(AssistRun run, CancellationToken cancellation);
}

/// <summary>What the Ask agent session needs from the world: the controller, the harness and Go's decoding of an answer.</summary>
public interface IAssistBackend
{
    /// <summary>Runs one controller command (the report, a learning change, the limit, a headroom) and returns what it printed.</summary>
    Task<string> RunAsync(QueueCommand command, CancellationToken cancellation);

    /// <summary>Runs the harness. Nothing calls this before the person has pressed Send.</summary>
    Task<string> RunHarnessAsync(AssistRun run, CancellationToken cancellation);

    /// <summary>Has Go decode a harness's answer (<c>assist parse</c>), through a private file the answer is written to and removed from.</summary>
    Task<string> ParseAsync(string answer, CancellationToken cancellation);
}

/// <summary>
/// How a command is written as one command line: the rules <c>CommandLineToArgvW</c> and the C runtime read back to the same arguments, so a line built here is
/// the argv that was meant, whatever spaces, quotes or empty strings it holds (the presets' <c>--tools ""</c> is one). The sheet shows the same line that
/// is started, so what the person reads is what runs.
/// </summary>
public static class AssistCommandLine
{
    public static string Quote(string argument)
    {
        if (argument.Length > 0 && argument.IndexOfAny([' ', '\t', '\n', '\v', '"']) < 0) return argument;
        var quoted = new StringBuilder("\"");
        for (var i = 0; i < argument.Length; i++)
        {
            var backslashes = 0;
            while (i < argument.Length && argument[i] == '\\') { backslashes++; i++; }
            if (i == argument.Length)
            {
                // Backslashes before the closing quote would escape it, so each is doubled.
                quoted.Append('\\', backslashes * 2);
                break;
            }
            // Backslashes before a quote are doubled and the quote is escaped; elsewhere they are literal.
            quoted.Append('\\', argument[i] == '"' ? backslashes * 2 + 1 : backslashes).Append(argument[i]);
        }
        return quoted.Append('"').ToString();
    }

    public static string Line(IReadOnlyList<string> command) => string.Join(' ', command.Select(Quote));
}

/// <summary>
/// What a harness is given of the environment. The Mac's allowlist (<c>HOME</c>, <c>USER</c>, <c>LOGNAME</c>, <c>TMPDIR</c>, <c>LANG</c>, and a <c>PATH</c> of the harness's
/// own directory then the system's) in the names Windows uses, and nothing else: no token, key, proxy or other program's setting travels to it. A name is passed
/// only when the computer has it.
/// </summary>
public static class AssistEnvironment
{
    // USERPROFILE, USERNAME and TEMP/TMP are HOME, USER/LOGNAME and TMPDIR. APPDATA and LOCALAPPDATA are where Windows keeps a program's per-user settings
    // and caches, which a harness keeps its sign-in or cache in; a program that reads them from the environment and not from Windows would not find them.
    // LANG is passed where the person set one. SystemRoot is added below: it is not the person's but Windows', and many runtimes fail to start or to resolve a name without it.
    private static readonly string[] Passed = ["USERPROFILE", "USERNAME", "TEMP", "TMP", "APPDATA", "LOCALAPPDATA", "LANG"];

    /// <summary>The environment for <paramref name="executable"/>, read through <paramref name="get"/> (the process's own, or a recorded one in a test).</summary>
    public static SortedDictionary<string, string> Build(Func<string, string?> get, string executable)
    {
        var environment = new SortedDictionary<string, string>(StringComparer.OrdinalIgnoreCase);
        foreach (var name in Passed)
        {
            if (get(name) is { Length: > 0 } value) environment[name] = value;
        }
        var system = get("SystemRoot");
        if (string.IsNullOrEmpty(system)) throw new ClientException("Windows did not say where it is installed, so the harness cannot be started.");
        environment["SystemRoot"] = system;
        // The harness's own directory first, so a launcher finds its interpreter beside it; then the system's, which has what every Windows program expects.
        var directory = executable[..Math.Max(0, executable.LastIndexOfAny(['\\', '/']))];
        if (directory.EndsWith(':')) directory += '\\'; // the root of a drive, not the current directory on it
        environment["PATH"] = string.Join(';', new[] { directory, system.TrimEnd('\\') + @"\System32", system.TrimEnd('\\') }.Where(d => d.Length > 0));
        return environment;
    }
}
