using System.Runtime.CompilerServices;
using Xunit.Sdk;

namespace AgentQueue.Core.Tests;

/// <summary>
/// A bound on what a test waits for, which only makes a wait that never ends fail loudly, naming it: nothing in a test waits for a clock to pass. The bound is long
/// enough that no healthy run is near it.
/// </summary>
internal static class AsyncBounds
{
    private static readonly TimeSpan Bound = TimeSpan.FromSeconds(60);

    public static async Task Bounded(this Task task, [CallerArgumentExpression(nameof(task))] string? what = null)
    {
        try
        {
            await task.WaitAsync(Bound);
        }
        catch (TimeoutException)
        {
            throw new XunitException($"The test gave up waiting for: {what}");
        }
    }

    public static async Task<T> Bounded<T>(this Task<T> task, [CallerArgumentExpression(nameof(task))] string? what = null)
    {
        try
        {
            return await task.WaitAsync(Bound);
        }
        catch (TimeoutException)
        {
            throw new XunitException($"The test gave up waiting for: {what}");
        }
    }
}
