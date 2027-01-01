namespace AgentQueue.Core.Shell;

/// <summary>
/// How the app quits, step by step: each step is bounded, its failure is noted and the quit goes on with the next, so no step can leave the quit half done (a flyout that
/// would not close, a helper that would not stop, a harness that would not end). The steps stop things; what ends the process is <see cref="EndsProcess"/>, armed once they are
/// over.
/// </summary>
public sealed class QuitSteps(Action<string> note, Func<TimeSpan, CancellationToken, Task>? delay = null)
{
    private readonly Func<TimeSpan, CancellationToken, Task> wait = delay ?? Task.Delay;

    /// <summary>Runs one step and says whether it finished in time without failing. It never throws, and it returns once the step finished or <paramref name="bound"/> passed.</summary>
    public async Task<bool> RunAsync(string name, Func<Task> step, TimeSpan bound)
    {
        Task started;
        try
        {
            started = step();
        }
        catch (Exception error)
        {
            note($"Quit: {name} failed: {error}");
            return false;
        }
        using var cancel = new CancellationTokenSource();
        var elapsed = wait(bound, cancel.Token);
        // Not ConfigureAwait(false): the app's steps close windows, which is the UI thread's.
        if (await Task.WhenAny(started, elapsed) != started)
        {
            // A step that was left behind may still fail later: that is observed, not raised.
            _ = started.ContinueWith(late => _ = late.Exception, CancellationToken.None, TaskContinuationOptions.OnlyOnFaulted, TaskScheduler.Default);
            note($"Quit: {name} did not finish within {bound.TotalSeconds:0} seconds; the quit goes on without it.");
            return false;
        }
        cancel.Cancel();
        try
        {
            await started;
            return true;
        }
        catch (Exception error)
        {
            note($"Quit: {name} failed: {error}");
            return false;
        }
    }

    /// <summary>
    /// The last resort, armed once the helpers are stopped: a process that still lives <paramref name="after"/> the quit asked it to end ends by <paramref name="lastResort"/>
    /// (the app gives up its lock and calls <see cref="Environment.Exit(int)"/>). It runs on a thread of its own, which never keeps the process alive, so a UI thread that is stuck
    /// or a window that was kept alive cannot stop it.
    /// </summary>
    public static void EndsProcess(TimeSpan after, Action lastResort)
    {
        var watcher = new Thread(() =>
        {
            using var never = new ManualResetEventSlim();
            never.Wait(after);
            lastResort();
        })
        { IsBackground = true, Name = "Agent Queue quit watchdog" };
        watcher.Start();
    }
}
