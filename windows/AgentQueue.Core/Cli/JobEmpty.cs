using System.Diagnostics;

namespace AgentQueue.Core.Cli;

/// <summary>
/// How a harness's job is found empty. The count of processes the job still holds is the proof; its completion port's message that the last one ended is only a reason
/// to look sooner, because the documentation does not promise a message is delivered. A message that never comes costs one slice of waiting, not the answer.
/// </summary>
internal static class JobEmpty
{
    /// <summary>
    /// Waits until <paramref name="active"/> says nothing is left, looking each time <paramref name="wake"/> returns (a message from the job, or the end of a slice with none)
    /// and at the end of <paramref name="limit"/>.
    /// </summary>
    public static bool Wait(Func<int> active, Func<TimeSpan, bool> wake, TimeSpan limit, TimeSpan slice)
    {
        var clock = Stopwatch.StartNew();
        while (true)
        {
            if (active() == 0) return true;
            var left = limit - clock.Elapsed;
            if (left <= TimeSpan.Zero) return false;
            _ = wake(left < slice ? left : slice);
        }
    }
}
