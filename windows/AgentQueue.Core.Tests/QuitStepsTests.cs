using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>
/// A quit cannot end half done (a real PC once showed the helpers stopped and the icon gone while the app lived on): each step is bounded, a step that fails or hangs is noted,
/// and the next step and the end of the process still come.
/// </summary>
public class QuitStepsTests
{
    // A bound that is over the moment it is asked, so a step that never returns is bounded without a clock; and one that never is, so a step that returns is not.
    private static Task Elapsed(TimeSpan _, CancellationToken __) => Task.CompletedTask;
    private static Task Never(TimeSpan _, CancellationToken token) => Task.Delay(Timeout.Infinite, token);

    [Fact]
    public async Task AStepThatFinishesIsDoneAndSaysNothing()
    {
        var notes = new List<string>();
        var ran = false;
        Assert.True(await new QuitSteps(notes.Add, Never).RunAsync("helpers", () => { ran = true; return Task.CompletedTask; }, TimeSpan.FromSeconds(1)));
        Assert.True(ran);
        Assert.Empty(notes);
    }

    [Fact]
    public async Task AStepThatThrowsBeforeItReturnsATaskIsNotedAndTheQuitGoesOn()
    {
        var notes = new List<string>();
        var steps = new QuitSteps(notes.Add, Never);
        Assert.False(await steps.RunAsync("flyouts", () => throw new InvalidOperationException("the menu's host is closing"), TimeSpan.FromSeconds(1)));
        var next = false;
        Assert.True(await steps.RunAsync("helpers", () => { next = true; return Task.CompletedTask; }, TimeSpan.FromSeconds(1)));
        Assert.True(next);
        var note = Assert.Single(notes);
        Assert.Contains("flyouts failed", note, StringComparison.Ordinal);
        Assert.Contains("the menu's host is closing", note, StringComparison.Ordinal);
    }

    [Fact]
    public async Task AStepThatFailsLaterIsNotedToo()
    {
        var notes = new List<string>();
        Assert.False(await new QuitSteps(notes.Add, Never).RunAsync("helpers", async () =>
        {
            await Task.Yield();
            throw new IOException("the pipe broke");
        }, TimeSpan.FromSeconds(1)));
        Assert.Contains("helpers failed", Assert.Single(notes), StringComparison.Ordinal);
    }

    [Fact]
    public async Task AStepThatNeverReturnsIsGivenUpOnAtItsBoundAndItsLateFailureIsNoted()
    {
        var notes = new List<string>();
        var late = new TaskCompletionSource();
        var hung = new TaskCompletionSource();
        var steps = new QuitSteps(note => { notes.Add(note); if (note.Contains("after it was given up on", StringComparison.Ordinal)) late.SetResult(); }, Elapsed);
        Assert.False(await steps.RunAsync("assist", () => hung.Task, TimeSpan.FromSeconds(15)));
        Assert.Contains("assist did not finish within 15 seconds", Assert.Single(notes), StringComparison.Ordinal);
        hung.SetException(new InvalidOperationException("the harness would not end"));
        await late.Task;
        Assert.Contains("the harness would not end", notes[^1], StringComparison.Ordinal);
    }

    [Fact]
    public void ASynchronousStepThatThrowsIsNotedAndTheNextOneRuns()
    {
        var notes = new List<string>();
        var steps = new QuitSteps(notes.Add, Never);
        steps.Run("the window", () => throw new InvalidOperationException("the window is closing"));
        var next = false;
        steps.Run("the icon", () => next = true);
        Assert.True(next);
        Assert.Contains("the window failed", Assert.Single(notes), StringComparison.Ordinal);
    }

    [Fact]
    public async Task ATimedOutStepDoesNotStopTheStepsAfterIt()
    {
        var notes = new List<string>();
        var order = new List<string>();
        var hung = new TaskCompletionSource();
        var steps = new QuitSteps(notes.Add, (bound, token) => bound == TimeSpan.FromSeconds(1) ? Task.CompletedTask : Never(bound, token));
        await steps.RunAsync("helpers", () => { order.Add("helpers"); return hung.Task; }, TimeSpan.FromSeconds(1));
        await steps.RunAsync("window", () => { order.Add("window"); return Task.CompletedTask; }, TimeSpan.FromSeconds(5));
        Assert.Equal(["helpers", "window"], order);
    }

    [Fact]
    public async Task TheLastResortRunsOnceTheTimeIsOver()
    {
        var ended = new TaskCompletionSource();
        QuitSteps.EndsProcess(TimeSpan.Zero, () => ended.SetResult());
        await ended.Task;
    }
}
