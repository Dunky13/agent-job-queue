using System.Reflection;
using AgentQueue.Core.Supervision;

namespace AgentQueue;

/// <summary>The build number linked into this app, compared with the helpers' (build pinning).</summary>
internal static class AppBuild
{
    public static int Number { get; } = BuildPin.Parse(
        Assembly.GetExecutingAssembly().GetCustomAttributes<AssemblyMetadataAttribute>().FirstOrDefault(a => a.Key == "AgentQueueBuild")?.Value);
}
