namespace AgentQueue;

/// <summary>The time the rows measure against. A test-hook build can pin it so a screenshot shows the same elapsed time as the Mac's.</summary>
internal static class Clock
{
    public static Func<DateTimeOffset> Now { get; set; } = () => DateTimeOffset.Now;
}
