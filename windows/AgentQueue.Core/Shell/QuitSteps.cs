namespace AgentQueue.Core.Shell;

/// <summary>
/// How the app quits, step by step: a step that fails, or that returns a task which does not finish within its bound, is noted and the quit goes on with the next, so no step can
/// leave the quit half done (a helper that would not stop, a harness that would not end). What this cannot bound is a step that blocks its own thread before it returns (closing
/// a window, say): that is what <see cref="EndsProcess"/> is for, armed when the quit starts and again once the steps are over.
/// </summary>
public sealed class QuitSteps(Action<string> note, Func<TimeSpan, CancellationToken, Task>? delay = null)
{
    private readonly Func<TimeSpan, CancellationToken, Task> wait = delay ?? Task.Delay;

    /// <summary>A step of synchronous work: a failure is noted and the quit goes on. Nothing bounds how long it takes.</summary>
    public void Run(string name, Action step)
    {
        try
        {
            step();
        }
        catch (Exception error)
        {
            note($"Quit: {name} failed: {error}");
        }
    }

    /// <summary>
    /// Runs one step that returns a task and says whether it finished in time without failing. It never throws, and it returns once the task finished or <paramref name="bound"/> passed.
    /// A step that blocks before it returns its task is not bounded by this (see <see cref="EndsProcess"/>).
    /// </summary>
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
        // Not ConfigureAwait(false): the app's steps continue on the UI thread, where windows are closed.
        if (await Task.WhenAny(started, elapsed) != started)
        {
            // A step that was left behind may still fail later: that is noted too, not raised.
            _ = started.ContinueWith(late => note($"Quit: {name} failed after it was given up on: {late.Exception}"), CancellationToken.None, TaskContinuationOptions.OnlyOnFaulted, TaskScheduler.Default);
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
    /// A last resort, armed when the quit starts and again once its steps are over: a process that still lives <paramref name="after"/> later ends by <paramref name="lastResort"/>.
    /// It runs on a thread of its own, which never keeps the process alive, so a UI thread that is stuck or a window that was kept alive cannot stop it.
    /// </summary>
    public static void EndsProcess(TimeSpan after, Action lastResort)
    {
        var watcher = new Thread(() =>
        {
            Thread.Sleep(after);
            lastResort();
        })
        { IsBackground = true, Name = "Agent Queue quit watchdog" };
        watcher.Start();
    }
}
