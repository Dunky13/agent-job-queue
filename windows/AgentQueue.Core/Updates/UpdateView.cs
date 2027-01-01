using System.Globalization;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Updates;

/// <summary>
/// What the About and updates page shows for the session as it stands, worded: the line under the title of Updates, its tone, whether a progress bar is
/// up and how far it is, the notes of an update that waits, and which buttons act. The page draws this and decides nothing.
/// </summary>
/// <param name="Note">The Mac's note under the version for a build with no published number; null otherwise.</param>
/// <param name="Intro">The Mac's sentence about automatic checks; null where the build cannot check.</param>
/// <param name="Line">The state in a sentence; empty when there is nothing to say.</param>
/// <param name="Progress">How far a download is, 0 to 1; null when no determinate bar is up.</param>
/// <param name="BarName">What the bar is called to a screen reader: the state without its percentage, which is not read out as it moves.</param>
/// <param name="FailureAsked">Whether the failure answers something the person did, which is the only kind that is announced.</param>
public sealed record UpdateView(string Version, string? Note, string? Intro, string Line, Tone Tone, double? Progress, bool Indeterminate, string BarName, string? Notes, string? NotesLink,
    string? Failure, bool FailureAsked, string? LastInstall, string? InstallLabel, bool CanCheck, bool CanInstall, bool CancelShown, bool CanCancel, bool Automatic, bool AutomaticUsable)
{
    public static UpdateView From(UpdateSession session)
    {
        var offer = session.Offer;
        var name = offer is null ? "" : UpdateWords.OfferName(offer);
        var version = UpdateWords.VersionLine(session.Build.Version, session.Build.Build, session.Build.Published);
        var available = offer is null ? "" : Words.Fill(UpdateWords.AvailableLine, name);
        var cancelling = session.Cancelling;
        var (line, tone, progress, indeterminate, barName) = session.State switch
        {
            UpdateState.Unavailable => (session.UnavailableReason ?? "", Tone.Neutral, (double?)null, false, ""),
            UpdateState.Checking => (UpdateWords.Checking, Tone.Neutral, null, true, UpdateWords.Checking),
            UpdateState.Current => (UpdateWords.UpToDate, Tone.Positive, null, false, ""),
            UpdateState.Available => (available, Tone.Neutral, null, false, ""),
            UpdateState.Downloading => (Words.Fill(UpdateWords.DownloadingProgress, name, Words.Percent(session.Progress.Share, CultureInfo.CurrentCulture)), Tone.Neutral, session.Progress.Share, false, Words.Fill(UpdateWords.Downloading, name)),
            UpdateState.Verifying => (UpdateWords.Verifying, Tone.Neutral, null, true, UpdateWords.Verifying),
            UpdateState.Waiting => (WaitLine(session.Wait), Tone.Caution, null, true, WaitLine(session.Wait)),
            UpdateState.Starting => (UpdateWords.Starting, Tone.Neutral, null, true, UpdateWords.Starting),
            UpdateState.Failed => (available, Tone.Neutral, null, false, ""),
            _ => ("", Tone.Neutral, null, false, ""),
        };
        // Pressing Cancel says so while the gate is let go of, which can take a moment.
        if (cancelling && session.CancelShown) (line, indeterminate, progress, barName) = (UpdateWords.Cancelling, true, null, UpdateWords.Cancelling);
        var showsOffer = offer is not null && session.State is UpdateState.Available or UpdateState.Failed;
        return new UpdateView(version, session.Build.Build < 1 ? UpdateWords.NoBuildNumber : null, session.UnavailableReason is null ? UpdateWords.Intro : null, line, tone, progress, indeterminate, barName,
            showsOffer && offer!.Notes.Length > 0 ? offer.Notes : null, showsOffer ? offer!.ReleaseUrl : null, session.Failure, session.FailureAsked, session.LastInstall,
            showsOffer ? UpdateWords.InstallLabel(offer!) : null, session.CanCheck, session.CanInstall, session.CancelShown, session.CanCancel, session.Automatic, session.UnavailableReason is null);
    }

    private static string WaitLine(UpdateWait wait) => wait switch
    {
        UpdateWait.Failed => UpdateWords.WaitingFailed,
        UpdateWait.Draining => UpdateWords.Draining,
        _ => UpdateWords.WaitingRefused,
    };
}
