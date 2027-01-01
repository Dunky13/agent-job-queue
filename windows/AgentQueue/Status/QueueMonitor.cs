using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using Microsoft.UI.Xaml;

namespace AgentQueue.Status;

/// <summary>
/// Reads the queue on the UI thread's timer and keeps the last answer, so the Queue page, the notification-area
/// icon and its tooltip all show the same snapshot. It announces a change only when what the page shows differs
/// (as the Mac's <c>hasSameContent</c> does), so a redraw never costs the operator their keyboard focus. After a
/// failed read the last snapshot stays, with the error. It reads every 2 seconds while the window is visible and
/// every 10 seconds otherwise, as the Mac does.
/// </summary>
internal sealed class QueueMonitor(IQueueBackend backend)
{
    private static readonly TimeSpan VisibleInterval = TimeSpan.FromSeconds(2), HiddenInterval = TimeSpan.FromSeconds(10);
    private readonly DispatcherTimer timer = new() { Interval = HiddenInterval };
    private bool reading;
    private string? fingerprint;

    public Snapshot? Latest { get; private set; }
    public string? Error { get; private set; }

    /// <summary>The text of the last good answer, which the launch check edits to prove updates happen in place.</summary>
    public string? LatestRaw { get; private set; }
    public bool IsReading => reading;
    public IQueueBackend Backend { get; } = backend;
    public event Action? Changed;

    /// <summary>When the queue last changed; the Queue page's footer says "Last change" with it, as the Mac's does.</summary>
    public DateTimeOffset? LastRefreshed { get; private set; }

    /// <summary>How many reads changed what the queue shows; the launch check proves a repeated or recovered read does not count.</summary>
    public int ChangeCount { get; private set; }

    /// <summary>True once a read has ended, in either a snapshot or an error; the launch check waits for it.</summary>
    public bool HasOutcome => Latest is not null || Error is not null;

    private bool windowVisible, panelVisible;

    /// <summary>Whether the main window is showing; it sets how often the queue is read and lets the page stop its own timers while hidden.</summary>
    public bool WindowVisible
    {
        get => windowVisible;
        set
        {
            windowVisible = value;
            timer.Interval = windowVisible || panelVisible ? VisibleInterval : HiddenInterval;
            VisibilityChanged?.Invoke();
        }
    }

    /// <summary>Whether the quick panel is open: it is read as often as for the window, by this same timer (the panel has none), and slows down again when it closes.</summary>
    public bool PanelVisible
    {
        get => panelVisible;
        set => timer.Interval = (panelVisible = value) || windowVisible ? VisibleInterval : HiddenInterval;
    }

    /// <summary>The time between reads now, which the launch check reads to see that a hidden panel does not make the queue be read faster.</summary>
    public TimeSpan Interval => timer.Interval;

    public event Action? VisibilityChanged;

    /// <summary>Whether the app has begun reading: it waits for the helpers, so a flyout that wants a read of its own waits for this too.</summary>
    public bool Started { get; private set; }

    public void Start()
    {
        Started = true;
        timer.Tick += (_, _) => Fault.Run(RefreshAsync);
        timer.Start();
        // The first read starts now, not at the first tick; Changed reports its outcome, success or error.
        Fault.Run(RefreshAsync);
    }

    public async Task RefreshAsync()
    {
        if (reading) return;
        reading = true;
        var previousError = Error;
        var changed = false;
        var contentChanged = false;
        try
        {
            var (snapshot, raw) = await Backend.ReadStatusAsync(CancellationToken.None);
            var next = SnapshotParser.Fingerprint(raw);
            contentChanged = next != fingerprint;
            changed = contentChanged || Error is not null;
            fingerprint = next;
            Latest = snapshot;
            LatestRaw = raw;
            Error = null;
        }
        catch (Exception error) when (error is ClientException or ContractException or IOException or UnauthorizedAccessException)
        {
            changed = error.Message != previousError;
            Error = error.Message;
        }
        finally
        {
            reading = false;
        }
        // "Last change" moves when what the queue shows changes, not at every poll and not when a failed read recovers to the same
        // queue (the Mac's lastRefreshed moves only when a read's content differs).
        if (contentChanged)
        {
            LastRefreshed = Clock.Now();
            ChangeCount++;
        }
        if (changed) Changed?.Invoke();
    }
}
