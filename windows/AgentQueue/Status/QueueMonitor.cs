using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using Microsoft.UI.Xaml;

namespace AgentQueue.Status;

/// <summary>
/// Reads the queue on the UI thread's timer and keeps the last answer, so the Queue page, the notification-area
/// icon and its tooltip all show the same snapshot. After a failed read the last snapshot stays, with the error.
/// </summary>
internal sealed class QueueMonitor(IQueueBackend backend)
{
    private readonly DispatcherTimer timer = new() { Interval = TimeSpan.FromSeconds(5) };
    private bool reading;

    public Snapshot? Latest { get; private set; }
    public string? Error { get; private set; }
    public bool IsReading => reading;
    public IQueueBackend Backend { get; } = backend;
    public event Action? Changed;

    public void Start()
    {
        timer.Tick += async (_, _) => await RefreshAsync();
        timer.Start();
    }

    public async Task RefreshAsync()
    {
        if (reading) return;
        reading = true;
        Changed?.Invoke();
        try
        {
            Latest = await Backend.ReadStatusAsync(CancellationToken.None);
            Error = null;
        }
        catch (Exception error) when (error is ClientException or ContractException)
        {
            Error = error.Message;
        }
        finally
        {
            reading = false;
        }
        Changed?.Invoke();
    }
}
