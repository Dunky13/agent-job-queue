using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;

namespace AgentQueue.Status;

/// <summary>Where the pages read the queue and send accepted changes. The shell never reaches the daemon any other way.</summary>
internal interface IQueueBackend
{
    Task<(Snapshot Snapshot, string Raw)> ReadStatusAsync(CancellationToken cancellation);
    Task<string> ChangeAsync(QueueCommand command, CancellationToken cancellation);
}

internal sealed class CliBackend(QueueClient client) : IQueueBackend
{
    public Task<(Snapshot Snapshot, string Raw)> ReadStatusAsync(CancellationToken cancellation) => client.StatusAsync(cancellation);
    public Task<string> ChangeAsync(QueueCommand command, CancellationToken cancellation) => client.ChangeAsync(command, cancellation);
}

/// <summary>A recorded status for the screenshots and the launch check. It changes nothing and says so.</summary>
internal sealed class FixtureBackend(string path) : IQueueBackend
{
    public Task<(Snapshot Snapshot, string Raw)> ReadStatusAsync(CancellationToken cancellation)
    {
        var raw = File.ReadAllText(path);
        return Task.FromResult((SnapshotParser.Parse(raw, "status fixture"), raw));
    }

    public Task<string> ChangeAsync(QueueCommand command, CancellationToken cancellation) =>
        Task.FromResult("Showing a recorded queue. Nothing was changed.");
}
