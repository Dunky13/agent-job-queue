using System.Reflection;
using AgentQueue.Core.Supervision;
using AgentQueue.Core.Updates;

namespace AgentQueue;

/// <summary>The build number linked into this app, compared with the helpers' (build pinning), and what the updater needs to know about this build.</summary>
internal static class AppBuild
{
    private static string? Metadata(string key) => Assembly.GetExecutingAssembly().GetCustomAttributes<AssemblyMetadataAttribute>().FirstOrDefault(a => a.Key == key)?.Value;

    public static int Number { get; } = BuildPin.Parse(Metadata("AgentQueueBuild"));

    /// <summary>The version, whether this build was published, the key it trusts for updates and the feed and signer it was built with.</summary>
    public static UpdateBuild Update { get; } = new(
        Metadata("AgentQueueVersion") is { Length: > 0 } version ? version : null,
        Number,
        string.Equals(Metadata("AgentQueuePublished"), "true", StringComparison.Ordinal),
        Metadata("UpdatePublicKey") is { Length: > 0 } key ? key : null,
        Metadata("UpdateFeedUrl") is { Length: > 0 } feed ? feed : UpdateBuild.ProductionFeed,
        Metadata("UpdateSigner") is { Length: > 0 } signer ? signer : null);
}
