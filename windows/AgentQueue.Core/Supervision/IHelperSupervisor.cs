namespace AgentQueue.Core.Supervision;

/// <summary>What the first-run words and the notification-area icon say about the helpers the app owns.</summary>
public sealed record SupervisorStatus(string Word, bool IsFailure);

/// <summary>
/// The seam for <c>agent-heavy supervise</c> (ADR 0014 decisions 6 and 7). The app owns its helpers through that
/// child and a lifeline, and quitting or killing the app must stop them while queue jobs keep running. WP6b
/// defines the protocol (the lifeline, the status channel, build pinning) and the kill-on-close Job Object; until
/// it merges, <see cref="NotWiredSupervisor"/> stands in and says so.
/// </summary>
public interface IHelperSupervisor : IAsyncDisposable
{
    SupervisorStatus Status { get; }
    event Action<SupervisorStatus>? StatusChanged;
    Task StartAsync(CancellationToken cancellation);
}

public sealed class NotWiredSupervisor : IHelperSupervisor
{
    public SupervisorStatus Status { get; } = new("The queue helpers are not started by this build yet.", IsFailure: false);
    public event Action<SupervisorStatus>? StatusChanged { add { } remove { } }
    public Task StartAsync(CancellationToken cancellation) => Task.CompletedTask;
    public ValueTask DisposeAsync() => ValueTask.CompletedTask;
}
