using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Updates;

/// <summary>
/// What the About and updates page shows for the session as it stands, worded: the line under the title of Updates, its tone, whether a progress bar is
/// up and how far it is, the notes of an update that waits, and which buttons act. The page draws this and decides nothing.
/// </summary>
/// <param name="Intro">The Mac's sentence about automatic checks; null where the build cannot check.</param>
/// <param name="Line">The state in a sentence; empty when there is nothing to say.</param>
/// <param name="Progress">How far a download is, 0 to 1; null when no determinate bar is up.</param>
public sealed record UpdateView(string Version, string? Intro, string Line, Tone Tone, double? Progress, bool Indeterminate, string? Notes, string? NotesLink, string? Failure, string? LastInstall,
    string? InstallLabel, bool CanCheck, bool CanInstall, bool CanCancel, bool Automatic, bool AutomaticUsable)
{
    public static UpdateView From(UpdateSession session)
    {
        var offer = session.Offer;
        var name = offer is null ? "" : UpdateWords.OfferName(offer);
        var version = UpdateWords.VersionLine(session.Build.Version, session.Build.Build, session.Build.Published);
        var available = offer is null ? "" : Words.Fill(UpdateWords.AvailableLine, name);
        var (line, tone, progress, indeterminate) = session.State switch
        {
            UpdateState.Unavailable => (session.UnavailableReason ?? "", Tone.Neutral, (double?)null, false),
            UpdateState.Checking => (UpdateWords.Checking, Tone.Neutral, null, true),
            UpdateState.Current => (UpdateWords.UpToDate, Tone.Positive, null, false),
            UpdateState.Available => (available, Tone.Neutral, null, false),
            UpdateState.Downloading => (Words.Fill(UpdateWords.DownloadingProgress, name, Words.Percent(session.Progress.Share, System.Globalization.CultureInfo.CurrentCulture)), Tone.Neutral, session.Progress.Share, false),
            UpdateState.Verifying => (UpdateWords.Verifying, Tone.Neutral, null, true),
            UpdateState.Waiting => (session.Wait == UpdateWait.Failed ? UpdateWords.WaitingFailed : UpdateWords.WaitingRefused, Tone.Caution, null, true),
            UpdateState.Starting => (UpdateWords.Starting, Tone.Neutral, null, true),
            UpdateState.Failed => (available, Tone.Neutral, null, false),
            _ => ("", Tone.Neutral, null, false),
        };
        var showsOffer = offer is not null && session.State is UpdateState.Available or UpdateState.Failed;
        return new UpdateView(version, session.UnavailableReason is null ? UpdateWords.Intro : null, line, tone, progress, indeterminate,
            showsOffer && offer!.Notes.Length > 0 ? offer.Notes : null, showsOffer ? offer!.ReleaseUrl : null, session.Failure, session.LastInstall,
            showsOffer ? UpdateWords.InstallLabel(offer!) : null, session.CanCheck, session.CanInstall, session.CanCancel, session.Automatic, session.UnavailableReason is null);
    }
}
