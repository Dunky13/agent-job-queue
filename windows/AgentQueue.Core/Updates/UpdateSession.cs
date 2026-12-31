using AgentQueue.Core.Cli;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Updates;

public enum UpdateState { Unavailable, Idle, Checking, Current, Available, Downloading, Verifying, Waiting, Starting, Failed }

/// <summary>Why a ready update is not restarting yet, in the Mac's two words (<c>QueueUpdateWait</c>).</summary>
public enum UpdateWait { None, Refused, Failed }

/// <summary>
/// Everything the page, the notification and the notification-area menu show about updates, and the one flow that changes it: check, download, Go's restart gate,
/// the installer, the app's quit. It decides nothing about the queue (Go's gate does) and nothing about trust (NetSparkle's verifier and <see cref="UpdateInstaller"/> do);
/// it keeps the order and says what happened. A failure at any step leaves the installed app as it was and says why. One operation runs at a time.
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
    private readonly object sync = new();
    private CancellationTokenSource? running;
    private UpdateSettings settings;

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

    /// <summary>The Mac's reason this build does not check, or null if it may.</summary>
    public string? UnavailableReason => unavailable;

    public bool Automatic => settings.Automatic;

    /// <summary>The update that was started and did not finish installing, told once after the next start.</summary>
    public string? LastInstall { get; private set; }

    public bool Busy => State is UpdateState.Checking or UpdateState.Downloading or UpdateState.Verifying or UpdateState.Waiting or UpdateState.Starting;
    public bool CanCheck => unavailable is null && !Busy;
    public bool CanInstall => unavailable is null && Offer is not null && State is UpdateState.Available or UpdateState.Failed;
    public bool CanCancel => State is UpdateState.Downloading or UpdateState.Verifying or UpdateState.Waiting;

    private void Set(Action change)
    {
        lock (sync) change();
        Changed?.Invoke();
    }

    /// <summary>Changes the automatic-check choice. A choice that cannot be saved is not made, and says why.</summary>
    public void SetAutomatic(bool allowed)
    {
        var next = settings with { Automatic = allowed };
        try
        {
            store.Save(next);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            Set(() => Failure = Words.Fill(UpdateWords.SaveFailed, error.Message));
            return;
        }
        Set(() =>
        {
            settings = next;
            if (Failure?.StartsWith("Could not save", StringComparison.Ordinal) == true) Failure = null;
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
            if (manual) Set(() => (State, Failure) = (UpdateState.Failed, UpdateWords.IncompleteInstallation));
            return;
        }
        lock (sync)
        {
            if (Busy) return;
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
        catch (UpdateRefusal refusal)
        {
            result = UpdateCheck.Failed(refusal.Message);
        }
        Remember(s => s with { LastChecked = now() });
        UpdateOffer? announce = null;
        var withdraw = false;
        lock (sync)
        {
            switch (result.Kind)
            {
                case UpdateCheckKind.Available:
                    Offer = result.Offer;
                    State = UpdateState.Available;
                    if (!manual && result.Offer!.Build > settings.NotifiedBuild) announce = result.Offer;
                    break;
                case UpdateCheckKind.Current:
                    Offer = null;
                    State = UpdateState.Current;
                    withdraw = true;
                    break;
                default:
                    State = UpdateState.Failed;
                    Failure = Words.Fill(UpdateWords.CheckFailed, result.Reason ?? UpdateWords.Unexpected);
                    break;
            }
        }
        if (announce is not null) Remember(s => s with { NotifiedBuild = announce.Build });
        Changed?.Invoke();
        if (announce is not null) Announce?.Invoke(announce);
        if (withdraw) Withdraw?.Invoke();
    }

    private void Remember(Func<UpdateSettings, UpdateSettings> change)
    {
        var next = change(settings);
        try
        {
            store.Save(next);
            lock (sync) settings = next;
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            // A setting that cannot be kept only means the next start asks again; it never stops an update.
            lock (sync) settings = next;
        }
    }

    /// <summary>Ends the download or the wait for the gate, and lifts the drain the gate began.</summary>
    public void Cancel() => running?.Cancel();

    /// <summary>The whole install: download, verify, wait for Go's gate, start the installer, quit. Returns when it ended or the app is quitting.</summary>
    public async Task InstallAsync()
    {
        UpdateOffer offer;
        using var cancellation = new CancellationTokenSource();
        lock (sync)
        {
            if (!CanInstall || Offer is null) return;
            offer = Offer;
            running = cancellation;
            State = UpdateState.Downloading;
            Progress = new UpdateProgress(0, offer.Length);
            Failure = null;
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
            gateStarted = true;
            await WaitForGateAsync(session, cancellation.Token).ConfigureAwait(false);
            Set(() => (State, Wait) = (UpdateState.Starting, UpdateWait.None));
            // The marker comes first: the next start finds it either installed or not, and says which.
            Remember(s => s with { PendingBuild = offer.Build, PendingVersion = offer.Version });
            Withdraw?.Invoke();
            try
            {
                installer.VerifyAndStart(offer, path);
            }
            catch
            {
                Remember(s => s with { PendingBuild = 0, PendingVersion = null });
                throw;
            }
            quit();
        }
        catch (OperationCanceledException) when (cancellation.IsCancellationRequested)
        {
            if (gateStarted) await CancelGateAsync(session).ConfigureAwait(false);
            Set(() => (State, Wait, Failure) = (UpdateState.Available, UpdateWait.None, null));
        }
        catch (Exception error) when (error is UpdateRefusal or ClientException or IOException)
        {
            if (gateStarted) await CancelGateAsync(session).ConfigureAwait(false);
            Set(() => (State, Wait, Failure) = (UpdateState.Failed, UpdateWait.None, Words.Fill(UpdateWords.InstallFailed, error.Message)));
        }
        finally
        {
            lock (sync) running = null;
        }
    }

    /// <summary>Runs Go's gate until it says ready, starting it again after a minute if it ends without; each phase is what the menu shows.</summary>
    private async Task WaitForGateAsync(string session, CancellationToken cancellation)
    {
        while (true)
        {
            GateResult result;
            try
            {
                result = await gate.RunAsync(session, line =>
                {
                    if (line.Phase == "waiting") Set(() => (State, Wait) = (UpdateState.Waiting, UpdateWait.Refused));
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

    private async Task CancelGateAsync(string session)
    {
        try
        {
            await gate.CancelAsync(session).ConfigureAwait(false);
        }
        catch (ClientException)
        {
            // Go resumes dispatch on its own after ten minutes; the person is told nothing they could act on.
        }
    }

    /// <summary>
    /// Run once after the helpers are up. If an update was started, it is installed when this build is at least that one, and the drain the gate began is released;
    /// otherwise the installer did not finish, which is told once. The installed app was working in both cases.
    /// </summary>
    public async Task AfterStartAsync()
    {
        var pending = settings;
        if (pending.PendingBuild == 0) return;
        var installed = build.Build >= pending.PendingBuild;
        Remember(s => s with { PendingBuild = 0, PendingVersion = null });
        if (!installed)
        {
            var target = Words.Fill(UpdateWords.Build, pending.PendingVersion ?? UpdateWords.UnknownVersion, pending.PendingBuild.ToString(System.Globalization.CultureInfo.InvariantCulture), "");
            Set(() => LastInstall = Words.Fill(UpdateWords.LastInstallFailed, target));
        }
        try
        {
            await gate.ReleaseAsync().ConfigureAwait(false);
        }
        catch (ClientException)
        {
            // The drain expires on its own.
        }
    }
}

/// <summary>What the notification-area menu adds for updates, as data the menu draws, so a menu that replaces it takes the same lines.</summary>
/// <param name="InstallTitle">"Install Update 0.1.0 · build 7…" while an update is waiting to be installed; null otherwise.</param>
/// <param name="WaitingLine">The Mac's "Update ready: waiting for starting jobs before it restarts" line while the gate waits; null otherwise.</param>
public sealed record TrayUpdateLines(string? InstallTitle, string? WaitingLine)
{
    public static TrayUpdateLines None { get; } = new(null, null);

    public static TrayUpdateLines From(UpdateSession session)
    {
        var install = session.Offer is { } offer && session.State is UpdateState.Available or UpdateState.Failed ? UpdateWords.InstallLabel(offer) : null;
        var waiting = session.State == UpdateState.Waiting ? (session.Wait == UpdateWait.Failed ? UpdateWords.WaitingFailed : UpdateWords.WaitingRefused) : null;
        return new TrayUpdateLines(install, waiting);
    }
}
