using System.Reflection;
using AgentQueue.Core.Supervision;

namespace AgentQueue;

/// <summary>The build number linked into this app, compared with the helpers' (build pinning).</summary>
internal static class AppBuild
{
    public static int Number { get; } = BuildPin.Parse(Linked("AgentQueueBuild"));

    /// <summary>The release version linked into this app (the repository's VERSION unless a release names one), which a problem report names.</summary>
    public static string Version { get; } = Linked("AgentQueueVersion") ?? "unknown";

    private static string? Linked(string key) => Assembly.GetExecutingAssembly().GetCustomAttributes<AssemblyMetadataAttribute>().FirstOrDefault(a => a.Key == key)?.Value;
}
