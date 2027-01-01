namespace AgentQueue.Core.Shell;

/// <summary>What a problem report says about the app and the computer, and the link to GitHub's new-issue form that carries it (the Mac's <c>ProblemReport</c>).</summary>
public sealed record ProblemReport(string Version, string Build, string System, string Hardware)
{
    public const string MenuTitle = "Report a Problem…";
    public const string IssuesUrl = "https://github.com/Dunky13/agent-job-queue/issues/new";

    /// <summary>Windows cuts or refuses a longer address somewhere past 2,000 characters on its way to a browser, and nobody would be told.</summary>
    public const int MaximumUrlLength = 1999;
    public const int MaximumTitleLength = 150, MaximumSignatureLength = 500;
    private const int MaximumHardwareLength = 100;

    /// <summary>The maker's and model's names as the firmware has them: no control characters, and short.</summary>
    public static string Clean(string hardware)
    {
        var text = new string([.. hardware.Where(c => !char.IsControl(c))]).Trim();
        return text.Length == 0 ? "unknown" : Cut(text, MaximumHardwareLength);
    }

    /// <summary>Whether an address is this project's new-issue form: the one address the app hands to the browser.</summary>
    public static bool IsForm(Uri address) => address.AbsoluteUri.StartsWith(IssuesUrl + "?", StringComparison.Ordinal);

    /// <summary>
    /// The prefilled form. Its field ids are <c>.github/ISSUE_TEMPLATE/problem.yml</c>'s, shared with the Mac (the one called <c>macos</c> holds the operating
    /// system). The signature is sent as code, so that GitHub shows its angle brackets. What does not fit the link is cut, the summary first, then the signature,
    /// then the title; <paramref name="cut"/> says so where the summary was.
    /// </summary>
    public Uri Url(string title = "", string signature = "", string summary = "", string whatHappened = "", string cut = "[truncated]")
    {
        title = Cut(title, MaximumTitleLength);
        signature = Cut(signature, MaximumSignatureLength);
        var (kept, keptSignature, keptTitle) = (summary.Length, signature.Length, title.Length);
        while (true)
        {
            var link = Link(Cut(title, keptTitle), Cut(signature, keptSignature), kept == summary.Length ? summary : (Cut(summary, kept) + "\n" + cut).TrimStart(), whatHappened);
            var over = link.Length - MaximumUrlLength;
            // Each dropped character costs up to 9 encoded bytes, so shrink in proportion to the overshoot.
            var step = Math.Max(1, over / 9);
            if (over > 0 && kept > 0) kept = Math.Max(0, kept - step);
            else if (over > 0 && keptSignature > 0) keptSignature = Math.Max(0, keptSignature - step);
            else if (over > 0 && keptTitle > 0) keptTitle = Math.Max(0, keptTitle - step);
            else return new Uri(link);
        }
    }

    private string Link(string title, string signature, string summary, string whatHappened) => IssuesUrl + "?" + string.Join('&', new[]
    {
        ("template", "problem.yml"), ("title", title.Length == 0 ? "Problem: " : title), ("what_happened", whatHappened),
        ("app_version", $"{Version} (build {Build})"), ("macos", System), ("hardware", Hardware), ("signature", signature.Length == 0 ? "" : $"`` {signature} ``"), ("summary", summary),
    }.Where(f => f.Item2.Length > 0).Select(f => $"{f.Item1}={Uri.EscapeDataString(f.Item2)}"));

    // Never through the middle of a surrogate pair, which could not be encoded.
    private static string Cut(string text, int length) =>
        text.Length <= length ? text : text[..(length > 0 && char.IsHighSurrogate(text[length - 1]) ? length - 1 : length)];

    public string Describe(CrashEntry crash) => $"AgentQueue {Version} (build {Build})\nSystem: {System}, {Hardware}\nException: {string.Join(" > ", crash.Types)}";
}
