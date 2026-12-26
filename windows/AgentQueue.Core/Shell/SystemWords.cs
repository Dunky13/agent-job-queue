using System.Globalization;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>
/// The words of the System page and of the Queue page's meters, as the Mac writes them (<c>SystemSection.swift</c>, <c>HostMeters</c>).
/// <c>native/tests/fixtures/ui-copy.json</c> (<c>systemPage</c>, <c>queueControls</c>, <c>platformWords</c>) is the shared record, and the
/// tests compare these against it. A constant here is the Mac's sentence; <see cref="Words.Platform"/> words it for this machine where it
/// names the Mac, and every number is spelled by <see cref="Words"/>. Go decides which sentence, tone and number is shown (ADR 0014).
/// </summary>
public static class SystemWords
{
    public static readonly (string Title, string NoQueue, string OldController) Unavailable =
        ("Resource monitoring unavailable", "The queue cannot be read right now.", "Update the queue controller to enable resource monitoring.");

    public const string Resources = "Resources", Memory = "Memory", Cpu = "CPU";
    public const string MemoryLegend = "Queue jobs {} · other apps {} · {} free of {}", CpuLegend = "Queue jobs {} · other apps {} · {} cores";
    public const string SwapLine = "Swap {} used · disk {} free{}", Collecting = " · collecting rates";
    public const string HostUnavailable = "Host measurements unavailable.", SchedulerNow = "Scheduler now", SwapBrake = "Swap brake";
    public const string OverHeadroomLink = "Lower the limit or the headroom in Scheduling";

    public const string HogsTitle = "Using the most", HogsSubtitle = "Listed while the Mac is short of memory or CPU", HogDetail = "{} · {} · {}";
    public static readonly (string Title, string Message) HogsNone = ("Nothing to point at", "The Mac has room, so no app is named."),
        HogsUnnamed = ("No single app stands out", "The Mac is short, but no one app is large enough to name.");
    public static readonly (string One, string Many) Process = ("process", "processes");

    public const string AdviceTitle = "Queue advice", AdviceSubtitle = "From the last 7 days at the current limit";
    public const string AdviceSignals = "{} finished jobs · at the limit {} of the time · {} waiting · {}", Kill = "kill";
    public const string AdviceOtherApps = "The pressure came from other apps, not the queue. The apps using the most are below while the Mac is short.";
    public const string AdviceOnly = "Advice only; nothing changes by itself.", AdviceLink = "Change the limit in Scheduling";
    public const string AdviceReading = "Reading the advice…", AdviceNone = "No advice yet. Use Refresh to read it.";

    // The Queue page's meters (queueControls.meters, queueControls.notes, queueControls.topApp).
    public const string HostFree = "{} free", HostPressure = " · {}", HostUnknown = "Pressure unknown";
    public const string HostSummary = "{} · {} available · CPU {}{}", HostCollecting = " · Collecting rates";
    public const string MetersUnavailable = "Resource monitoring unavailable. Update the queue controller to enable scheduling controls.";
    public const string TopApp = "Using the most: {} {}";
    public const string NotesHelp = "{} Opens System.", NotesHint = "Opens System";

    /// <summary>A hog's chip: the Mac's name for each category Go publishes.</summary>
    public static string Category(HogCategory category) => category switch
    {
        HogCategory.Containers => "Containers",
        HogCategory.Simulators => "Simulators",
        HogCategory.Agents => "Agents",
        HogCategory.Browsers => "Browsers",
        HogCategory.Ides => "Editors",
        HogCategory.Queue => "Queue jobs",
        HogCategory.Other => "App",
        _ => throw new ContractException($"The queue sent the hog category {category}, which the page has no name for."),
    };

    /// <summary>The over-headroom notice with its numbers spelled as the job rows spell them; a template without its numbers is shown as it is.</summary>
    public static string OverHeadroomNotice(string template, OverHeadroomValues? values, CultureInfo culture) =>
        values is null ? template : template
            .Replace("{memoryFree}", Words.Gibibytes(values.MemoryFreeBytes, culture), StringComparison.Ordinal)
            .Replace("{memoryFreeShare}", Words.Percent(values.MemoryFreeShare, culture), StringComparison.Ordinal)
            .Replace("{cpuIdleShare}", Words.Percent(values.CpuIdleShare, culture), StringComparison.Ordinal);

    /// <summary>The app using the most, as the meters' caption names it.</summary>
    public static string TopAppText(Hog hog, CultureInfo culture) => Words.Fill(TopApp, hog.Name, Words.Gibibytes(hog.MemoryBytes, culture));

    /// <summary>The meters in words for a screen reader; <paramref name="pressure"/> is Go's memory pressure word.</summary>
    public static string HostText(Host host, string? pressure, CultureInfo culture) =>
        Words.Fill(HostSummary, pressure ?? HostUnknown, Words.Gibibytes(host.AvailableMemoryBytes, culture), Words.CpuLoad(host.CpuBusyCores, host.CpuCores, culture),
            host.Complete == false ? HostCollecting : "");

    /// <summary>"4 GiB · 1.3 CPU cores · 5 processes".</summary>
    public static string HogDetailText(Hog hog, CultureInfo culture) =>
        Words.Fill(HogDetail, Words.Gibibytes(hog.MemoryBytes, culture), Words.Cores(hog.CpuCores, culture), Words.Plural(hog.Processes, Process.One, Process.Many, culture));

    /// <summary>"The swap line": what the host measured about swap and disk, with a note while the rates are still being collected.</summary>
    public static string SwapText(Host host, CultureInfo culture) =>
        Words.Fill(SwapLine, Words.Gibibytes(host.SwapUsedBytes, culture), Words.Gibibytes(host.DiskFreeBytes, culture), host.Complete == false ? Collecting : "");

    /// <summary>The advice's counts, in the Mac's words.</summary>
    public static string AdviceSignalsText(AdviceSignals signals, CultureInfo culture) =>
        Words.Fill(AdviceSignals, signals.FinishedJobs.ToString(CultureInfo.InvariantCulture), Words.Percent(signals.FullShare, culture),
            Words.Duration(signals.WaitSeconds), Words.Plural(signals.Kills, Kill, Kill + "s", culture));
}
