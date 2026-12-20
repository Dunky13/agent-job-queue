using AgentQueue.Core.Cli;
using AgentQueue.Core.Shell;
using AgentQueue.Core.Supervision;
using AgentQueue.Supervision;
using AgentQueue.Status;
using AgentQueue.Tray;
using Microsoft.UI.Dispatching;
using Microsoft.UI.Xaml;

namespace AgentQueue;

public partial class App : Application, IDisposable
{
    private readonly StartupOptions options;
    private MainWindow? window;
    private TrayIcon? tray;
    private QueueMonitor? monitor;
    private HelperSupervisor? supervisor;
    private bool disposed;
    private bool monitorStarted;

    public App()
    {
        InitializeComponent();
        // Nothing an event handler or a background task throws may end the app unseen, or leave a ghost icon behind.
        UnhandledException += (_, error) =>
        {
            error.Handled = true;
            Fault.Report(error.Exception);
        };
        AppDomain.CurrentDomain.UnhandledException += (_, error) => Fault.Report(error.ExceptionObject as Exception ?? new InvalidOperationException(error.ExceptionObject?.ToString()));
        TaskScheduler.UnobservedTaskException += (_, error) =>
        {
            error.SetObserved();
            Fault.Report(error.Exception);
        };
        try
        {
            options = StartupOptions.Parse(Environment.GetCommandLineArgs().Skip(1).ToList());
        }
        catch (ArgumentException error)
        {
            // A window app has no console, so a bad command line is shown, then ends the launch.
            _ = NativeMessage.Show("Agent Queue", error.Message);
            Environment.Exit(2);
            throw;
        }
        if (options.FixedNow is { } now) Clock.Now = () => now;
        if (options.Theme is { } theme) RequestedTheme = theme == "dark" ? ApplicationTheme.Dark : ApplicationTheme.Light;
    }

    protected override void OnLaunched(LaunchActivatedEventArgs args)
    {
        IQueueBackend backend = options.StatusFixture is { } fixture
            ? new FixtureBackend(fixture)
#if TEST_HOOKS
            : options.StartupFixture is not null ? new PendingBackend()
#endif
            : new CliBackend(new QueueClient(AppContext.BaseDirectory));
        monitor = new QueueMonitor(backend);
        window = new MainWindow(monitor, options);
        tray = new TrayIcon(OnTrayCommand, () => window.RefreshIcon(), Fault.Report);
        var queue = DispatcherQueue.GetForCurrentThread();
        SingleInstance.Watch(() => queue.TryEnqueue(() => window.Reveal()));

        monitor.Changed += OnQueueChanged;
        window.Reveal();
        if (options.StatusFixture is null && options.StartupFixture is null)
        {
            window.ShowOverflowHintOnce();
            // The old images the installer renamed go once nothing runs them (ADR 0015): a running one stays for later, and none
            // is deleted while an installer runs. Clean moves nothing, so it cannot race the restore the supervisor runs before
            // each start attempt (RestoreHelpers).
            _ = Task.Run(() => InstallerLock.Run(() => OldImages.Clean(AppContext.BaseDirectory)), CancellationToken.None);
            // The app owns its helpers through supervise under a lifeline; a fixture run has none to own.
            supervisor = new HelperSupervisor(AppContext.BaseDirectory, AppBuild.Number, new WindowsSuperviseLauncher(), new ProcessRunner(), prepare: RestoreHelpers);
            supervisor.Changed += () => queue.TryEnqueue(OnSupervisorChanged);
            Fault.Run(() => supervisor.StartAsync());
        }
        // With helpers to supervise, the first read waits for supervise to report Ready or Failed: before that no daemon
        // answers, and the read would only show a "Cannot load the queue" error under the Starting bar.
        if (supervisor is null) StartMonitor();
#if TEST_HOOKS
        // A recorded startup state for the screenshots: the same bar and menu line the real states show, with no helpers.
        if (options.StartupFixture is { } recorded) ShowRecordedStartup(recorded);
#endif
#if TEST_HOOKS
        if (options.SmokeReport is not null) StartSmokeReport(queue);
#endif
    }

    /// <summary>Removes the notification-area icon and releases the single-instance handles; the app calls it before every exit.</summary>
    public void Dispose()
    {
        if (disposed) return;
        disposed = true;
#if TEST_HOOKS
        StopSmokeReport();
#endif
        if (monitor is not null) monitor.Changed -= OnQueueChanged;
        tray?.Dispose();
        SingleInstance.Release();
        GC.SuppressFinalize(this);
    }

    private void OnTrayCommand(TrayCommand command)
    {
        switch (command)
        {
            case TrayCommand.OpenWindow:
                window?.Reveal();
                break;
            case TrayCommand.Settings:
                window?.ShowPage("general");
                break;
            case TrayCommand.Retry:
                if (supervisor is { } retrying) Fault.Run(retrying.RetryAsync);
                break;
            case TrayCommand.Quit:
                Fault.Run(() => QuitAsync(null));
                break;
        }
    }

    private int quitting;

    // The helpers stop gracefully (supervise ends them, within its own bounds); running jobs are not the app's to stop. Quit
    // twice, or Quit from the menu and a hook, is one quit.
    private async Task QuitAsync(TimeSpan? grace)
    {
        if (Interlocked.Exchange(ref quitting, 1) == 1) return;
#if TEST_HOOKS
        var alive = supervisor is { } known ? RecordHelpers(known) : null; // as they stand at the moment of quitting
#endif
        if (supervisor is { } stopping)
        {
#if TEST_HOOKS
            RecordQuit(alive, await stopping.StopAsync(grace));
#else
            await stopping.StopAsync(grace);
#endif
        }
        Dispose();
        Exit();
    }

    // The helpers' startup: the tray menu's line and Retry, the window's bar, and the tooltip while they are not ready.
    // Before every start attempt, a helper a killed installer left renamed and never copied is put back (a rename, so quick),
    // and the supervisor says why when it could not, then tries again at its own pace (ADR 0015).
    private static string? RestoreHelpers()
    {
        string? error = null;
        InstallerLock.Run(() => error = OldImages.Restore(AppContext.BaseDirectory).Error);
        return error;
    }

    private void OnSupervisorChanged()
    {
        if (supervisor is not { } helpers || tray is null) return;
        var failed = helpers.Startup == Startup.Failed;
        tray.SetStartup(helpers.Startup is Startup.Starting or Startup.Failed ? helpers.Message : "", failed);
        window?.ShowStartup(helpers.Startup, helpers.Message, helpers.RetryAsync);
        if (helpers.Startup is Startup.Ready or Startup.Failed) StartMonitor();
        OnQueueChanged();
    }

    // Failed starts it too: an orphan daemon may still answer, and the error then says why the queue is unreachable.
    private void StartMonitor()
    {
        if (monitorStarted || monitor is null) return;
        monitorStarted = true;
        monitor.Start();
    }

    // The tooltip and the mark come from Go's words: the queue's mark, status word and count line.
    private void OnQueueChanged()
    {
        if (tray is null || monitor is null) return;
        if (supervisor is { Startup: Startup.Starting or Startup.Failed } starting)
            tray.Update(starting.Startup == Startup.Failed ? "attention" : "idle", $"Agent Queue, {starting.Message}");
        else if (monitor.Latest is { } snapshot)
            tray.Update(snapshot.Queue.Mark.ToString().ToLowerInvariant(), $"Agent Queue, {snapshot.Queue.StatusWord}. {snapshot.Queue.ActiveText}");
        else if (monitor.Error is not null)
            tray.Update("attention", "Agent Queue cannot reach the queue.");
    }
}
