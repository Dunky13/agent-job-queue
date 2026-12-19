using System.Text.Json;
using System.Text.Json.Nodes;

namespace AgentQueue.Core.Contract;

/// <summary>Parses a status answer: the typed contract, plus the one rule the types cannot state.</summary>
public static class SnapshotParser
{
    // Go flattens a lease's members into the job: a job carries all of them or none (wire.Lease).
    private static readonly string[] LeaseKeys = ["expiresAt", "grantedAt", "label", "meta", "ownerAlive", "ownerPid", "position", "queuedAt", "reason", "renewedAt"];

    public static Snapshot Parse(string json, string what)
    {
        var snapshot = StrictJson.Parse<Snapshot>(json, what);
        var root = JsonNode.Parse(json, documentOptions: new JsonDocumentOptions { AllowTrailingCommas = false })!.AsObject();
        foreach (var job in root["jobs"]!.AsArray())
        {
            var present = LeaseKeys.Count(job!.AsObject().ContainsKey);
            if (present is not (0 or 10))
                throw new ContractException($"The {what} does not match the queue contract: job {(int?)job["id"]} has {present} of the 10 lease members.");
        }
        return snapshot;
    }

    /// <summary>
    /// What the Queue page shows, as text. Two answers with the same fingerprint need no redraw. The time of the
    /// reading and the scheduler's moving metrics are left out, as the Mac's <c>hasSameContent</c> does.
    /// </summary>
    public static string Fingerprint(string json)
    {
        var root = JsonNode.Parse(json)!.AsObject();
        root.Remove("updatedAt");
        root.Remove("scheduler");
        return root.ToJsonString();
    }
}
