using AgentQueue.Core.Cli;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Updates;

public enum UpdateState { Unavailable, Idle, Checking, Current, Available, Downloading, Verifying, Waiting, Starting, Failed }

/// <summary>Why a ready update is not restarting yet: the queue is being closed to new jobs, or the Mac's two words (<c>QueueUpdateWait</c>).</summary>
public enum UpdateWait { None, Draining, Refused, Failed }

/// <summary>
/// Everything the page, the notification and the notification-area menu show about updates, and the one flow that changes it: check, download, Go's restart gate,
/// the installer, the app's quit. It decides nothing about the queue (Go's gate does) and nothing about trust (NetSparkle's verifier and <see cref="UpdateInstaller"/> do);
/// it keeps the order and says what happened. A failure at any step leaves the installed app as it was and says why. One operation runs at a time.
/// Cancel wins until the moment the installer is committed to start; from then on it is not offered.
/// </summary>
public sealed class UpdateSession
{
    public static readonly TimeSpan Interval = TimeSpan.FromHours(24);
    public static readonly TimeSpan GateRetry = TimeSpan.FromMinutes(1);

    private readonly UpdateBuild build;
    private readonly string? unavailable;
    private readonly IUpdateSource source;
    private readonly IUpdateInstaller installer;
    private readonly IUpdateGate gate;
    private readonly IUpdateStore store;
    private readonly Func<bool> installationIncomplete;
    private readonly Func<DateTimeOffset> now;
    private readonly Action quit;
    private readonly Func<TimeSpan, CancellationToken, Task> delay;
    // State, the running install and the flags below change under this lock; the settings under their own, so a check that is finishing can never write an older choice back.
    private readonly object sync = new();
    private readonly object settingsLock = new();
    private CancellationTokenSource? running;
    private TaskCompletionSource? installEnded;
    private volatile UpdateSettings settings;
    private bool committing, cancelling, saveFailed;

    public UpdateSession(UpdateBuild build, bool testHooks, IUpdateSource source, IUpdateInstaller installer, IUpdateGate gate, IUpdateStore store, Func<bool> installationIncomplete,
        Func<DateTimeOffset> now, Action quit, Func<TimeSpan, CancellationToken, Task>? delay = null)
    {
        this.build = build;
        unavailable = UpdatePolicy.UnavailableReason(build, testHooks);
        this.source = source;
        this.installer = installer;
        this.gate = gate;
        this.store = store;
        this.installationIncomplete = installationIncomplete;
        this.now = now;
        this.quit = quit;
        this.delay = delay ?? Task.Delay;
        settings = store.Load();
        State = unavailable is null ? UpdateState.Idle : UpdateState.Unavailable;
    }

    /// <summary>Raised after any change, from whichever thread made it.</summary>
    public event Action? Changed;

    /// <summary>A newer build was found by a scheduled check that has not told the person yet: send the notification once.</summary>
    public event Action<UpdateOffer>? Announce;

    /// <summary>The notification is no longer true (the build is current, or its install began): take it back.</summary>
    public event Action? Withdraw;

    public UpdateBuild Build => build;
    public UpdateState State { get; private set; }
    public UpdateOffer? Offer { get; private set; }
    public UpdateWait Wait { get; private set; }
    public UpdateProgress Progress { get; private set; }

    /// <summary>The sentence for a failure, already worded; null when nothing failed.</summary>
    public string? Failure { get; private set; }

    /// <summary>Whether the person asked for what failed (the button, Install, their choice): only then is the failure announced to a screen reader.</summary>
    public bool FailureAsked { get; private set; }

    /// <summary>The Mac's reason this build does not check, or null if it may.</summary>
    public string? UnavailableReason => unavailable;

    public bool Automatic => settings.Automatic;

    /// <summary>The update that was started and did not finish installing, told until the next install or check.</summary>
    public string? LastInstall { get; private set; }

    public bool Busy => State is UpdateState.Checking or UpdateState.Downloading or UpdateState.Verifying or UpdateState.Waiting or UpdateState.Starting;
    public bool CanCheck => unavailable is null && !Busy;
    public bool CanInstall => unavailable is null && Offer is not null && State is UpdateState.Available or UpdateState.Failed;

    /// <summary>Whether Cancel is on the page: while the update downloads, is looked at or waits for Go, and until the installer is committed to start.</summary>
    public bool CancelShown { get { lock (sync) return !committing && State is UpdateState.Downloading or UpdateState.Verifying or UpdateState.Waiting; } }

    /// <summary>Whether Cancel can be pressed: it is shown, and has not been pressed already (ending the wait can take a moment).</summary>
    public bool CanCancel { get { lock (sync) return CancelShown && !cancelling; } }

    public bool Cancelling { get { lock (sync) return cancelling; } }

    private void Set(Action change)
    {
        lock (sync) change();
        Changed?.Invoke();
    }

    /// <summary>
    /// Read, change, save and keep the settings as one step. <paramref name="mustSave"/>: a change that cannot be saved is not made and its reason is returned (the person's choice);
    /// otherwise it is kept for this run and the next start asks again (a timestamp).
    /// </summary>
    private string? Change(Func<UpdateSettings, UpdateSettings> change, bool mustSave)
    {
        lock (settingsLock)
        {
            var next = change(settings);
            try
            {
                store.Save(next);
            }
            catch (Exception error) when (error is IOException or UnauthorizedAccessException)
            {
                if (mustSave) return error.Message;
            }
            settings = next;
            return null;
        }
    }

    /// <summary>Changes the automatic-check choice. A choice that cannot be saved is not made, and says why.</summary>
    public void SetAutomatic(bool allowed)
    {
        if (Change(s => s with { Automatic = allowed }, mustSave: true) is { } reason)
        {
            Set(() => (Failure, FailureAsked, saveFailed) = (Words.Fill(UpdateWords.SaveFailed, reason), true, true));
            return;
        }
        Set(() =>
        {
            if (saveFailed) (Failure, saveFailed) = (null, false);
        });
        if (!allowed) Withdraw?.Invoke();
    }

    /// <summary>Whether a scheduled check is due: allowed, not already busy, and a day since the last attempt (a clock set back counts as due).</summary>
    public bool IsDue()
    {
        if (unavailable is not null || !settings.Automatic || Busy) return false;
        var last = settings.LastChecked;
        return last is null || now() < last || now() - last >= Interval;
    }

    /// <summary>The scheduled check, which the app runs at start and then hourly: nothing is read from the network unless one is due.</summary>
    public Task CheckIfDueAsync(CancellationToken cancellation) => IsDue() ? CheckAsync(manual: false, cancellation) : Task.CompletedTask;

    /// <summary>One check. <paramref name="manual"/> is the button: it tells the person what it found, and a scheduled one tells them through the notification.</summary>
    public async Task CheckAsync(bool manual, CancellationToken cancellation)
    {
        if (unavailable is not null) return;
        if (installationIncomplete())
        {
            if (manual) Set(() => (State, Failure, FailureAsked) = (UpdateState.Failed, UpdateWords.IncompleteInstallation, true));
            return;
        }
        lock (sync)
        {
            // Consent is read here, where the request is about to be made: a scheduled check never goes out after the person turned checks off.
            if (Busy || (!manual && !settings.Automatic)) return;
            State = UpdateState.Checking;
            Failure = null;
        }
        Changed?.Invoke();
        UpdateCheck result;
        try
        {
            result = await source.CheckAsync(cancellation).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (cancellation.IsCancellationRequested)
        {
            Set(() => State = Offer is null ? UpdateState.Idle : UpdateState.Available);
            return;
        }
        catch (Exception error)
        {
            // Every other way a check can end is a failure the page says, never a check that stays busy.
            result = UpdateCheck.Failed(error is UpdateRefusal ? error.Message : UpdateWords.Unexpected);
        }
        _ = Change(s => s with { LastChecked = now() }, mustSave: false);
        UpdateOffer? announce = null;
        var withdraw = false;
        lock (sync)
        {
            switch (result.Kind)
            {
                case UpdateCheckKind.Available:
                    Offer = result.Offer;
                    State = UpdateState.Available;
                    // A check that finishes after the person turned checks off tells nobody.
                    if (!manual && settings.Automatic && result.Offer!.Build > settings.NotifiedBuild) announce = result.Offer;
                    break;
                case UpdateCheckKind.Current:
                    Offer = null;
                    State = UpdateState.Current;
                    LastInstall = null;
                    withdraw = true;
                    break;
                default:
                    State = UpdateState.Failed;
                    Failure = Words.Fill(UpdateWords.CheckFailed, result.Reason ?? UpdateWords.Unexpected);
                    FailureAsked = manual;
                    break;
            }
        }
        if (announce is not null) _ = Change(s => s with { NotifiedBuild = announce.Build }, mustSave: false);
        Changed?.Invoke();
        if (announce is not null) Announce?.Invoke(announce);
        if (withdraw) Withdraw?.Invoke();
    }

    /// <summary>Ends the download or the wait for the gate, and lifts the drain the gate began. Acts only while Cancel is offered; the installer, once committed, is not stopped.</summary>
    public void Cancel()
    {
        lock (sync)
        {
            if (!CanCancel || running is null) return;
            cancelling = true;
            running.Cancel();
        }
        Changed?.Invoke();
    }

    /// <summary>
    /// The app is quitting for its own reasons: an install that is downloading or waiting is cancelled, and this returns when it has given the drain back (so
    /// <c>update-gate cancel</c> reaches a live daemon) or after <paramref name="limit"/>. An install that is committed to start is its own quit and is left alone.
    /// </summary>
    public async Task CancelForQuitAsync(TimeSpan limit)
    {
        Task ended;
        lock (sync)
        {
            if (running is null || committing || installEnded is null) return;
            cancelling = true;
            running.Cancel();
            ended = installEnded.Task;
        }
        try
        {
            await ended.WaitAsync(limit, CancellationToken.None).ConfigureAwait(false);
        }
        catch (TimeoutException)
        {
            // The quit is bounded; the gate's own process ends with this one (its Job Object), and the next start releases the drain.
        }
    }

    /// <summary>The whole install: download, verify, wait for Go's gate, start the installer, quit. Returns when it ended or the app is quitting.</summary>
    public async Task InstallAsync()
    {
        UpdateOffer offer;
        using var cancellation = new CancellationTokenSource();
        var ended = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        lock (sync)
        {
            if (!CanInstall || Offer is null) return;
            offer = Offer;
            running = cancellation;
            installEnded = ended;
            committing = cancelling = false;
            State = UpdateState.Downloading;
            Progress = new UpdateProgress(0, offer.Length);
            Failure = null;
            LastInstall = null;
            Wait = UpdateWait.None;
        }
        Changed?.Invoke();
        var session = Guid.NewGuid().ToString("N");
        var gateStarted = false;
        try
        {
            if (installationIncomplete()) throw new UpdateRefusal(UpdateWords.IncompleteInstallation);
            var path = await source.DownloadAsync(offer, new Progress<UpdateProgress>(p => Set(() => Progress = p)), cancellation.Token).ConfigureAwait(false);
            Set(() => State = UpdateState.Verifying);
            // The first look, before the queue is asked to do anything: a download that would be refused never closes intake.
            installer.Check(offer, path);
            // A drain an earlier, failed cancel left is lifted first: Go keeps the first session's marker, so a new session could not give it back.
            await ReleaseQuietlyAsync().ConfigureAwait(false);
            gateStarted = true;
            await WaitForGateAsync(session, cancellation.Token).ConfigureAwait(false);
            // The commit point: a Cancel that came before it wins, and after it none is offered. Taken under the lock, so no Cancel falls between the look and the state.
            lock (sync)
            {
                cancellation.Token.ThrowIfCancellationRequested();
                (committing, State, Wait) = (true, UpdateState.Starting, UpdateWait.None);
            }
            Changed?.Invoke();
            // The marker comes first: the next start finds it either installed or not, and says which.
            _ = Change(s => s with { PendingBuild = offer.Build, PendingVersion = offer.Version }, mustSave: false);
            Withdraw?.Invoke();
            try
            {
                installer.VerifyAndStart(offer, path);
            }
            catch
            {
                _ = Change(s => s with { PendingBuild = 0, PendingVersion = null }, mustSave: false);
                throw;
            }
            quit();
        }
        catch (OperationCanceledException) when (cancellation.IsCancellationRequested)
        {
            var kept = gateStarted && !await CancelGateAsync(session).ConfigureAwait(false);
            Set(() => (State, Wait, Failure, FailureAsked, cancelling) = (UpdateState.Available, UpdateWait.None, kept ? UpdateWords.DrainStays : null, kept, false));
        }
        catch (Exception error)
        {
            // Any failure, expected or not, leaves the updater usable: busy is never the last state, and a gate that was started is always given back.
            var kept = gateStarted && !await CancelGateAsync(session).ConfigureAwait(false) ? " " + UpdateWords.DrainStays : "";
            var reason = error is UpdateRefusal or ClientException or IOException ? error.Message : UpdateWords.Stopped;
            Set(() => (State, Wait, Failure, FailureAsked, committing, cancelling) = (UpdateState.Failed, UpdateWait.None, Words.Fill(UpdateWords.InstallFailed, reason) + kept, true, false, false));
        }
        finally
        {
            lock (sync)
            {
                running = null;
                installEnded = null;
            }
            ended.TrySetResult();
        }
    }

    /// <summary>Runs Go's gate until it says ready, starting it again after a minute if it ends without; each phase is what the page and the menu show.</summary>
    private async Task WaitForGateAsync(string session, CancellationToken cancellation)
    {
        while (true)
        {
            GateResult result;
            try
            {
                result = await gate.RunAsync(session, line =>
                {
                    // The queue is closed to new jobs from the first line on, which the person is told; "waiting" is the Mac's refusal of a restart that would lose a starting job.
                    if (line.Phase == "draining") Set(() => (State, Wait) = (UpdateState.Waiting, Wait == UpdateWait.Refused ? UpdateWait.Refused : UpdateWait.Draining));
                    else if (line.Phase == "waiting") Set(() => (State, Wait) = (UpdateState.Waiting, UpdateWait.Refused));
                }, cancellation).ConfigureAwait(false);
            }
            catch (UpdateRefusal)
            {
                result = GateResult.Ended;
            }
            if (result == GateResult.Ready) return;
            Set(() => (State, Wait) = (UpdateState.Waiting, UpdateWait.Failed));
            await delay(GateRetry, cancellation).ConfigureAwait(false);
        }
    }

    /// <summary>Gives the drain back; false when Go could not be asked (the queue then stays closed to new jobs until the drain ends, up to four hours, or the next start releases it).</summary>
    private async Task<bool> CancelGateAsync(string session)
    {
        try
        {
            await gate.CancelAsync(session).ConfigureAwait(false);
            return true;
        }
        catch (ClientException)
        {
            return false;
        }
    }

    private async Task ReleaseQuietlyAsync()
    {
        try
        {
            await gate.ReleaseAsync().ConfigureAwait(false);
        }
        catch (ClientException)
        {
            // Nothing to lift, or Go could not be asked: the drain ends on its own, and the next start asks again.
        }
    }

    /// <summary>
    /// Run once after the helpers are up. The drain Go's own marker names is given back on every start, as the Mac does: <c>update-gate release</c> only lifts a drain an update
    /// flow began, so it is nothing when there is none, and it is what ends one whose app was quit, killed or crashed while the update waited. If an update was started, it is
    /// installed when this build is at least that one; otherwise the installer did not finish, which is told. The installed app was working in both cases.
    /// </summary>
    public async Task AfterStartAsync()
    {
        var pending = settings;
        if (pending.PendingBuild != 0)
        {
            _ = Change(s => s with { PendingBuild = 0, PendingVersion = null }, mustSave: false);
            if (build.Build < pending.PendingBuild)
            {
                var target = Words.Fill(UpdateWords.Build, pending.PendingVersion ?? UpdateWords.UnknownVersion, pending.PendingBuild.ToString(System.Globalization.CultureInfo.InvariantCulture), "");
                Set(() => LastInstall = Words.Fill(UpdateWords.LastInstallFailed, target));
            }
        }
        await ReleaseQuietlyAsync().ConfigureAwait(false);
        // What an update left in the private folder is of no use now: the installer ran, or it did not and the next download starts over.
        source.Forget();
    }
}

/// <summary>What the notification-area menu and the panel add for updates, as data they draw, so a menu that replaces it takes the same lines.</summary>
/// <param name="InstallTitle">"Install Update 0.1.0 · build 7…" while an update is waiting to be installed; null otherwise.</param>
/// <param name="WaitingLine">The Mac's "Update ready: waiting for starting jobs before it restarts" line (or its two siblings) while the gate holds the restart; null otherwise.</param>
public sealed record TrayUpdateLines(string? InstallTitle, string? WaitingLine)
{
    public static TrayUpdateLines None { get; } = new(null, null);

    public static TrayUpdateLines From(UpdateSession session)
    {
        var install = session.Offer is { } offer && session.State is UpdateState.Available or UpdateState.Failed ? UpdateWords.InstallLabel(offer) : null;
        var waiting = session.State == UpdateState.Waiting ? session.Wait switch
        {
            UpdateWait.Failed => UpdateWords.WaitingFailed,
            UpdateWait.Draining => UpdateWords.Draining,
            _ => UpdateWords.WaitingRefused,
        } : null;
        return new TrayUpdateLines(install, waiting);
    }
}
