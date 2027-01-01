#if TEST_HOOKS
using AgentQueue.Core.Cli;
using AgentQueue.Core.Updates;
using Microsoft.UI.Dispatching;

namespace AgentQueue.Updates;

/// <summary>
/// A recorded updater for the captures and the page's proof: the real session and the real page over a scripted engine, gate and installer, so a state that needs a
/// server, a download or a busy queue can be shown and proved with none of them. Nothing here touches the network, the installer or the queue; only a test-hook build has it.
/// </summary>
internal sealed class RecordedUpdates
{
    public static readonly UpdateOffer Offer = new("0.2.0", 7, "Agent Queue 0.2.0 (build 7). What changed is on the release page.", "https://github.com/Dunky13/agent-job-queue/releases/tag/build-7-aaaaaaa",
        "https://github.com/Dunky13/agent-job-queue/releases/download/build-7-aaaaaaa/Agent-Queue-Setup-0.2.0-x64.exe", 52_428_800, "AAAA");

    public sealed class Source : IUpdateSource
    {
        public UpdateCheck Result { get; set; } = UpdateCheck.Newer(Offer);
        public TaskCompletionSource? HoldCheck { get; set; }
        public TaskCompletionSource? HoldDownload { get; set; }
        public Exception? DownloadFails { get; set; }
        public int Checks { get; private set; }
        public int Forgotten { get; private set; }

        public void Forget() => Forgotten++;

        public async Task<UpdateCheck> CheckAsync(CancellationToken cancellation)
        {
            Checks++;
            if (HoldCheck is { } held) await held.Task.WaitAsync(cancellation);
            return Result;
        }

        public async Task<string> DownloadAsync(UpdateOffer offer, IProgress<UpdateProgress> progress, CancellationToken cancellation)
        {
            progress.Report(new UpdateProgress(offer.Length * 37 / 100, offer.Length));
            if (HoldDownload is { } held) await held.Task.WaitAsync(cancellation);
            if (DownloadFails is { } fails) throw fails;
            return "recorded-installer.exe";
        }
    }

    public sealed class Gate : IUpdateGate
    {
        public bool Waiting { get; set; }
        public TaskCompletionSource? Hold { get; set; }
        public Queue<GateResult> Results { get; } = new([GateResult.Ready]);
        public int Cancelled { get; private set; }
        public int Released { get; private set; }

        public async Task<GateResult> RunAsync(string session, Action<UpdateGateLine> onLine, CancellationToken cancellation)
        {
            // No "draining" line here: the page draws the state as it stands, so two lines sent in one breath would be announced once or twice depending on when the window got to draw
            // (the real gate sends its "draining" line first and "waiting" much later; UpdateSessionTests covers the two states). A recorded run must say the same thing every time.
            if (Waiting) onLine(new UpdateGateLine { Phase = "waiting", Message = UpdateWords.WaitingRefused });
            if (Hold is { } held) await held.Task.WaitAsync(cancellation);
            var result = Results.Count > 1 ? Results.Dequeue() : Results.Peek();
            if (result == GateResult.Ready) onLine(new UpdateGateLine { Phase = "ready", Adoptable = true });
            return result;
        }

        public Task CancelAsync(string session)
        {
            Cancelled++;
            return Task.CompletedTask;
        }

        public Task ReleaseAsync()
        {
            Released++;
            return Task.CompletedTask;
        }
    }

    public sealed class Installer : IUpdateInstaller
    {
        public int Checked { get; private set; }
        public int Started { get; private set; }
        public UpdateRefusal? StartFails { get; set; }

        public void Check(UpdateOffer offer, string path) => Checked++;

        public void VerifyAndStart(UpdateOffer offer, string path)
        {
            if (StartFails is { } fails) throw fails;
            Started++;
        }
    }

    public sealed class Store : IUpdateStore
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

    public sealed class Notifier : IUpdateNotifier
    {
        public List<int> Posted { get; } = [];
        public int Withdrawn { get; private set; }
        public void Post(UpdateOffer offer) => Posted.Add(offer.Build);
        public void Withdraw() => Withdrawn++;
        public void Adopt() => Adopted++;
        public int Adopted { get; private set; }
        public void Dispose() { }
    }

    private RecordedUpdates(string name, DispatcherQueue queue)
    {
        Name = name;
        var build = new UpdateBuild("0.1.0", 6, Published: true, Convert.ToBase64String(new byte[32]), UpdateBuild.ProductionFeed, null);
        build = name switch
        {
            "untracked" => build with { Build = 0, Published = false },
            "pull-request" => build with { Published = false },
            "no-key" => build with { PublicKey = null },
            _ => build,
        };
        if (name == "last-install-failed") Settings.Settings = Settings.Settings with { PendingBuild = 7, PendingVersion = "0.2.0" };
        var session = new UpdateSession(build, testHooks: false, Engine, Setup, Queue, Settings, () => false, () => DateTimeOffset.UtcNow, () => Quits++,
            (time, cancellation) => Task.Delay(Timeout.InfiniteTimeSpan, cancellation));
        Service = new UpdateService(queue, session, Toasts) { Recorded = this };
    }

    private string Name { get; }
    public Source Engine { get; } = new();
    public Gate Queue { get; } = new();
    public Installer Setup { get; } = new();
    public Store Settings { get; } = new();
    public Notifier Toasts { get; } = new();
    public int Quits { get; private set; }
    public UpdateService Service { get; }
    public UpdateSession Session => Service.Session;

    /// <summary>Whether the recorded state has been reached, which the launch check waits for before it reads the page.</summary>
    public bool Prepared { get; private set; }

    /// <summary>The states a capture asks for, by name: idle, current, available, checking, downloading, waiting, waiting-failed, failed, install-failed, last-install-failed, untracked, pull-request and no-key.</summary>
    public static RecordedUpdates Create(string name, DispatcherQueue queue) => new(name, queue);

    /// <summary>Drives the session to the named state.</summary>
    public async Task PrepareAsync()
    {
        switch (Name)
        {
            case "current":
                Engine.Result = UpdateCheck.Current;
                await Session.CheckAsync(manual: true, CancellationToken.None);
                break;
            case "available":
                await Session.CheckAsync(manual: true, CancellationToken.None);
                break;
            case "checking":
                Engine.HoldCheck = new TaskCompletionSource();
                _ = Session.CheckAsync(manual: true, CancellationToken.None);
                await Until(() => Session.State == UpdateState.Checking);
                break;
            case "downloading":
                await Session.CheckAsync(manual: true, CancellationToken.None);
                Engine.HoldDownload = new TaskCompletionSource();
                _ = Session.InstallAsync();
                await Until(() => Session.State == UpdateState.Downloading && Session.Progress.Received > 0);
                break;
            case "waiting":
            case "waiting-failed":
                await Session.CheckAsync(manual: true, CancellationToken.None);
                Queue.Waiting = true;
                Queue.Hold = new TaskCompletionSource();
                if (Name == "waiting-failed")
                {
                    Queue.Waiting = false;
                    Queue.Results.Clear();
                    Queue.Results.Enqueue(GateResult.Ended);
                    Queue.Hold = null;
                }
                _ = Session.InstallAsync();
                await Until(() => Session.State == UpdateState.Waiting);
                break;
            case "failed":
                Engine.Result = UpdateCheck.Failed("The update server could not be reached.");
                await Session.CheckAsync(manual: true, CancellationToken.None);
                break;
            case "install-failed":
                await Session.CheckAsync(manual: true, CancellationToken.None);
                Engine.DownloadFails = new UpdateRefusal("The download does not carry the signature the update feed states for it.");
                await Session.InstallAsync();
                break;
            case "last-install-failed":
                await Session.AfterStartAsync();
                break;
        }
        Prepared = true;
    }

    private static async Task Until(Func<bool> condition)
    {
        using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(30));
        while (!condition())
        {
            deadline.Token.ThrowIfCancellationRequested();
            await Task.Delay(20, deadline.Token);
        }
    }
}
#endif
