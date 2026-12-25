using System.Globalization;
using System.Text.Json;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>
/// The System page's words, numbers and contract against the shared record (<c>native/tests/fixtures/ui-copy.json</c>) and the status Go
/// writes for a Windows host (<c>status-windows.json</c>, pinned by <c>TestStatusContractGolden</c>).
/// </summary>
public class SystemWordsTests
{
    private static readonly CultureInfo English = CultureInfo.GetCultureInfo("en-US");

    private static JsonElement Copy(string key)
    {
        using var copy = JsonDocument.Parse(Repository.Fixture("ui-copy.json"));
        return copy.RootElement.GetProperty(key).Clone();
    }

    private static string[] Strings(JsonElement list) => list.EnumerateArray().Select(item => item.GetString()!).ToArray();

    private static void Same(IEnumerable<string> expected, IEnumerable<string> actual) => Assert.Equal(expected, actual);

    private static Snapshot Windows() => SnapshotParser.Parse(Repository.Fixture("status-windows.json"), "windows status");

    [Fact]
    public void TheSystemCopyIsTheSharedCopy()
    {
        var page = Copy("systemPage");
        Same(Strings(page.GetProperty("unavailable")), [SystemWords.Unavailable.Title, SystemWords.Unavailable.NoQueue, SystemWords.Unavailable.OldController]);
        foreach (var (have, key) in new[]
        {
            (SystemWords.Resources, "resources"), (SystemWords.Memory, "memory"), (SystemWords.Cpu, "cpu"), (SystemWords.MemoryLegend, "memoryLegend"),
            (SystemWords.CpuLegend, "cpuLegend"), (SystemWords.SwapLine, "swapLine"), (SystemWords.Collecting, "collecting"),
            (SystemWords.HostUnavailable, "hostUnavailable"), (SystemWords.SchedulerNow, "schedulerNow"), (SystemWords.SwapBrake, "swapBrake"),
            (SystemWords.OverHeadroomLink, "overHeadroomLink"),
        })
            Assert.Equal(have, page.GetProperty(key).GetString());

        var hogs = page.GetProperty("hogs");
        Assert.Equal(SystemWords.HogsTitle, hogs.GetProperty("title").GetString());
        Assert.Equal(SystemWords.HogsSubtitle, hogs.GetProperty("subtitle").GetString());
        Same(Strings(hogs.GetProperty("none")), [SystemWords.HogsNone.Title, SystemWords.HogsNone.Message]);
        Same(Strings(hogs.GetProperty("unnamed")), [SystemWords.HogsUnnamed.Title, SystemWords.HogsUnnamed.Message]);
        Assert.Equal(SystemWords.HogDetail, hogs.GetProperty("detail").GetString());
        Same(Strings(hogs.GetProperty("process")), [SystemWords.Process.One, SystemWords.Process.Many]);
        // Every category Go publishes has its chip, the Mac's.
        foreach (var category in Enum.GetValues<HogCategory>())
            Assert.Equal(SystemWords.Category(category), hogs.GetProperty("categories").GetProperty(JsonNamingPolicy.CamelCase.ConvertName(category.ToString())).GetString());
        Assert.Equal(Enum.GetValues<HogCategory>().Length, hogs.GetProperty("categories").EnumerateObject().Count());

        var advice = page.GetProperty("advice");
        foreach (var (have, key) in new[]
        {
            (SystemWords.AdviceTitle, "title"), (SystemWords.AdviceSubtitle, "subtitle"), (SystemWords.AdviceSignals, "signals"), (SystemWords.Kill, "kill"),
            (SystemWords.AdviceOtherApps, "otherApps"), (SystemWords.AdviceOnly, "only"), (SystemWords.AdviceLink, "link"),
            (SystemWords.AdviceReading, "reading"), (SystemWords.AdviceNone, "none"),
        })
            Assert.Equal(have, advice.GetProperty(key).GetString());
    }

    [Fact]
    public void TheMetersCopyIsTheSharedCopy()
    {
        var meters = Copy("queueControls").GetProperty("meters");
        foreach (var (have, key) in new[]
        {
            (SystemWords.HostFree, "free"), (SystemWords.HostPressure, "pressure"), (SystemWords.MetersUnavailable, "unavailable"),
            (SystemWords.HostUnknown, "unknown"), (SystemWords.HostSummary, "summary"), (SystemWords.HostCollecting, "collecting"),
        })
            Assert.Equal(have, meters.GetProperty(key).GetString());
        Same(Strings(Copy("queueControls").GetProperty("notes")), [SystemWords.NotesHelp, SystemWords.NotesHint]);
        Assert.Equal(SystemWords.TopApp, Copy("queueControls").GetProperty("topApp").GetString());
    }

    [Fact]
    public void ThePlatformWordsAreTheSharedPairs()
    {
        var pairs = Copy("platformWords").EnumerateArray().Select(pair => (pair[0].GetString()!, pair[1].GetString()!)).ToList();
        Assert.Equal<IEnumerable<(string, string)>>(pairs, Words.PlatformPairs);
        Assert.Equal("The computer is short, but this computer and the computer's apps.", Words.Platform("The Mac is short, but this Mac and the Mac's apps."));
        // The Mac's static copy never says "Mac" on this platform.
        foreach (var text in new[] { SystemWords.HogsSubtitle, SystemWords.HogsNone.Message, SystemWords.HogsUnnamed.Message, SystemWords.AdviceOtherApps })
            Assert.DoesNotContain("Mac", Words.Platform(text), StringComparison.Ordinal);
    }

    [Fact]
    public void TheNumbersAreSpelledAsTheMacSpellsThem()
    {
        foreach (var pair in Copy("cores").EnumerateArray()) Assert.Equal(pair[1].GetString(), Words.Cores(pair[0].GetDouble(), English));
        foreach (var triple in Copy("cpuLoads").EnumerateArray()) Assert.Equal(triple[2].GetString(), Words.CpuLoad(triple[0].GetDouble(), triple[1].GetDouble(), English));
        var snapshot = Windows();
        foreach (var app in Copy("topApp").EnumerateArray())
        {
            var hog = new Hog { Category = HogCategory.Other, CpuCores = 0, MemoryBytes = app.GetProperty("memoryBytes").GetInt64(), Name = app.GetProperty("name").GetString()!, Processes = 1 };
            Assert.Equal(app.GetProperty("text").GetString(), SystemWords.TopAppText(hog, English));
        }
        Assert.NotNull(snapshot.Scheduler);
        Assert.Equal("0%", Words.Percent(0, English));
        Assert.Equal("8%", Words.Percent(0.075, English));
        Assert.Equal("9%", Words.Percent(0.09375, English));
        Assert.Equal("100%", Words.Percent(1, English));
        Assert.Equal("1 kill", Words.Plural(1, "kill", "kills", English));
        Assert.Equal("0 kills", Words.Plural(0, "kill", "kills", English));
        Assert.Equal("1.234 kills", Words.Plural(1234, "kill", "kills", CultureInfo.GetCultureInfo("nl-NL")));
        Assert.Equal("5 processes", Words.Plural(5, "process", "processes", English));
        Assert.Equal("a and b.", Words.Fill("{} and {}.", "a", "b"));
        Assert.Equal("none", Words.Fill("none"));
        Assert.Equal("1,25 GiB", Words.Gibibytes(1_342_177_280, CultureInfo.GetCultureInfo("nl-NL")));
        Assert.Equal("1.25 GiB", Words.Gibibytes(1_342_177_280, CultureInfo.InvariantCulture));
    }

    [Fact]
    public void TheOverHeadroomNoticeIsFilledWithTheJobRowsNumbers()
    {
        // The notice the Swift test fills, with the same numbers.
        const string template = "Over headroom: 2 queue jobs are running and {memoryFree} of memory is free ({memoryFreeShare}), and {cpuIdleShare} of the CPU is idle.";
        var values = new OverHeadroomValues { CpuIdleShare = 0.25, MemoryFreeBytes = 1_610_612_736, MemoryFreeShare = 0.09375 };
        Assert.Equal("Over headroom: 2 queue jobs are running and 1.5 GiB of memory is free (9%), and 25% of the CPU is idle.", SystemWords.OverHeadroomNotice(template, values, English));
        Assert.Equal(template, SystemWords.OverHeadroomNotice(template, null, English));
    }

    [Fact]
    public void AWindowsHostParsesAndSaysNothingAboutTheMac()
    {
        var snapshot = Windows();
        var scheduler = snapshot.Scheduler!;
        var host = scheduler.Host!;
        var texts = new List<string>();
        foreach (var meter in new[] { SystemMeters.Memory(snapshot, scheduler, host, English), SystemMeters.Cpu(snapshot, scheduler, host, English) }) texts.Add(meter.AccessibleName);
        texts.Add(scheduler.BrakeState!.Word + scheduler.BrakeState.Detail);
        texts.Add(SystemWords.OverHeadroomNotice(scheduler.OverHeadroomText!, scheduler.OverHeadroomValues, English));
        texts.Add(SystemWords.SwapText(host, English));
        texts.Add(SystemWords.HostText(host, scheduler.Pressure?.Word, English));
        texts.AddRange(scheduler.Notes.Select(note => note.Text + note.Detail));
        texts.AddRange(scheduler.Hogs!.SelectMany(hog => new[] { hog.Name, hog.Suggestion ?? "", SystemWords.HogDetailText(hog, English) }));
        foreach (var text in texts) Assert.DoesNotContain("Mac", text, StringComparison.Ordinal);
        // Go's words for the platform: what Go publishes for a host with no Mac in it.
        Assert.Equal("Paused extra jobs: the computer is swapping", scheduler.Brake!.Reason);
        Assert.Equal(["containers", "browsers", "other", "queue"], scheduler.Hogs!.Select(hog => JsonNamingPolicy.CamelCase.ConvertName(hog.Category.ToString())));
        Assert.Equal("Containers and VMs", scheduler.Hogs![0].Name);
    }

    [Fact]
    public void TheMetersHaveTheMacsSharesAndLegends()
    {
        var snapshot = Windows();
        var scheduler = snapshot.Scheduler!;
        var host = scheduler.Host!;
        var memory = SystemMeters.Memory(snapshot, scheduler, host, English);
        // One running command with 1 GiB and 1.5 cores measured; the running lease has none and adds nothing.
        Assert.Equal(1.0 / 16, memory.Queue, 6);
        Assert.Equal((16 - 1.2 - 1) / 16, memory.Other, 2);
        Assert.Equal("Queue jobs 1 GiB · other apps 13.8 GiB · 1.2 GiB free of 16 GiB", memory.Legend);
        Assert.Equal(0.1, memory.HeadroomShare);
        Assert.Equal("Headroom 10%", memory.HeadroomLabel);
        Assert.Equal("Pressure high", memory.StateWord);
        Assert.Equal(Tone.Caution, memory.StateTone);
        Assert.Equal("Memory. Pressure high. " + memory.Legend + ". Headroom 10%", memory.AccessibleName);
        var cpu = SystemMeters.Cpu(snapshot, scheduler, host, English);
        Assert.Equal(1.5 / 8, cpu.Queue, 6);
        Assert.Equal(1.0 / 8, cpu.Other, 6);
        Assert.Equal("Queue jobs 1.5 CPU cores · other apps 1 CPU core · 8 cores", cpu.Legend);
        Assert.Null(cpu.StateWord);
        Assert.Equal("CPU. " + cpu.Legend + ". Headroom 10%", cpu.AccessibleName);
        Assert.Equal("Swap 1 GiB used · disk 20 GiB free · collecting rates", SystemWords.SwapText(host, English));
        Assert.Equal("Pressure high · 1.2 GiB available · CPU 2.5/8 cores · Collecting rates", SystemWords.HostText(host, scheduler.Pressure!.Word, English));
        Assert.Equal("4 GiB · 1.3 CPU cores · 1 process", SystemWords.HogDetailText(scheduler.Hogs![0], English));
        Assert.Equal("2.5 GiB · 0.4 CPU cores · 12 processes", SystemWords.HogDetailText(scheduler.Hogs![1], English));
    }

    [Fact]
    public void WithoutAPressureGoPublishedTheMeterSaysSoVisibly()
    {
        var json = System.Text.Json.Nodes.JsonNode.Parse(Repository.Fixture("status-windows.json"))!.AsObject();
        json["scheduler"]!.AsObject().Remove("pressure");
        var snapshot = SnapshotParser.Parse(json.ToJsonString(), "status without pressure");
        var memory = SystemMeters.Memory(snapshot, snapshot.Scheduler!, snapshot.Scheduler!.Host!, English);
        Assert.Equal("Pressure unknown", memory.StateWord);
        Assert.Equal(Tone.Neutral, memory.StateTone);
        Assert.Equal("Pressure unknown · 1.2 GiB available · CPU 2.5/8 cores · Collecting rates", SystemWords.HostText(snapshot.Scheduler.Host!, null, English));
    }

    [Fact]
    public void AnUnknownHogCategoryIsRefusedAtTheBoundary()
    {
        var json = System.Text.Json.Nodes.JsonNode.Parse(Repository.Fixture("status-windows.json"))!.AsObject();
        json["scheduler"]!["hogs"]![0]!.AsObject()["category"] = "games";
        Assert.Throws<ContractException>(() => SnapshotParser.Parse(json.ToJsonString(), "status with a new category"));
    }
}

public class AdviceTests
{
    private static readonly CultureInfo English = CultureInfo.GetCultureInfo("en-US");

    [Fact]
    public void TheRecordedAdviceParsesStrictly()
    {
        var advice = StrictJson.Parse<Advice>(Repository.Fixture("learning-advice.json"), "advice");
        Assert.Equal(AdviceAction.Lower, advice.Action);
        Assert.Equal(2, advice.Limit);
        Assert.Equal("Lower", advice.Word);
        Assert.Equal(Tone.Caution, advice.Tone);
        Assert.False(advice.OtherAppsPressure);
        Assert.Equal("40 finished jobs · at the limit 15% of the time · 5m waiting · 0 kills", SystemWords.AdviceSignalsText(advice.Signals, English));
        Assert.Equal(["advice", "--json"], QueueCommand.Advice.Arguments);
    }

    [Theory]
    [InlineData("action", "\"sideways\"")]
    [InlineData("tone", "\"orange\"")]
    [InlineData("extra", "1")]
    public void AnythingGoDoesNotDefineIsRefused(string member, string value)
    {
        var json = System.Text.Json.Nodes.JsonNode.Parse(Repository.Fixture("learning-advice.json"))!.AsObject();
        json[member] = System.Text.Json.Nodes.JsonNode.Parse(value);
        Assert.Throws<ContractException>(() => StrictJson.Parse<Advice>(json.ToJsonString(), "advice"));
    }

    [Fact]
    public void AMissingMemberOrSignalIsRefused()
    {
        var json = System.Text.Json.Nodes.JsonNode.Parse(Repository.Fixture("learning-advice.json"))!.AsObject();
        json["signals"]!.AsObject().Remove("kills");
        Assert.Throws<ContractException>(() => StrictJson.Parse<Advice>(json.ToJsonString(), "advice"));
        json = System.Text.Json.Nodes.JsonNode.Parse(Repository.Fixture("learning-advice.json"))!.AsObject();
        json.Remove("reason");
        Assert.Throws<ContractException>(() => StrictJson.Parse<Advice>(json.ToJsonString(), "advice"));
    }
}
