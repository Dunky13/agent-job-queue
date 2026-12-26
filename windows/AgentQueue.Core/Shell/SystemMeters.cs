using System.Globalization;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>
/// One resource as a bar: the queue's share, other apps' share and the free rest, with a mark where the headroom starts
/// (<c>CapacityMeter</c> on the Mac). The shares are drawing arithmetic over Go's measurements, as on the Mac; the headroom, the
/// pressure word and its tone are Go's.
/// </summary>
public sealed record CapacityMeter(string Title, double Queue, double Other, double? HeadroomShare, string? HeadroomLabel, string Legend, string? StateWord, Tone StateTone)
{
    /// <summary>What a screen reader says for the whole meter: its name, the state, the legend and the headroom (the words beside it are hidden).</summary>
    public string AccessibleName => string.Join(". ", new[] { Title, StateWord, Legend, HeadroomLabel }.Where(part => part is not null));
}

public static class SystemMeters
{
    /// <summary>The memory meter; the pressure is Go's word in Go's tone, and says so visibly when Go published none.</summary>
    public static CapacityMeter Memory(Snapshot snapshot, Scheduler scheduler, Host host, CultureInfo culture)
    {
        var total = Math.Max(host.TotalMemoryBytes, 1);
        var queue = Observed(snapshot).Sum(o => o.MemoryBytes);
        var used = host.TotalMemoryBytes - host.AvailableMemoryBytes;
        var other = Math.Max(used - queue, 0);
        return new CapacityMeter(SystemWords.Memory, queue / total, other / total, scheduler.Headroom?.MemoryShare, scheduler.Headroom?.MemoryLabel,
            Words.Fill(SystemWords.MemoryLegend, Words.Gibibytes(queue, culture), Words.Gibibytes(other, culture), Words.Gibibytes(host.AvailableMemoryBytes, culture), Words.Gibibytes(host.TotalMemoryBytes, culture)),
            scheduler.Pressure?.Word ?? SystemWords.HostUnknown, scheduler.Pressure?.Tone ?? Tone.Neutral);
    }

    public static CapacityMeter Cpu(Snapshot snapshot, Scheduler scheduler, Host host, CultureInfo culture)
    {
        var cores = Math.Max(host.CpuCores, 1);
        var queue = Observed(snapshot).Sum(o => o.CpuCores);
        var other = Math.Max(host.CpuBusyCores - queue, 0);
        return new CapacityMeter(SystemWords.Cpu, queue / cores, other / cores, scheduler.Headroom?.CpuShare, scheduler.Headroom?.CpuLabel,
            Words.Fill(SystemWords.CpuLegend, Words.Cores(queue, culture), Words.Cores(other, culture), ((long)host.CpuCores).ToString(culture)),
            null, Tone.Neutral);
    }

    // What the running jobs are measured using; a running job with no measurement yet adds nothing.
    private static IEnumerable<Observation> Observed(Snapshot snapshot) =>
        snapshot.Jobs.Where(job => job.List == JobList.Running).Select(job => job.Resources?.Observed).OfType<Observation>();

    /// <summary>The Queue page's memory meter fill: the share of memory in use.</summary>
    public static double MemoryUsed(Host host) => 1 - host.AvailableMemoryBytes / Math.Max(host.TotalMemoryBytes, 1);

    /// <summary>The Queue page's CPU meter fill: the busy cores of the total.</summary>
    public static double CpuBusy(Host host) => host.CpuBusyCores / Math.Max(host.CpuCores, 1);
}
