using System.Globalization;

namespace AgentQueue.Core.Supervision;

/// <summary>
/// Build pinning (ADR 0014, decision 8): the app refuses to launch <c>supervise</c> when <c>agent-heavy version
/// --build</c> on disk differs from the app's own build, because an update replaced the files under a running app and
/// the update gate must run first. The words are the Mac's.
/// </summary>
public static class BuildPin
{
    /// <summary>A build number as Go reads one: a positive decimal integer, else 0 (an untracked build).</summary>
    public static int Parse(string? text) =>
        int.TryParse(text?.Trim(), NumberStyles.None, CultureInfo.InvariantCulture, out var value) && value >= 1 ? value : 0;

    /// <summary>What <c>version --build</c> printed, or null when it could not be read at all.</summary>
    public static int? ParseOutput(string? output) =>
        int.TryParse(output?.Trim(), NumberStyles.None, CultureInfo.InvariantCulture, out var value) && value >= 0 ? value : null;

    /// <summary>Null when the helpers may start, else the sentence to show.</summary>
    public static string? Refusal(int? onDisk, int own) => onDisk switch
    {
        null => "The build of the helpers on disk cannot be read, so they were not started. Select Retry to try again.",
        var disk when disk != own => $"The helpers on disk are build {disk} but this app is build {own}. Quit and reopen Agent Queue so the update can finish.",
        _ => null,
    };
}
