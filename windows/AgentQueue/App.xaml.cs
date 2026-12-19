using AgentQueue.Core.Cli;
using AgentQueue.Core.Shell;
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
    private bool disposed;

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
            : new CliBackend(new QueueClient(AppContext.BaseDirectory));
        monitor = new QueueMonitor(backend);
        window = new MainWindow(monitor, options);
        tray = new TrayIcon(OnTrayCommand, () => window.RefreshIcon(), Fault.Report);
        var queue = DispatcherQueue.GetForCurrentThread();
        SingleInstance.Watch(() => queue.TryEnqueue(() => window.Reveal()));

        monitor.Changed += OnQueueChanged;
        window.Reveal();
        if (options.StatusFixture is null) window.ShowOverflowHintOnce();
        monitor.Start();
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
            case TrayCommand.Quit:
                // Stopping the helpers on quit arrives with the supervisor (WP6b). Running jobs are not the app's to stop.
                Dispose();
                Exit();
                break;
        }
    }

    // The tooltip and the mark come from Go's words: the queue's mark, status word and count line.
    private void OnQueueChanged()
    {
        if (tray is null || monitor is null) return;
        if (monitor.Latest is { } snapshot)
            tray.Update(snapshot.Queue.Mark.ToString().ToLowerInvariant(), $"Agent Queue, {snapshot.Queue.StatusWord}. {snapshot.Queue.ActiveText}");
        else if (monitor.Error is not null)
            tray.Update("attention", "Agent Queue cannot reach the queue.");
    }
}
