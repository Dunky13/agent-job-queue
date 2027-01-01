#if TEST_HOOKS
using System.Threading.Channels;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Supervision;
using AgentQueue.Flyouts;

namespace AgentQueue.Supervision;

/// <summary>
/// A <c>supervise</c> that is slow to stop, for the quit cases over a recorded queue (<c>--slow-helpers</c>), which has no helpers of its own: asked to stop it reports
/// one helper as finishing and stays until Stop waiting arrives, else until the app ends it at its grace. The real HelperSupervisor reads it. Each command it gets is
/// written to the panel's journal.
/// </summary>
internal sealed class SlowStopSupervise : ISuperviseLauncher, ISuperviseSession, IProcessRunner
{
    private readonly Channel<string> lines = Channel.CreateUnbounded<string>();
    private readonly TaskCompletionSource<int> exited = new(TaskCreationOptions.RunContinuationsAsynchronously);

    public SlowStopSupervise() => Output = new Reader(lines.Reader);

    public TextReader Output { get; }
    public int ProcessId => 1;
    public bool Confined => true;
    public Task<int> Exited => exited.Task;

    public ISuperviseSession Launch(string executable)
    {
        Emit("""{"type":"startup","state":"ready"}""");
        return this;
    }

    // The build check asks for the helpers' build: the app's own.
    public Task<ProcessResult> RunAsync(string executable, IReadOnlyList<string> arguments, string? input, TimeSpan timeout, CancellationToken cancellation) =>
        Task.FromResult(new ProcessResult(0, $"{AppBuild.Number}\n"));

    public Task SendAsync(string line)
    {
        PanelJournal.Write("supervise " + line.Trim());
        if (line == SuperviseProtocol.Command.Stop) Emit("""{"type":"helper","helper":"queue","phase":"stopping"}""");
        if (line == SuperviseProtocol.Command.StopWaiting)
        {
            Emit("""{"type":"helper","helper":"queue","phase":"stopped"}""");
            End(0);
        }
        return Task.CompletedTask;
    }

    public void Kill() => End(-1);

    public ValueTask DisposeAsync() => ValueTask.CompletedTask;

    private void Emit(string line) => lines.Writer.TryWrite(line);

    private void End(int code)
    {
        lines.Writer.TryComplete();
        exited.TrySetResult(code);
    }

    private sealed class Reader(ChannelReader<string> reader) : TextReader
    {
        public override async Task<string?> ReadLineAsync() => await reader.WaitToReadAsync().ConfigureAwait(false) && reader.TryRead(out var line) ? line : null;
    }
}
#endif
