using AgentQueue.Core.Cli;

namespace AgentQueue.Core.Tests;

/// <summary>
/// The launch gate and the window's thread. The status poll runs on the window's thread and starts <c>agent-heavy</c> through <see cref="ProcessRunner"/>; while Ask agent holds
/// the gate for a launch of its own (a scanner may hold that for a while, and a launch may never return) that call must neither block its caller nor wait without end: its wait
/// is under its own deadline, so it ends as the ordinary "did not respond". These tests hold the gate themselves, so they share a collection with the other tests that start a
/// process, which would otherwise wait for it.
/// </summary>
[Collection(Collection)]
public sealed class LaunchGateTests
{
    public const string Collection = "Process launch";

    private static readonly TimeSpan Bound = TimeSpan.FromSeconds(60);

    [Fact]
    public async Task ACallThatCannotLaunchYetReturnsAtOnceAndFailsAtItsOwnDeadline()
    {
        await ProcessLaunch.Gate.WaitAsync();
        try
        {
            var runner = new ProcessRunner();
            // The call itself must come back (on a thread that would be the window's) without waiting for the gate: StartNew gives the task the call returned.
            var call = await Task.Factory.StartNew(() => runner.RunAsync("agent-heavy.exe", ["status", "--json"], null, TimeSpan.FromMilliseconds(200), CancellationToken.None)).WaitAsync(Bound);
            Assert.False(call.IsCompleted);
            var error = await Assert.ThrowsAsync<ClientException>(() => call).WaitAsync(Bound);
            Assert.Contains("did not respond", error.Message, StringComparison.Ordinal);
        }
        finally
        {
            ProcessLaunch.Gate.Release();
        }
    }

    [Fact]
    public async Task ACallThatIsCancelledWhileItWaitsIsCancelledAndTheGateStaysAvailable()
    {
        await ProcessLaunch.Gate.WaitAsync();
        using var cancel = new CancellationTokenSource();
        var call = new ProcessRunner().RunAsync("agent-heavy.exe", ["status", "--json"], null, TimeSpan.FromMinutes(5), cancel.Token);
        Assert.False(call.IsCompleted);
        await cancel.CancelAsync();
        await Assert.ThrowsAnyAsync<OperationCanceledException>(() => call).WaitAsync(Bound);
        ProcessLaunch.Gate.Release();
        // Nothing was left holding it: it can be taken again at once.
        Assert.True(await ProcessLaunch.Gate.WaitAsync(Bound));
        ProcessLaunch.Gate.Release();
    }
}
