using System.Diagnostics;
using System.Globalization;
using System.Text.Json;
using System.Text.RegularExpressions;

namespace AgentQueue.Core.Shell;

/// <summary>
/// One crash as it may leave the computer: which build, the exception types with their result codes, and the method names of the stack. The app writes exactly these
/// from the exception object when it crashes (<see cref="CrashLog.Line"/>), as one line of their own file, and only that file is read back: a message, a path, an
/// argument or a job's words are in the text log beside it and never in here.
/// </summary>
public sealed partial record CrashEntry(string? Version, string? Build, IReadOnlyList<string> Types, IReadOnlyList<string> Frames)
{
    public const int MaximumReportCharacters = 55_000;
    private const int SummaryFrames = 12, SignatureFrames = 3;

    /// <summary>The innermost type and the first frames, the app's own first, with the compiler's ordinals taken out so the same bug gives the same text in every build.</summary>
    public string Signature
    {
        get
        {
            var own = Frames.Where(f => f.StartsWith("AgentQueue.", StringComparison.Ordinal)).ToList();
            var text = string.Join(" > ", new[] { Types[^1] }.Concat((own.Count > 0 ? own : Frames).Take(SignatureFrames).Select(Plain)));
            return text.Length > ProblemReport.MaximumSignatureLength ? text[..ProblemReport.MaximumSignatureLength] : text;
        }
    }

    /// <summary>What the prompt shows and the form is prefilled with. <paramref name="now"/> says what the crash did not: the system and the computer.</summary>
    public string Summary(ProblemReport now) => Text(now, SummaryFrames);

    /// <summary>What goes on the clipboard: every frame, within GitHub's body limit, fenced so that the issue shows the names as they are.</summary>
    public string FullReport(ProblemReport now)
    {
        const string Open = "```text\n", Close = "\n```";
        var text = Text(now, int.MaxValue);
        var room = MaximumReportCharacters - Open.Length - Close.Length;
        return Open + (text.Length > room ? text[..room] : text) + Close;
    }

    /// <summary>The crashed build, since the app may have been updated since; never the running one for a crash that does not say.</summary>
    public ProblemReport Environment(ProblemReport now) => now with { Version = Version ?? "unknown", Build = Build ?? "unknown" };

    private string Text(ProblemReport now, int frames) =>
        string.Join("\n", new[] { Environment(now).Describe(this), "Stack:" }.Concat(Frames.Take(frames).Select((f, i) => $"{i.ToString(CultureInfo.InvariantCulture)}  {f}")));

    // "Type.<Run>d__9.MoveNext", "Type.<>c__DisplayClass1_0.<Ask>b__0" and local functions, as the method a person wrote.
    private static string Plain(string frame) => Lambda().Replace(Machine().Replace(Closure().Replace(frame, ""), "${name}"), "${name}");

    [GeneratedRegex(@"<>c(?:__DisplayClass[0-9_]+)?\.")]
    private static partial Regex Closure();

    [GeneratedRegex(@"<(?<name>\w+)>d__\d+\.MoveNext")]
    private static partial Regex Machine();

    [GeneratedRegex(@"<(?<name>\w+)>[bg]__[\w|]+")]
    private static partial Regex Lambda();
}

/// <summary>Writes the app's crashes and finds the newest one that was not offered yet.</summary>
public static partial class CrashLog
{
    /// <summary>Without a marker, only crashes this recent are offered (the Mac's first scan).</summary>
    public static readonly TimeSpan FirstScan = TimeSpan.FromDays(7);

    private const int MostExceptions = 20, MostFrames = 200;

    private sealed record Record(string? At, string? Version, string? Build, List<string?>? Types, List<string?>? Frames);

    /// <summary>The line for a crash, from the exception itself: nothing of its message or of the files it names.</summary>
    public static string Line(DateTimeOffset at, string version, string build, Exception error)
    {
        List<string?> types = [], frames = [];
        var seen = 0;
        void Visit(Exception one)
        {
            if (++seen > MostExceptions) return;
            var type = one.GetType();
            // A type from elsewhere is named by the nearest base that is the platform's or the app's.
            while (!TypeName().IsMatch(type.FullName ?? "") && type.BaseType is { } parent) type = parent;
            types.Add($"{type.FullName} (0x{one.HResult:X8})");
            IEnumerable<Exception> inner = one is AggregateException many ? many.InnerExceptions : one.InnerException is { } next ? [next] : [];
            foreach (var cause in inner) Visit(cause);
            // The innermost stack first, as the exception prints it.
            foreach (var frame in new StackTrace(one).GetFrames())
            {
                if (frame.GetMethod() is not { DeclaringType: { } owner } method) continue;
                if (owner.IsConstructedGenericType) owner = owner.GetGenericTypeDefinition();
                var name = $"{owner.FullName?.Replace('+', '.')}.{method.Name}";
                if (frames.Count < MostFrames && FrameName().IsMatch(name)) frames.Add(name);
            }
        }
        Visit(error);
        return JsonSerializer.Serialize(new Record(at.ToString("O", CultureInfo.InvariantCulture), version, build, types, frames));
    }

    /// <summary>
    /// The newest crash written after the one <paramref name="marker"/> names, and the marker to keep: the last of the file, so nothing is offered twice.
    /// Newness is the order in the file, which a changed clock cannot upset. A line that cannot be read (torn, or the first of a cut-off tail) is no crash.
    /// </summary>
    public static (CrashEntry? Offer, string? Marker) Newest(string lines, string? marker, DateTimeOffset now)
    {
        var records = lines.Split('\n', StringSplitOptions.RemoveEmptyEntries | StringSplitOptions.TrimEntries).Select(Read).OfType<Record>().ToList();
        if (records.Count == 0) return (null, marker);
        var after = records.FindLastIndex(r => r.At == marker);
        CrashEntry? offer = null;
        for (var i = records.Count - 1; i > after && offer is null; i--)
        {
            if (after < 0 && (!DateTimeOffset.TryParse(records[i].At, CultureInfo.InvariantCulture, DateTimeStyles.None, out var at) || at < now - FirstScan)) continue;
            offer = Checked(records[i]);
        }
        return (offer, records[^1].At);
    }

    private static Record? Read(string line)
    {
        try
        {
            return JsonSerializer.Deserialize<Record>(line) is { At: not null } record ? record : null;
        }
        catch (JsonException)
        {
            return null;
        }
    }

    // The same allowlist again on the way out, so that a file someone edited cannot widen it.
    private static CrashEntry? Checked(Record record)
    {
        var types = (record.Types ?? []).OfType<string>().Where(t => CodedType().IsMatch(t)).ToList();
        if (types.Count == 0) return null;
        var frames = (record.Frames ?? []).OfType<string>().Where(f => FrameName().IsMatch(f)).Take(MostFrames).ToList();
        return new CrashEntry(record.Version is { } version && VersionName().IsMatch(version) ? version : null,
            record.Build is { } build && BuildName().IsMatch(build) ? build : null, types, frames);
    }

    // The namespaces of the app and of what it is built on: a name from anywhere else is not copied.
    private const string Known = @"(?:AgentQueue|System|Microsoft|WinRT|Windows|ABI|MS)\.";

    [GeneratedRegex("^" + Known + @"[A-Za-z0-9_.+`]{0,200}Exception\z")]
    private static partial Regex TypeName();

    [GeneratedRegex("^" + Known + @"[A-Za-z0-9_.+`]{0,200}Exception(?: \(0x[0-9A-F]{8}\))?\z")]
    private static partial Regex CodedType();

    [GeneratedRegex("^" + Known + @"[A-Za-z0-9_.+`<>\[\]|,]{1,300}\z")]
    private static partial Regex FrameName();

    [GeneratedRegex(@"^[0-9A-Za-z.+-]{1,32}\z")]
    private static partial Regex VersionName();

    [GeneratedRegex(@"^\d{1,9}\z")]
    private static partial Regex BuildName();
}
