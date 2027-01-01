namespace AgentQueue.Core.Shell;

/// <summary>
/// The words of the setup page. The title, the line under it, the headline over the requirements and the buttons are the Mac's
/// (<c>QueueBootstrapView</c> and <c>QueueBootstrapModel</c> in <c>native/Setup/AgentBootstrap.swift</c>, which a test reads). What the Mac has
/// no word for is Windows only and pending owner review: the all-good state, the unavailable check, the wait that ran out and the
/// notification-area lines. The requirements themselves, with their reasons and recoveries, are Go's own words.
/// </summary>
public static class SetupWords
{
    // The Mac's.
    public const string Title = "Set up Agent Queue";
    public const string Subtitle = "Existing jobs, history and credentials are preserved.";
    public const string Checking = "Checking installation requirements…";
    public const string Review = "Review these requirements before continuing.";
    public const string Quit = "Quit";
    public const string CheckAgain = "Check again";

    // Windows only.
    public const string Ready = "Agent Queue is set up.";
    public const string ReadyDetail = "The installation is sound and nothing is waiting.";
    public const string Done = "Done";
    public const string Stalled = "Setup is still waiting. Agent Queue asks again by itself and starts once the wait is over, or select Check again.";
    public const string DownloadRelease = "Download current release";
    public const string Unavailable = "Setup could not check the installation.";
    public const string NotStarted = "Agent Queue could not start its helpers.";
    public const string Mismatch = "The helpers on disk are not this version of Agent Queue.";
    public const string ShowFile = "Show affected file";

    /// <summary>What Go says of a program of the installation that is not there (internal/backend/install_windows.go); the app says it itself only when <c>agent-heavy.exe</c> is the one missing, because then Go cannot be asked.</summary>
    public const string MissingFileTitle = "Agent Queue is missing a file";

    public static string MissingFileDetail(string name) => $"{name} is missing from the install folder. Run the installer again to put it back.";
    public const string OpenFailed = "Cannot open that: {}";

    /// <summary>The Mac's address for Download the correct release; Go's recovery "download-release" opens it.</summary>
    public const string ReleasesUrl = "https://github.com/Dunky13/agent-job-queue/releases";

    /// <summary>The Linux app's line for a check that cannot answer; the notification-area menu and the page's detail say it.</summary>
    public static string CouldNotCheck(string cause) => $"Setup failed: {cause}";

    public static string TrayAttention(string reason) => $"Setup needs attention: {reason}";

    public static string TrayWaiting(string reason) => $"Setup is waiting: {reason}";

    /// <summary>What a screen reader is told when a check ends: the headline, and how many requirements need a decision.</summary>
    public static string Announcement(string headline, int issues) => issues switch
    {
        0 => headline,
        1 => $"{headline} 1 requirement needs your attention.",
        _ => $"{headline} {issues} requirements need your attention.",
    };

    /// <summary>The name a screen reader gives an issue: its title and what it says, in the order they are read.</summary>
    public static string IssueName(string title, string detail) => $"{title}. {detail}";
}
