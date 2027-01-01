using System.Globalization;
using System.Text;

namespace AgentQueue.Core.Shell;

/// <summary>What a problem report says about the app and the computer, and the link to GitHub's new-issue form that carries it (the Mac's <c>ProblemReport</c>).</summary>
public sealed record ProblemReport(string Version, string Build, string System, string Hardware)
{
    public const string MenuTitle = "Report a Problem…";
    public const string IssuesUrl = "https://github.com/Dunky13/agent-job-queue/issues/new";

    /// <summary>GitHub rejects very long query strings with 414; staying well under keeps older proxies happy too.</summary>
    public const int MaximumUrlLength = 8000;
    public const int MaximumTitleLength = 150, MaximumSignatureLength = 500;

    /// <summary>
    /// The prefilled form. Its field ids are <c>.github/ISSUE_TEMPLATE/problem.yml</c>'s, shared with the Mac (the one called <c>macos</c> holds the operating
    /// system). Title and signature are capped, and the summary is cut to what is left of the link's length.
    /// </summary>
    public Uri Url(string title = "", string signature = "", string summary = "", string whatHappened = "")
    {
        title = Cut(title, MaximumTitleLength);
        signature = Cut(signature, MaximumSignatureLength);
        string Link(string text) => IssuesUrl + "?" + string.Join('&', new[]
        {
            ("template", "problem.yml"), ("title", title.Length == 0 ? "Problem: " : title), ("what_happened", whatHappened),
            ("app_version", $"{Version} (build {Build})"), ("macos", System), ("hardware", Hardware), ("signature", signature), ("summary", text),
        }.Where(f => f.Item2.Length > 0).Select(f => $"{f.Item1}={Uri.EscapeDataString(f.Item2)}"));
        var kept = summary.Length;
        var link = Link(summary);
        while (link.Length > MaximumUrlLength && kept > 0)
        {
            // Each dropped character costs up to 9 encoded bytes, so shrink in proportion to the overshoot.
            kept = Math.Max(0, kept - Math.Max(1, (link.Length - MaximumUrlLength) / 9));
            link = Link(kept == 0 ? "" : Cut(summary, kept) + "\n[truncated]");
        }
        return new Uri(link);
    }

    // Never through the middle of a surrogate pair, which could not be encoded.
    private static string Cut(string text, int length) =>
        text.Length <= length ? text : text[..(length > 0 && char.IsHighSurrogate(text[length - 1]) ? length - 1 : length)];

    public string Describe(CrashEntry crash)
    {
        var lines = new StringBuilder();
        lines.Append(CultureInfo.InvariantCulture, $"AgentQueue {Version} (build {Build})\nSystem: {System}, {Hardware}\nException: {string.Join(" > ", crash.Types)}");
        return lines.ToString();
    }
}
