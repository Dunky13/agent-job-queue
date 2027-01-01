using AgentQueue.Core.Cli;
using AgentQueue.Core.Updates;

namespace AgentQueue.Core.Tests.Updates;

public sealed class UpdateSessionTests
{
    private static readonly UpdateOffer Offer = new("0.2.0", 7, "Notes.", "https://github.com/Dunky13/agent-job-queue/releases/tag/build-7-aaaaaaa", "https://github.com/Dunky13/agent-job-queue/releases/download/build-7-aaaaaaa/Agent-Queue-Setup-0.2.0-x64.exe", 10, "sig");

    /// <summary>Waits for a condition by yielding, and fails after a generous deadline instead of hanging.</summary>
    private static async Task Until(Func<bool> condition)
    {
        using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(30));
        while (!condition())
        {
            deadline.Token.ThrowIfCancellationRequested();
            await Task.Yield();
        }
    }

    private sealed class Log
    {
        public List<string> Steps { get; } = [];
    }

    private sealed class Source(Log log) : IUpdateSource
    {
        public UpdateCheck Result { get; set; } = UpdateCheck.Newer(Offer);
        public Exception? DownloadFails { get; set; }
        public TaskCompletionSource? DownloadHeld { get; set; }
        public int Checks { get; private set; }
        public int Forgotten { get; private set; }
        public Action? DuringCheck { get; set; }
        public Exception? CheckThrows { get; set; }

        public void Forget() => Forgotten++;

        public Task<UpdateCheck> CheckAsync(CancellationToken cancellation)
        {
            Checks++;
            log.Steps.Add("check");
            DuringCheck?.Invoke();
            if (CheckThrows is { } throws) throw throws;
            return Task.FromResult(Result);
        }

        public async Task<string> DownloadAsync(UpdateOffer offer, IProgress<UpdateProgress> progress, CancellationToken cancellation)
        {
            log.Steps.Add("download");
            progress.Report(new UpdateProgress(5, 10));
            if (DownloadHeld is { } held) await held.Task.WaitAsync(cancellation);
            if (DownloadFails is { } fails) throw fails;
            return "installer.exe";
        }
    }

    private sealed class Installer(Log log) : IUpdateInstaller
    {
        public UpdateRefusal? StartFails { get; set; }
        public Action? OnStart { get; set; }
        public int Starts { get; private set; }

        public void Check(UpdateOffer offer, string path) => log.Steps.Add("look");

        public void VerifyAndStart(UpdateOffer offer, string path)
        {
            OnStart?.Invoke();
            Starts++;
            log.Steps.Add("verify and start");
            if (StartFails is { } fails) throw fails;
        }
    }

    private sealed class Gate(Log log) : IUpdateGate
    {
        public Queue<GateResult> Results { get; } = new([GateResult.Ready]);
        public bool Waiting { get; set; }
        public TaskCompletionSource? Held { get; set; }
        public string? Session { get; private set; }
        public List<string> Cancelled { get; } = [];
        public int Released { get; private set; }
        public bool ReleaseFails { get; set; }
        public Action? BeforeReady { get; set; }
        public TaskCompletionSource? CancelHeld { get; set; }
        public bool CancelStarted { get; private set; }
        public bool CancelFails { get; set; }
        public List<string> Steps => log.Steps;

        public async Task<GateResult> RunAsync(string session, Action<UpdateGateLine> onLine, CancellationToken cancellation)
        {
            Session = session;
            log.Steps.Add("gate");
            onLine(new UpdateGateLine { Phase = "draining" });
            if (Waiting) onLine(new UpdateGateLine { Phase = "waiting", Message = UpdateWords.WaitingRefused });
            if (Held is { } held) await held.Task.WaitAsync(cancellation);
            var result = Results.Count > 1 ? Results.Dequeue() : Results.Peek();
            BeforeReady?.Invoke();
            if (result == GateResult.Ready) onLine(new UpdateGateLine { Phase = "ready", Adoptable = true });
            return result;
        }

        public async Task CancelAsync(string session)
        {
            CancelStarted = true;
            if (CancelHeld is { } held) await held.Task;
            if (CancelFails) throw new ClientException("no daemon");
            Cancelled.Add(session);
            log.Steps.Add("gate cancel");
        }

        public Task ReleaseAsync()
        {
            Released++;
            if (ReleaseFails) throw new ClientException("no daemon");
            return Task.CompletedTask;
        }
    }

    private sealed class Store : IUpdateStore
    {
        public UpdateSettings Settings { get; set; } = UpdateSettings.Default;
        public bool Fails { get; set; }
        public UpdateSettings Load() => Settings;

        public void Save(UpdateSettings settings)
        {
            if (Fails) throw new IOException("The disk is full.");
            Settings = settings;
        }
    }

    private sealed class Rig
    {
        public Log Log { get; } = new();
        public Source Source { get; }
        public Installer Installer { get; }
        public Gate Gate { get; }
        public Store Store { get; } = new();
        public DateTimeOffset Now { get; set; } = new(2026, 12, 31, 12, 0, 0, TimeSpan.Zero);
        public bool Incomplete { get; set; }
        public int Quits { get; set; }
        public List<UpdateOffer> Announced { get; } = [];
        public int Withdrawn { get; private set; }
        public List<TimeSpan> Delays { get; } = [];
        public UpdateBuild Build { get; set; } = new("0.1.0", 6, true, Convert.ToBase64String(new byte[32]), UpdateBuild.ProductionFeed, null);
        public bool TestHooks { get; set; }

        public Rig()
        {
            Source = new Source(Log);
            Installer = new Installer(Log);
            Gate = new Gate(Log);
        }

        public UpdateSession Session()
        {
            var session = new UpdateSession(Build, TestHooks, Source, Installer, Gate, Store, () => Incomplete, () => Now, () => { Quits++; Log.Steps.Add("quit"); },
                (time, _) => { Delays.Add(time); return Task.CompletedTask; });
            session.Announce += Announced.Add;
            session.Withdraw += () => Withdrawn++;
            return session;
        }
    }

    [Fact]
    public async Task NoCheckReachesTheFeedForATestAnUntrackedAnUnpublishedOrAKeylessBuild()
    {
        foreach (var (name, change, reason) in new (string, Action<Rig>, string)[]
        {
            ("a test build", r => r.TestHooks = true, UpdateWords.TestBuild),
            ("an untracked build", r => r.Build = r.Build with { Build = 0 }, UpdateWords.UntrackedReason),
            ("a pull-request build", r => r.Build = r.Build with { Published = false }, UpdateWords.UntrackedReason),
            ("a build with no key", r => r.Build = r.Build with { PublicKey = null }, UpdateWords.NoKey),
            ("a feed that is not HTTPS", r => r.Build = r.Build with { FeedUrl = "http://example.com/appcast-windows.xml" }, UpdateWords.NotHttps),
        })
        {
            var rig = new Rig();
            change(rig);
            var session = rig.Session();
            Assert.True(session.State == UpdateState.Unavailable, name);
            Assert.Equal(reason, session.UnavailableReason);
            rig.Store.Settings = rig.Store.Settings with { Automatic = true };
            await session.CheckAsync(manual: true, CancellationToken.None);
            await session.CheckIfDueAsync(CancellationToken.None);
            await session.InstallAsync();
            Assert.True(rig.Source.Checks == 0 && rig.Log.Steps.Count == 0 && !session.CanCheck && !session.CanInstall, name);
        }
    }

    [Fact]
    public async Task ACheckSaysCurrentOrAvailableOrWhyItFailed()
    {
        var rig = new Rig();
        var session = rig.Session();
        Assert.Equal(UpdateState.Idle, session.State);
        await session.CheckAsync(manual: true, CancellationToken.None);
        Assert.Equal((UpdateState.Available, Offer), (session.State, session.Offer));
        Assert.True(session.CanInstall);
        rig.Source.Result = UpdateCheck.Current;
        await session.CheckAsync(manual: true, CancellationToken.None);
        Assert.Equal((UpdateState.Current, null), (session.State, session.Offer));
        rig.Source.Result = UpdateCheck.Failed("The update server could not be reached.");
        await session.CheckAsync(manual: true, CancellationToken.None);
        Assert.Equal(UpdateState.Failed, session.State);
        Assert.Equal("Could not check for updates. The update server could not be reached.", session.Failure);
    }

    [Fact]
    public async Task AnIncompleteInstallationOnlyRefusesTheButtonInTheMacsWords()
    {
        var rig = new Rig { Incomplete = true };
        var session = rig.Session();
        await session.CheckAsync(manual: false, CancellationToken.None);
        Assert.Equal((0, UpdateState.Idle), (rig.Source.Checks, session.State));
        await session.CheckAsync(manual: true, CancellationToken.None);
        Assert.Equal((0, UpdateState.Failed, UpdateWords.IncompleteInstallation), (rig.Source.Checks, session.State, session.Failure));
    }

    [Fact]
    public async Task AutomaticChecksAreOffUntilAllowedAndThenOnceADayWithAClockSetBackCountingAsDue()
    {
        var rig = new Rig();
        var session = rig.Session();
        Assert.False(session.Automatic);
        Assert.False(session.IsDue());
        await session.CheckIfDueAsync(CancellationToken.None);
        Assert.Equal(0, rig.Source.Checks);
        session.SetAutomatic(true);
        Assert.True(rig.Store.Settings.Automatic);
        Assert.True(session.IsDue());
        await session.CheckIfDueAsync(CancellationToken.None);
        Assert.Equal(1, rig.Source.Checks);
        Assert.Equal(rig.Now, rig.Store.Settings.LastChecked);
        rig.Now += TimeSpan.FromHours(23);
        Assert.False(session.IsDue());
        rig.Now += TimeSpan.FromHours(1);
        Assert.True(session.IsDue());
        rig.Now -= TimeSpan.FromDays(3);
        Assert.True(session.IsDue());
        // A new session reads the same choice and the same attempt time back.
        var again = rig.Session();
        Assert.True(again.Automatic);
    }

    [Fact]
    public void AChoiceThatCannotBeSavedIsNotMadeAndSaysWhy()
    {
        var rig = new Rig();
        var session = rig.Session();
        rig.Store.Fails = true;
        session.SetAutomatic(true);
        Assert.False(session.Automatic);
        Assert.Equal("Could not save this choice. The disk is full.", session.Failure);
        rig.Store.Fails = false;
        session.SetAutomatic(true);
        Assert.True(session.Automatic);
        Assert.Null(session.Failure);
    }

    [Fact]
    public async Task ABuildIsAnnouncedOnceByAScheduledCheckKeptAcrossRestartsAndWithdrawnWhenCurrent()
    {
        var rig = new Rig();
        rig.Store.Settings = rig.Store.Settings with { Automatic = true };
        var session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        Assert.Empty(rig.Announced);
        await session.CheckAsync(manual: false, CancellationToken.None);
        Assert.Equal([Offer], rig.Announced);
        await session.CheckAsync(manual: false, CancellationToken.None);
        Assert.Single(rig.Announced);
        // After a restart the same build is not announced again; a later build is.
        var restarted = rig.Session();
        await restarted.CheckAsync(manual: false, CancellationToken.None);
        Assert.Single(rig.Announced);
        rig.Source.Result = UpdateCheck.Newer(Offer with { Build = 8, Version = "0.3.0" });
        await restarted.CheckAsync(manual: false, CancellationToken.None);
        Assert.Equal([7, 8], rig.Announced.Select(o => o.Build).ToArray());
        Assert.Equal(0, rig.Withdrawn);
        rig.Source.Result = UpdateCheck.Current;
        await restarted.CheckAsync(manual: true, CancellationToken.None);
        Assert.Equal(1, rig.Withdrawn);
    }

    [Fact]
    public async Task AnInstallDownloadsLooksAtTheFileAsksGoToWaitThenStartsAndQuitsInThatOrder()
    {
        var rig = new Rig();
        var session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        await session.InstallAsync();
        Assert.Equal(["check", "download", "look", "gate", "verify and start", "quit"], rig.Log.Steps);
        Assert.Equal(1, rig.Quits);
        // What the next start needs to say whether it worked: the build the update was started for.
        Assert.Equal((7, "0.2.0"), (rig.Store.Settings.PendingBuild, rig.Store.Settings.PendingVersion));
        Assert.True(rig.Withdrawn > 0);
    }

    [Fact]
    public async Task WhileGoWaitsForStartingJobsTheSessionSaysSoInTheMacsWordsAndTheMenuShowsItsLine()
    {
        var rig = new Rig();
        rig.Gate.Waiting = true;
        rig.Gate.Held = new TaskCompletionSource();
        var session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        Assert.Equal(new TrayUpdateLines(UpdateWords.InstallLabel(Offer), null), TrayUpdateLines.From(session));
        var install = session.InstallAsync();
        // The gate has said waiting and is held there, as a running job that has not started would hold it.
        await Until(() => session.State == UpdateState.Waiting);
        Assert.Equal(UpdateWait.Refused, session.Wait);
        Assert.Equal(new TrayUpdateLines(null, UpdateWords.WaitingRefused), TrayUpdateLines.From(session));
        Assert.Equal(0, rig.Quits);
        rig.Gate.Held.SetResult();
        await install;
        Assert.Equal(1, rig.Quits);
        Assert.Equal(TrayUpdateLines.None.WaitingLine, TrayUpdateLines.From(session).WaitingLine);
    }

    [Fact]
    public async Task AGateThatEndsWithoutBeingReadyIsAskedAgainAfterAMinuteAndSaysItIsTrying()
    {
        var rig = new Rig();
        rig.Gate.Results.Clear();
        rig.Gate.Results.Enqueue(GateResult.Ended);
        rig.Gate.Results.Enqueue(GateResult.Ended);
        rig.Gate.Results.Enqueue(GateResult.Ready);
        var session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        var states = new List<(UpdateState, UpdateWait)>();
        session.Changed += () => states.Add((session.State, session.Wait));
        await session.InstallAsync();
        Assert.Equal([UpdateSession.GateRetry, UpdateSession.GateRetry], rig.Delays);
        Assert.Contains((UpdateState.Waiting, UpdateWait.Failed), states);
        Assert.Equal(UpdateWords.WaitingFailed, "Update ready: could not check the queue before it restarts. Trying again");
        Assert.Equal(1, rig.Quits);
    }

    [Fact]
    public async Task CancellingWhileGoWaitsLiftsTheDrainAndKeepsTheUpdateAvailable()
    {
        var rig = new Rig();
        rig.Gate.Waiting = true;
        rig.Gate.Held = new TaskCompletionSource();
        var session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        var install = session.InstallAsync();
        await Until(() => session.State == UpdateState.Waiting);
        Assert.True(session.CanCancel);
        session.Cancel();
        await install;
        Assert.Equal([rig.Gate.Session!], rig.Gate.Cancelled);
        Assert.Equal((UpdateState.Available, UpdateWait.None, 0), (session.State, session.Wait, rig.Quits));
        Assert.Equal(0, rig.Store.Settings.PendingBuild);
    }

    [Fact]
    public async Task CancellingTheDownloadAsksGoNothing()
    {
        var rig = new Rig();
        rig.Source.DownloadHeld = new TaskCompletionSource();
        var session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        var install = session.InstallAsync();
        await Until(() => session.State == UpdateState.Downloading);
        await Until(() => session.Progress.Received == 5);
        session.Cancel();
        await install;
        Assert.Equal(UpdateState.Available, session.State);
        Assert.DoesNotContain("gate", rig.Log.Steps);
        Assert.Empty(rig.Gate.Cancelled);
    }

    [Fact]
    public async Task AFailureAtAnyStepLeavesTheInstalledAppRunningAndSaysWhat()
    {
        // The download fails: no look, no gate, no quit.
        var rig = new Rig();
        rig.Source.DownloadFails = new UpdateRefusal("The download ended before the size the update feed states.");
        var session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        await session.InstallAsync();
        Assert.Equal(UpdateState.Failed, session.State);
        Assert.Equal("Could not install the update. The download ended before the size the update feed states. Agent Queue keeps running this build.", session.Failure);
        Assert.Equal([], rig.Log.Steps.Where(s => s is "look" or "gate" or "quit").ToArray());
        Assert.True(session.CanInstall, "the person can try again");

        // The installer refuses the file after the gate was ready: the drain is lifted, nothing quits and no marker is left.
        rig = new Rig();
        rig.Installer.StartFails = new UpdateRefusal("The downloaded installer does not carry the signature the update feed states for it.");
        session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        await session.InstallAsync();
        Assert.Equal((UpdateState.Failed, 0, 0), (session.State, rig.Quits, rig.Store.Settings.PendingBuild));
        Assert.Equal([rig.Gate.Session!], rig.Gate.Cancelled);
        Assert.Contains("does not carry the signature", session.Failure, StringComparison.Ordinal);
        Assert.EndsWith("Agent Queue keeps running this build.", session.Failure, StringComparison.Ordinal);

        // The first look refuses: the gate never starts, so intake is never closed.
        rig = new Rig();
        var strict = new Refusing(rig.Log);
        var refusing = new UpdateSession(rig.Build, false, rig.Source, strict, rig.Gate, rig.Store, () => false, () => rig.Now, () => rig.Quits++);
        await refusing.CheckAsync(manual: true, CancellationToken.None);
        await refusing.InstallAsync();
        Assert.DoesNotContain("gate", rig.Log.Steps);
        Assert.Equal(UpdateState.Failed, refusing.State);
    }

    private sealed class Refusing(Log log) : IUpdateInstaller
    {
        public void Check(UpdateOffer offer, string path)
        {
            log.Steps.Add("look");
            throw new UpdateRefusal("The installer is signed by \"X\", not by \"Y\".");
        }

        public void VerifyAndStart(UpdateOffer offer, string path) => throw new InvalidOperationException("must not start");
    }

    [Fact]
    public async Task OneOperationRunsAtATime()
    {
        var rig = new Rig();
        rig.Source.DownloadHeld = new TaskCompletionSource();
        var session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        var install = session.InstallAsync();
        await Until(() => session.State == UpdateState.Downloading);
        await session.CheckAsync(manual: true, CancellationToken.None);
        await session.InstallAsync();
        Assert.Equal(1, rig.Source.Checks);
        Assert.Equal(1, rig.Log.Steps.Count(s => s == "download"));
        rig.Source.DownloadHeld.SetResult();
        await install;
        Assert.Equal(1, rig.Quits);
    }

    [Fact]
    public async Task AfterTheStartAnInstalledUpdateReleasesTheDrainAndANotInstalledOneIsToldOnce()
    {
        var rig = new Rig();
        rig.Store.Settings = rig.Store.Settings with { PendingBuild = 7, PendingVersion = "0.2.0" };
        rig.Build = rig.Build with { Build = 7, Version = "0.2.0" };
        var session = rig.Session();
        await session.AfterStartAsync();
        Assert.Equal((1, null, 0), (rig.Gate.Released, session.LastInstall, rig.Store.Settings.PendingBuild));
        // Every start gives back a drain Go's own marker names, whether or not an update was started; what the private folder holds is cleared.
        await session.AfterStartAsync();
        Assert.Equal((2, 2), (rig.Gate.Released, rig.Source.Forgotten));

        // The installer did not finish: this build is still the old one.
        rig = new Rig();
        rig.Store.Settings = rig.Store.Settings with { PendingBuild = 7, PendingVersion = "0.2.0" };
        rig.Gate.ReleaseFails = true;
        session = rig.Session();
        await session.AfterStartAsync();
        Assert.Equal("The update to 0.2.0 · build 7 did not finish installing. Agent Queue is still on this build.", session.LastInstall);
        Assert.Equal((1, 0), (rig.Gate.Released, rig.Store.Settings.PendingBuild));
    }

    [Fact]
    public async Task EveryStartReleasesTheDrainEvenWithNoUpdateMarker()
    {
        // The app was quit, killed or crashed while the update waited: no marker was written, and Go's own marker is what names the drain.
        var rig = new Rig();
        var session = rig.Session();
        Assert.Equal(0, rig.Store.Settings.PendingBuild);
        await session.AfterStartAsync();
        Assert.Equal((1, null), (rig.Gate.Released, session.LastInstall));
    }

    [Fact]
    public async Task TheViewWordsEachStateForThePageToDraw()
    {
        var rig = new Rig();
        rig.Gate.Waiting = true;
        rig.Gate.Held = new TaskCompletionSource();
        rig.Source.DownloadHeld = new TaskCompletionSource();
        var session = rig.Session();
        var idle = UpdateView.From(session);
        Assert.Equal(("0.1.0 · build 6", UpdateWords.Intro, "", true, false), (idle.Version, idle.Intro, idle.Line, idle.CanCheck, idle.CanInstall));
        await session.CheckAsync(manual: true, CancellationToken.None);
        var available = UpdateView.From(session);
        Assert.Equal(("Agent Queue 0.2.0 · build 7 is available.", "Notes.", Offer.ReleaseUrl, "Install Update 0.2.0 · build 7…", true), (available.Line, available.Notes, available.NotesLink, available.InstallLabel, available.CanInstall));
        var install = session.InstallAsync();
        await Until(() => session.State == UpdateState.Downloading && session.Progress.Received == 5);
        var downloading = UpdateView.From(session);
        Assert.Equal(0.5, downloading.Progress);
        Assert.StartsWith("Downloading Agent Queue 0.2.0 · build 7… ", downloading.Line, StringComparison.Ordinal);
        Assert.Equal((true, false, null, null), (downloading.CanCancel, downloading.CanInstall, downloading.Notes, downloading.InstallLabel));
        rig.Source.DownloadHeld.SetResult();
        await Until(() => session.State == UpdateState.Waiting);
        var waiting = UpdateView.From(session);
        Assert.Equal((UpdateWords.WaitingRefused, true, true), (waiting.Line, waiting.Indeterminate, waiting.CanCancel));
        rig.Gate.Held.SetResult();
        await install;
        Assert.Equal(UpdateWords.Starting, UpdateView.From(session).Line);

        var failed = new Rig();
        failed.Source.Result = UpdateCheck.Failed("The update server could not be reached.");
        var broken = failed.Session();
        await broken.CheckAsync(manual: true, CancellationToken.None);
        Assert.Equal(("Could not check for updates. The update server could not be reached.", true), (UpdateView.From(broken).Failure, UpdateView.From(broken).CanCheck));

        var untracked = new Rig { Build = new UpdateBuild("0.1.0", 0, false, null, UpdateBuild.ProductionFeed, null) };
        var view = UpdateView.From(untracked.Session());
        Assert.Equal((UpdateWords.UntrackedReason, null, false, false, false, "0.1.0 · untracked build"), (view.Line, view.Intro, view.CanCheck, view.AutomaticUsable, view.CanInstall, view.Version));
    }

    [Fact]
    public async Task ACancelPressedAsTheGateBecomesReadyWinsAndNothingStarts()
    {
        var rig = new Rig();
        UpdateSession? session = null;
        rig.Gate.BeforeReady = () => session!.Cancel();
        session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        await session.InstallAsync();
        Assert.Equal((UpdateState.Available, 0, 0), (session.State, rig.Quits, rig.Installer.Starts));
        Assert.Equal([rig.Gate.Session!], rig.Gate.Cancelled);
        Assert.Equal(0, rig.Store.Settings.PendingBuild);
    }

    [Fact]
    public async Task CancelIsNotOfferedOnceTheInstallerIsCommittedAndDoesNothingThen()
    {
        var rig = new Rig();
        UpdateSession? session = null;
        var seen = new List<(bool Shown, bool Can)>();
        rig.Installer.OnStart = () =>
        {
            seen.Add((session!.CancelShown, session.CanCancel));
            session.Cancel();
        };
        session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        await session.InstallAsync();
        Assert.Equal([(false, false)], seen);
        Assert.Equal((1, 1), (rig.Installer.Starts, rig.Quits));
    }

    [Fact]
    public async Task PressingCancelSaysSoAndCannotBePressedTwiceWhileTheGateIsLetGo()
    {
        var rig = new Rig();
        rig.Gate.Held = new TaskCompletionSource();
        rig.Gate.CancelHeld = new TaskCompletionSource();
        var session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        var install = session.InstallAsync();
        await Until(() => session.State == UpdateState.Waiting);
        session.Cancel();
        await Until(() => rig.Gate.CancelStarted);
        var view = UpdateView.From(session);
        Assert.Equal((UpdateWords.Cancelling, true, false), (view.Line, view.CancelShown, view.CanCancel));
        session.Cancel();
        rig.Gate.CancelHeld.SetResult();
        await install;
        Assert.Single(rig.Gate.Cancelled);
        Assert.Equal((UpdateState.Available, false), (session.State, session.Cancelling));
    }

    [Fact]
    public async Task AQuitWhileTheUpdateWaitsGivesTheDrainBackBeforeTheAppEnds()
    {
        var rig = new Rig();
        rig.Gate.Waiting = true;
        rig.Gate.Held = new TaskCompletionSource();
        var session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        var install = session.InstallAsync();
        await Until(() => session.State == UpdateState.Waiting);
        await session.CancelForQuitAsync(TimeSpan.FromSeconds(30));
        Assert.True(install.IsCompleted, "the quit returned before the install gave the drain back");
        Assert.Equal([rig.Gate.Session!], rig.Gate.Cancelled);
        Assert.Equal(0, rig.Quits);
        // Nothing running: nothing to do, and the update's own quit (committed) is never cancelled.
        await session.CancelForQuitAsync(TimeSpan.FromSeconds(30));
        Assert.Single(rig.Gate.Cancelled);

        var own = new Rig();
        UpdateSession? committed = null;
        own.Installer.OnStart = () => committed!.CancelForQuitAsync(TimeSpan.FromSeconds(30)).GetAwaiter().GetResult();
        committed = own.Session();
        await committed.CheckAsync(manual: true, CancellationToken.None);
        await committed.InstallAsync();
        Assert.Equal((1, 1, 0), (own.Quits, own.Installer.Starts, own.Gate.Cancelled.Count));
    }

    [Fact]
    public async Task AQuitThatTheDrainCannotBeGivenBackInTimeStillReturns()
    {
        var rig = new Rig();
        rig.Gate.Held = new TaskCompletionSource();
        rig.Gate.CancelHeld = new TaskCompletionSource();
        var session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        var install = session.InstallAsync();
        await Until(() => session.State == UpdateState.Waiting);
        await session.CancelForQuitAsync(TimeSpan.FromMilliseconds(50));
        Assert.False(install.IsCompleted);
        rig.Gate.CancelHeld.SetResult();
        await install;
    }

    [Fact]
    public async Task TurningChecksOffIsNeverUndoneByACheckThatIsFinishing()
    {
        for (var round = 0; round < 200; round++)
        {
            var rig = new Rig();
            rig.Store.Settings = rig.Store.Settings with { Automatic = true };
            var session = rig.Session();
            var check = Task.Run(() => session.CheckAsync(manual: true, CancellationToken.None));
            var off = Task.Run(() => session.SetAutomatic(false));
            await Task.WhenAll(check, off);
            Assert.False(session.Automatic);
            Assert.False(rig.Store.Settings.Automatic);
        }
    }

    [Fact]
    public async Task ConsentIsReadWhereTheRequestIsMadeAndACheckThatFinishesAfterItIsWithdrawnTellsNobody()
    {
        var rig = new Rig();
        rig.Store.Settings = rig.Store.Settings with { Automatic = true };
        var session = rig.Session();
        rig.Source.DuringCheck = () => session.SetAutomatic(false);
        await session.CheckAsync(manual: false, CancellationToken.None);
        Assert.Empty(rig.Announced);
        Assert.Equal((false, 0), (rig.Store.Settings.Automatic, rig.Store.Settings.NotifiedBuild));
        // And a scheduled check that starts after the choice was withdrawn makes no request.
        var checks = rig.Source.Checks;
        await session.CheckAsync(manual: false, CancellationToken.None);
        Assert.Equal(checks, rig.Source.Checks);
    }

    [Fact]
    public async Task TheQueueBeingClosedIsSaidBeforeTheMacsRefusalAndTheMenuShowsIt()
    {
        var rig = new Rig();
        rig.Gate.Held = new TaskCompletionSource();
        var session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        var install = session.InstallAsync();
        await Until(() => session.State == UpdateState.Waiting);
        Assert.Equal(UpdateWait.Draining, session.Wait);
        Assert.Equal(new TrayUpdateLines(null, UpdateWords.Draining), TrayUpdateLines.From(session));
        Assert.Equal(UpdateWords.Draining, UpdateView.From(session).Line);
        rig.Gate.Held.SetResult();
        await install;
    }

    [Fact]
    public async Task OnlyAFailureTheAskedForIsMarkedForAnnouncementAndANoteOutlastsNoInstall()
    {
        var rig = new Rig();
        rig.Store.Settings = rig.Store.Settings with { Automatic = true, PendingBuild = 7, PendingVersion = "0.2.0" };
        var session = rig.Session();
        await session.AfterStartAsync();
        Assert.NotNull(session.LastInstall);
        rig.Source.Result = UpdateCheck.Failed("The update server could not be reached.");
        await session.CheckAsync(manual: false, CancellationToken.None);
        Assert.Equal((UpdateState.Failed, false), (session.State, session.FailureAsked));
        await session.CheckAsync(manual: true, CancellationToken.None);
        Assert.True(session.FailureAsked);
        // An install that begins, or a check that finds the build current, ends the note.
        rig.Source.Result = UpdateCheck.Current;
        await session.CheckAsync(manual: true, CancellationToken.None);
        Assert.Null(session.LastInstall);
    }

    [Fact]
    public async Task AQuitWhileTheUpdateDownloadsEndsItAndAsksGoNothing()
    {
        var rig = new Rig();
        rig.Source.DownloadHeld = new TaskCompletionSource();
        var session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        var install = session.InstallAsync();
        await Until(() => session.State == UpdateState.Downloading);
        await session.CancelForQuitAsync(TimeSpan.FromSeconds(30));
        Assert.True(install.IsCompleted);
        Assert.Equal((UpdateState.Available, 0, 0), (session.State, rig.Gate.Cancelled.Count, rig.Quits));
        Assert.DoesNotContain("gate", rig.Log.Steps);
    }

    [Fact]
    public async Task WhateverStopsTheUpdateLeavesTheUpdaterUsableAndGivesTheGateBack()
    {
        foreach (Exception error in new Exception[] { new InvalidOperationException("odd"), new TimeoutException("slow"), new UriFormatException("bad"), new UpdateRefusal("The download was interrupted.") })
        {
            var rig = new Rig();
            rig.Gate.Held = null;
            rig.Installer.OnStart = () => throw error;
            var session = rig.Session();
            await session.CheckAsync(manual: true, CancellationToken.None);
            await session.InstallAsync();
            // Never busy afterwards: Failed, with a sentence, Install offered again, and the gate it started given back.
            Assert.Equal((UpdateState.Failed, true, true, true), (session.State, session.CanInstall, session.CanCheck, session.Failure is { Length: > 0 }));
            Assert.Equal([rig.Gate.Session!], rig.Gate.Cancelled);
            Assert.DoesNotContain(error.GetType() == typeof(UpdateRefusal) ? "odd" : error.Message, session.Failure!, StringComparison.Ordinal);
        }
        // A download that throws something nobody expected, before the gate, is the same.
        var plain = new Rig();
        plain.Source.DownloadFails = new UriFormatException("//");
        var second = plain.Session();
        await second.CheckAsync(manual: true, CancellationToken.None);
        await second.InstallAsync();
        Assert.Equal((UpdateState.Failed, true), (second.State, second.CanCheck));
        Assert.Empty(plain.Gate.Cancelled);
        // And a check that throws is a failed check, not one that stays busy.
        var broken = new Rig();
        broken.Source.CheckThrows = new InvalidOperationException("odd");
        var third = broken.Session();
        await third.CheckAsync(manual: true, CancellationToken.None);
        Assert.Equal((UpdateState.Failed, true), (third.State, third.CanCheck));
    }

    [Fact]
    public async Task ADrainThatCouldNotBeGivenBackIsSaidAndAnEarlierOneIsLiftedBeforeTheNextInstall()
    {
        var rig = new Rig();
        rig.Installer.StartFails = new UpdateRefusal("The installer could not be opened.");
        rig.Gate.CancelFails = true;
        var session = rig.Session();
        await session.CheckAsync(manual: true, CancellationToken.None);
        await session.InstallAsync();
        Assert.EndsWith(UpdateWords.DrainStays, session.Failure, StringComparison.Ordinal);
        // The next install begins by lifting what the failed cancel left: Go keeps the first session's marker, so a second session could not.
        rig.Gate.CancelFails = false;
        rig.Installer.StartFails = null;
        var before = rig.Gate.Released;
        await session.InstallAsync();
        Assert.True(rig.Gate.Released > before);
        Assert.Equal(1, rig.Quits);
        // The same sentence after a cancel that could not reach Go, which is otherwise silent.
        var cancelled = new Rig();
        cancelled.Gate.Held = new TaskCompletionSource();
        cancelled.Gate.CancelFails = true;
        var other = cancelled.Session();
        await other.CheckAsync(manual: true, CancellationToken.None);
        var install = other.InstallAsync();
        await Until(() => other.State == UpdateState.Waiting);
        other.Cancel();
        await install;
        Assert.Equal((UpdateState.Available, UpdateWords.DrainStays), (other.State, other.Failure));
    }
}
