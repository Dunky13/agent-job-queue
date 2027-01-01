using System.Globalization;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Updates;

/// <summary>
/// The words of Settings > About and updates, the notification and the notification-area lines. What the Mac says is the Mac's (<c>aboutPage</c> in
/// <c>ui-copy.json</c>, and the sentences of <c>AgentUpdates.swift</c>, which a test reads); the Mac's Sparkle says the rest in dialogs of its own, so what a
/// Windows page needs beyond them is Windows only and pending owner review.
/// </summary>
public static class UpdateWords
{
    // The Mac's (ui-copy.json aboutPage).
    public const string About = "About", Version = "Version", UnknownVersion = "Unknown version", Updates = "Updates";
    public const string UntrackedBuild = "{} · untracked build", Build = "{} · build {}{}", UntrackedSuffix = " (untracked)";
    public const string UntrackedReason = "This is an untracked build. Only published builds check for updates.";
    public const string Releases = "Open the releases page", Check = "Check for Updates…", Available = "Agent Queue {} is available";

    // The Mac's, from the Swift source (AgentUpdates.swift).
    public const string TestBuild = "This is a test build, which never checks for updates.";
    public const string Intro = "Agent Queue checks for updates automatically once you allow it. An update is verified, installed in place and the app relaunches. Running jobs keep running through the restart: the queue closes to new jobs for a few seconds and the restarted queue picks them up again.";
    public const string NoBuildNumber = "This installation has no published build number.";
    public const string IncompleteInstallation = "Agent Queue is finishing an incomplete installation. Updates resume once setup completes.";
    public const string WaitingRefused = "Update ready: waiting for starting jobs before it restarts";
    public const string WaitingFailed = "Update ready: could not check the queue before it restarts. Trying again";
    public const string InstallTitle = "Install Update {}…";

    // Windows only, pending owner review.
    public const string NoKey = "This build has no update signing key built in, so it never contacts the update feed.";
    public const string NotHttps = "This build's update feed address is not an HTTPS address, so it never contacts it.";
    public const string Checking = "Checking for updates…";
    public const string UpToDate = "Agent Queue is up to date.";
    public const string AvailableLine = "Agent Queue {} is available.";
    public const string ReleaseNotes = "Open the release notes";
    public const string Downloading = "Downloading Agent Queue {}…";
    public const string Draining = "Update ready: the queue is closed to new jobs while it prepares to restart";
    public const string DrainStays = "The queue could not be reopened and may stay closed to new jobs for a while. Restarting Agent Queue reopens it.";
    public const string Stopped = "Something unexpected stopped the update.";
    public const string Cancelling = "Stopping the update…";
    public const string InstallName = "Install Update";
    public const string DownloadingProgress = "Downloading Agent Queue {}… {}";
    public const string Verifying = "Checking the download…";
    public const string Starting = "Starting the installer. Agent Queue closes and opens again by itself.";
    public const string Cancel = "Cancel";
    public const string CheckFailed = "Could not check for updates. {}";
    public const string InstallFailed = "Could not install the update. {} Agent Queue keeps running this build.";
    public const string LastInstallFailed = "The update to {} did not finish installing. Agent Queue is still on this build.";
    public const string Automatic = "Check for updates automatically";
    public const string AutomaticNote = "Once a day, Agent Queue reads its signed update feed from dunky13.github.io and tells you when a newer build exists. The request shows your internet address and this build's number, and carries no identifier, profile or queue data. An update is downloaded and installed only when you choose Install Update.";
    public const string SaveFailed = "Could not save this choice. {}";
    public const string NotificationBody = "Open Agent Queue to install it, or choose Install Update in the notification-area menu.";
    public const string OpenFailed = "Cannot open the page: {}";
    public const string DiskWrite = "The installer could not be saved in this account's update folder. {}";
    public const string Unexpected = "The update check returned an answer this app does not understand.";

    /// <summary>"0.1.0 · build 6", "0.1.0 · untracked build", "0.1.0 · build 6 (untracked)" for a build that was numbered but not published: the Mac's display.</summary>
    public static string VersionLine(string? version, int build, bool published)
    {
        var label = string.IsNullOrEmpty(version) ? UnknownVersion : version;
        return build < 1
            ? Words.Fill(UntrackedBuild, label)
            : Words.Fill(Build, label, build.ToString(CultureInfo.InvariantCulture), published ? "" : UntrackedSuffix);
    }

    /// <summary>What a newer build is called wherever it is named: its version, and its build because one version has many builds.</summary>
    public static string OfferName(UpdateOffer offer) => Words.Fill(Build, offer.Version, offer.Build.ToString(CultureInfo.InvariantCulture), "");

    public static string InstallLabel(UpdateOffer offer) => Words.Fill(InstallTitle, OfferName(offer));
}
