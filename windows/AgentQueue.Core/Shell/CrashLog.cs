using System.Globalization;
using System.Text.RegularExpressions;

namespace AgentQueue.Core.Shell;

/// <summary>
/// One crash from the app's <c>crash.log</c>, holding only what may leave the computer: when, which build, the exception types and the method names of the stack. It is
/// an allowlist, as the Mac's report is: a message, a path, an argument or any other text of the log is never read into it, so a user or machine name, a token or a
/// job's words have no way out.
/// </summary>
public sealed record CrashEntry(string Stamp, string? Version, string? Build, IReadOnlyList<string> Types, IReadOnlyList<string> Frames)
{
    public const int MaximumReportCharacters = 55_000;
    private const int SummaryFrames = 12, SignatureFrames = 3;

    /// <summary>The exception types and the first frames, the app's own first, so the same bug gives the same text for everyone.</summary>
    public string Signature
    {
        get
        {
            var own = Frames.Where(f => f.StartsWith("AgentQueue.", StringComparison.Ordinal)).ToList();
            var text = string.Join(" > ", new[] { Types[^1] }.Concat((own.Count > 0 ? own : Frames).Take(SignatureFrames)));
            return text.Length > ProblemReport.MaximumSignatureLength ? text[..ProblemReport.MaximumSignatureLength] : text;
        }
    }

    /// <summary>What the prompt shows and the form is prefilled with. <paramref name="now"/> says what the crash did not: the system and the computer.</summary>
    public string Summary(ProblemReport now) => Text(now, SummaryFrames);

    /// <summary>What goes on the clipboard: every frame, within GitHub's body limit.</summary>
    public string FullReport(ProblemReport now)
    {
        var text = Text(now, int.MaxValue);
        return text.Length > MaximumReportCharacters ? text[..MaximumReportCharacters] : text;
    }

    /// <summary>The crashed build where the log says it, since the app may have been updated since.</summary>
    public ProblemReport Environment(ProblemReport now) => now with { Version = Version ?? now.Version, Build = Build ?? now.Build };

    private string Text(ProblemReport now, int frames) =>
        string.Join("\n", new[] { Environment(now).Describe(this), "Stack:" }.Concat(Frames.Take(frames).Select((f, i) => $"{i.ToString(CultureInfo.InvariantCulture)}  {f}")));
}

/// <summary>Finds the newest crash of the app that was not offered yet.</summary>
public static partial class CrashLog
{
    /// <summary>Without a marker, only crashes this recent are offered (the Mac's first scan).</summary>
    public static readonly TimeSpan FirstScan = TimeSpan.FromDays(7);

    /// <summary>
    /// The newest crash written after the entry <paramref name="marker"/> names, and the marker to keep: the last entry of the log, so nothing is offered twice.
    /// Newness is the order in the file, which a changed clock cannot upset. Lines the app wrote about something it handled are not crashes.
    /// </summary>
    public static (CrashEntry? Offer, string? Marker) Newest(string log, string? marker, DateTimeOffset now)
    {
        var headers = Header().Matches(log);
        if (headers.Count == 0) return (null, marker);
        var after = -1;
        for (var i = headers.Count - 1; i >= 0 && after < 0; i--)
        {
            if (headers[i].Groups["stamp"].Value == marker) after = i;
        }
        CrashEntry? offer = null;
        for (var i = headers.Count - 1; i > after && offer is null; i--)
        {
            var stamp = headers[i].Groups["stamp"].Value;
            if (after < 0 && (!DateTimeOffset.TryParse(stamp, CultureInfo.InvariantCulture, DateTimeStyles.None, out var at) || at < now - FirstScan)) continue;
            var start = headers[i].Index + headers[i].Length;
            offer = Parse(stamp, log[start..(i + 1 < headers.Count ? headers[i + 1].Index : log.Length)]);
        }
        return (offer, headers[^1].Groups["stamp"].Value);
    }

    private static CrashEntry? Parse(string stamp, string body)
    {
        if (body.StartsWith("(handled)", StringComparison.Ordinal)) return null;
        var built = Built().Match(body);
        if (built.Success) body = body[built.Length..];
        var first = FirstType().Match(body);
        if (!first.Success) return null;
        var types = new[] { first.Groups["type"].Value }.Concat(InnerType().Matches(body).Select(m => m.Groups["type"].Value)).ToList();
        var frames = Frame().Matches(body).Select(m => m.Groups["method"].Value).ToList();
        return new CrashEntry(stamp, built.Success ? built.Groups["version"].Value : null, built.Success ? built.Groups["build"].Value : null, types, frames);
    }

    // The namespaces of the app and of what it is built on: a name from anywhere else is not copied.
    private const string Known = @"(?:AgentQueue|System|Microsoft|WinRT|Windows|ABI|MS)\.";

    [GeneratedRegex(@"^(?<stamp>\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{7}[+-]\d\d:\d\d) ", RegexOptions.Multiline)]
    private static partial Regex Header();

    [GeneratedRegex(@"^\(version (?<version>[0-9A-Za-z.+-]{1,32}) build (?<build>\d{1,9})\) ")]
    private static partial Regex Built();

    [GeneratedRegex(@"^(?<type>" + Known + @"[A-Za-z0-9_.+`]{0,200}Exception)\b")]
    private static partial Regex FirstType();

    [GeneratedRegex(@"---> (?<type>" + Known + @"[A-Za-z0-9_.+`]{0,200}Exception)\b")]
    private static partial Regex InnerType();

    [GeneratedRegex(@"^ +at (?<method>" + Known + @"[A-Za-z0-9_.+`<>\[\]|,]{1,300})\(", RegexOptions.Multiline)]
    private static partial Regex Frame();
}
