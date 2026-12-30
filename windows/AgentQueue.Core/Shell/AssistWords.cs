using System.Globalization;

namespace AgentQueue.Core.Shell;

/// <summary>
/// The words of Ask agent, as the Mac writes them (<c>native/Assist/Assist.swift</c>). Go decides the report, the exact text, the command, what an answer may
/// hold and every refusal (ADR 0007, ADR 0014); the sheet shows what Go prepared and the effect of a suggestion from the report's own names, never from the
/// harness's words. A constant here is the Mac's sentence unless it sits under "Windows only", which are pending owner review (the handoff lists them).
/// </summary>
public static class AssistWords
{
    public const string Title = "Ask agent";
    public const string Help = "Send a redacted report to your agent harness and review its suggestions";
    public const string Intro = "Your harness reads this report and suggests changes. Nothing changes until you apply a suggestion.";
    public const string Send = "Send", Stop = "Stop", Close = "Close", Apply = "Apply", Cancel = "Cancel";
    public const string Harness = "Harness", Command = "Command", Suggestions = "Suggestions", NoSuggestions = "No suggestions.";
    public const string Custom = "This is a custom command. It runs with your account's permissions and could change files.";
    public const string IncludeNames = "Include names";
    public const string NamesSent = "Project names, group labels and workload titles are sent as they are.";
    public const string NamesHidden = "Projects, groups and workloads are sent as project-1, group-3 and workload-7. Arguments, paths and environment are never sent.";
    public const string Applied = "Applied.";
    public const string Building = "Building the report…";
    public const string NotValid = "The answer is not valid suggestions, so nothing can be applied.";

    // The Mac's refusals of a suggestion Apply could not build, in its words.
    public const string NoGroup = "This suggestion names a group the report did not include.";
    public const string NoWorkload = "This suggestion names a workload that is not in that group.";
    public const string NoName = "This suggestion has no name.", NoLimit = "This suggestion has no limit.", NoHeadroom = "This suggestion has no headroom.", NoPin = "This suggestion has no parameter to pin.";
    public const string NoteOnly = "A note is for reading; there is nothing to apply.";

    // The Mac's harness failures.
    public const string NotAbsolute = "The assist command must start with an absolute path.";
    public const string NoPrivateDirectory = "Could not create a private directory for the harness.";
    public const string NotStopped = "The harness could not be stopped.";
    public const string Overflow = "The harness answer exceeds the 1 MiB limit and was stopped.";

    // Windows only. What no Windows program could start safely: a script (Windows would start a command interpreter for it), a line a command line cannot carry,
    // and a harness Windows could not start.
    public const string NotProgram = "The assist command must be a program (an .exe file), not a script or a shell command.";
    public const string BadArgument = "The assist command holds a character that a command line cannot carry.";
    public const string TooLong = "The assist command is too long for Windows.";

    public static string NotStarted(string detail) => $"Could not start the harness: {detail}";

    /// <summary>What a screen reader is told when an answer arrives, as the outcome of Send: the focus is not moved to a button, so the answer has to be said.</summary>
    public static string Arrived(int count) => count switch { 0 => NoSuggestions, 1 => "1 suggestion.", _ => $"{count} suggestions." };

    public static string Exact(string size) => $"Exact text to send ({size})";

    public static string Waiting(string runner) => $"Waiting for {runner}…";

    public static string Source(string runner) => $"Source: {runner}";

    public static string TimedOut(TimeSpan limit) => limit >= TimeSpan.FromMinutes(2)
        ? $"The harness did not answer within {(int)limit.TotalMinutes} minutes and was stopped."
        : $"The harness did not answer within {(int)Math.Ceiling(limit.TotalSeconds)} seconds and was stopped.";

    public static string Failed(int status, string detail) => $"The harness failed (status {status})." + (detail.Length == 0 ? "" : "\n" + detail);

    /// <summary>What Apply says of a suggestion by its place in the answer: the name a screen reader gives the button, which is unique in the sheet.</summary>
    public static string ApplyName(int index, string effect) => $"Apply suggestion {index + 1}: {effect}";

    // Windows only. The Mac's sheet has no names for its two text blocks, and a text box that holds a long text needs one for a screen reader. Explorer says
    // a size as "12.3 KB" and "1.5 MB", where the Mac says "12 KB".
    public const string ReportName = "The text sent to the harness", RawName = "The start of the answer";

    /// <summary>"12.3 KB": as File Explorer says a size (1,000 to the unit, as the Mac's file style does), in the culture's own number format.</summary>
    public static string Size(long bytes, CultureInfo culture) => bytes switch
    {
        < 1_000 => bytes.ToString("N0", culture) + " bytes",
        < 1_000_000 => (bytes / 1_000.0).ToString("0.#", culture) + " KB",
        _ => (bytes / 1_000_000.0).ToString("0.#", culture) + " MB",
    };

    /// <summary>Learning's own question for the same change: the Mac asks it before a merge or a split from the sheet, in the same words.</summary>
    public static (string Title, string Message, string Action) ShareLearning(string from, string into) =>
        ("Share learning?", $"Move ‘{from}’'s job families into ‘{into}’. Their future predictions will share conservative learning. Commands and exact-variant success counts stay independent.", "Share learning");

    public static (string Title, string Message, string Action) Ungroup(string workload) =>
        ("Ungroup this workload?", $"Move ‘{workload}’ to its own group with all of its variants and measurements. It will stay excluded from automatic grouping. Active jobs continue.", "Ungroup workload");
}
