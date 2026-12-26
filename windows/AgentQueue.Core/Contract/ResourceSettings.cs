using System.Text.Json.Serialization;

namespace AgentQueue.Core.Contract;

// What `agent-heavy settings get` prints (wire.Settings in internal/wire): the headroom kept free when Adaptive adds jobs, and the whole
// percents Go accepts for it with the sentences that name and refuse them. Read as strictly as the status. Go owns the range and the
// sentences (ADR 0014), so the page never writes "5 to 50" itself.

public sealed class ResourceSettings
{
    [JsonPropertyName("headroom.cpu")] public required int HeadroomCpu { get; init; }
    [JsonPropertyName("headroom.memory")] public required int HeadroomMemory { get; init; }
    [JsonPropertyName("headroomRange")] public required HeadroomRange Range { get; init; }

    /// <summary>Parses the settings; a range that runs backwards is not understood (the Mac refuses it too).</summary>
    public static ResourceSettings Parse(string raw)
    {
        var settings = StrictJson.Parse<ResourceSettings>(raw, "headroom settings");
        if (settings.Range.Min > settings.Range.Max) throw new ContractException("The headroom settings do not match the queue contract: the range runs backwards.");
        return settings;
    }
}

public sealed class HeadroomRange
{
    public required string CpuError { get; init; }
    public required int Max { get; init; }
    public required string MemoryError { get; init; }
    public required int Min { get; init; }
    public required string Text { get; init; }
}

/// <summary>The two headroom settings Go keeps; <c>settings set</c> takes their names.</summary>
public enum HeadroomKey { Memory, Cpu }
