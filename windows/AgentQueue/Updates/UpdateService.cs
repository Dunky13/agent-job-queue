using AgentQueue.Core.Cli;
using AgentQueue.Core.Supervision;
using AgentQueue.Core.Updates;
using Microsoft.UI.Dispatching;

namespace AgentQueue.Updates;

/// <summary>Tells the person a newer build exists, and takes it back. The real one is an app notification; a recorded run keeps a log.</summary>
internal interface IUpdateNotifier : IDisposable
{
    void Post(UpdateOffer offer);

    void Withdraw();

    /// <summary>Takes this run over as the one Windows reaches for the app's notifications, and clears what an earlier run left: a click then reaches the running app.</summary>
    void Adopt();
}

/// <summary>
/// The app's updater: the session, the notification for a new build, the hourly look at whether a check is due, and the lines the notification-area menu shows. The
/// session decides when a check or an install may run; this puts it on the window's thread and wires what the app owns (the quit, the page).
/// </summary>
internal sealed class UpdateService : IDisposable
{
    private static readonly TimeSpan Hourly = TimeSpan.FromHours(1);
    private readonly DispatcherQueue queue;
    private DispatcherQueueTimer? timer;
    private bool disposed;

    private readonly IDisposable? owned;

    /// <param name="owned">What the service ends with it: the real gate, whose Job Object ends its process.</param>
    public UpdateService(DispatcherQueue queue, UpdateSession session, IUpdateNotifier notifier, IDisposable? owned = null)
    {
        this.owned = owned;
        this.queue = queue;
        Session = session;
        Notifier = notifier;
        session.Changed += () => queue.TryEnqueue(() => Changed?.Invoke());
        session.Announce += notifier.Post;
        session.Withdraw += notifier.Withdraw;
    }

    public UpdateSession Session { get; }

    public IUpdateNotifier Notifier { get; }

#if TEST_HOOKS
    /// <summary>The scripted engine behind a recorded run, which its proof steers; null for the real one.</summary>
    internal RecordedUpdates? Recorded { get; set; }
#endif

    /// <summary>What the notification-area menu adds, as data: its update lines. Raised on the window's thread.</summary>
    public TrayUpdateLines Lines => TrayUpdateLines.From(Session);

    public event Action? Changed;

    /// <summary>The real updater: NetSparkle's engine, the checked installer, Go's gate, and the settings in this account's own folder.</summary>
    public static UpdateService Create(DispatcherQueue queue, Func<bool> installationIncomplete, Action quit, Action openPage)
    {
        var local = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData);
        var build = AppBuild.Update;
        var gate = new UpdateGateProcess(Path.Combine(AppContext.BaseDirectory, "agent-heavy.exe"), new ProcessRunner());
        var session = new UpdateSession(build, TestHooks, new NetSparkleSource(build, Path.Combine(local, "AgentQueue", "updates")),
            new UpdateInstaller(build, new ProcessInstallerLauncher(), new WindowsAuthenticode(), Environment.ProcessId),
            gate, new FileUpdateStore(Path.Combine(local, "AgentQueue", "app", "updates.json")),
            installationIncomplete, () => DateTimeOffset.UtcNow, () => queue.TryEnqueue(() => quit())); // the session quits from a worker thread; the app exits on the window's
        // A click arrives on a thread of Windows' choosing; the page opens on the window's.
        return new UpdateService(queue, session, new WindowsUpdateNotifier { Open = () => queue.TryEnqueue(() => openPage()) }, gate);
    }

    private static bool TestHooks =>
#if TEST_HOOKS
        true;
#else
        false;
#endif

    /// <summary>
    /// The start-up work, once the helpers are up: release the drain a finished update left, then look whether a check is due now and every hour. The check itself waits a
    /// day between attempts and does nothing at all unless the person allowed it.
    /// </summary>
    public void Start()
    {
        if (disposed || timer is not null) return;
        // A build that may update takes the notifications over at once, so a click on one left by an earlier run, or by this one, reaches this app.
        if (Session.UnavailableReason is null) Notifier.Adopt();
        timer = queue.CreateTimer();
        timer.Interval = Hourly;
        timer.IsRepeating = true;
        timer.Tick += (_, _) => Fault.Run(() => Session.CheckIfDueAsync(CancellationToken.None));
        timer.Start();
        Fault.Run(async () =>
        {
            await Session.AfterStartAsync().ConfigureAwait(false);
            await Session.CheckIfDueAsync(CancellationToken.None).ConfigureAwait(false);
        });
    }

    public void Dispose()
    {
        if (disposed) return;
        disposed = true;
        timer?.Stop();
        Notifier.Dispose();
        owned?.Dispose();
    }
}
