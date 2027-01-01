using System.Globalization;
using System.Text.Json;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>
/// The Learning page's words and numbers against the shared record (<c>native/tests/fixtures/ui-copy.json</c>: <c>learning</c>, <c>learningPage</c>, <c>learningFindings</c>
/// and <c>estimates</c>, which the Mac's own tests read too), and against the groups Go writes.
/// </summary>
public class LearningWordsTests
{
    private static readonly CultureInfo English = CultureInfo.GetCultureInfo("en-US");
    private static readonly CultureInfo Dutch = CultureInfo.GetCultureInfo("nl-NL");
    private static readonly double[] Ratios = [1.25, 1.2, 2.5, 2.04];
    private static readonly string[] Tools = ["go", "javascript", "gmake", "xcode"];

    private static JsonElement Copy(string key)
    {
        using var copy = JsonDocument.Parse(Repository.Fixture("ui-copy.json"));
        return copy.RootElement.GetProperty(key).Clone();
    }

    private static string[] Shared() => [.. Copy("learning").EnumerateArray().Select(item => item.GetString()!)];

    [Fact]
    public void EveryWordOfTheSharedListThatThePageShowsIsTheMacsWord()
    {
        var shared = Shared();
        string[] shown =
        [
            LearningWords.Search, LearningWords.Significant, LearningWords.AnyProject, LearningWords.AnyTool, LearningWords.AnyConfidence, LearningWords.NoMatchTitle, LearningWords.NoMatch,
            LearningWords.NothingTitle, LearningWords.Nothing, LearningWords.NoWorkloads, LearningWords.PreviousPage, LearningWords.NextPage, LearningWords.LoadingGroup,
            LearningWords.GroupUnavailableTitle, LearningWords.GroupUnavailable, LearningWords.Estimate, LearningWords.NoEstimate, LearningWords.Runs, LearningWords.Successful,
            LearningWords.Incomplete, LearningWords.PeakMemory, LearningWords.PeakCpu, LearningWords.LastRun, LearningWords.Parameters, LearningWords.NoParameters,
            LearningWords.Pinned, LearningWords.Ignored, LearningWords.NotSignificant, LearningWords.Workloads, LearningWords.FindWorkload, LearningWords.PreviousWorkloads,
            LearningWords.NextWorkloads, LearningWords.NoWorkloadMatch, LearningWords.Variants, LearningWords.RecentRuns, LearningWords.NoRuns, LearningWords.Reload,
        ];
        // The two that name the machine are the Mac's words in this platform's: "this Mac" is "this computer".
        foreach (var word in shown) Assert.Contains(shared.Select(Words.Platform), item => item == word);
        Assert.Equal(shown.Length, shown.Distinct().Count());
        Assert.DoesNotContain(shown, word => word.Contains("Mac", StringComparison.Ordinal));
    }

    [Fact]
    public void TheSharedListIsExactlyTheWordsThePageShows()
    {
        string[] all =
        [
            LearningWords.Search, LearningWords.Significant, LearningWords.AnyProject, LearningWords.AnyTool, LearningWords.AnyConfidence, LearningWords.NoMatchTitle, LearningWords.NoMatch,
            LearningWords.NothingTitle, LearningWords.Nothing, LearningWords.NoWorkloads, LearningWords.PreviousPage, LearningWords.NextPage, LearningWords.LoadingGroup,
            LearningWords.GroupUnavailableTitle, LearningWords.GroupUnavailable, LearningWords.Estimate, LearningWords.NoEstimate, LearningWords.Runs, LearningWords.Successful,
            LearningWords.Incomplete, LearningWords.PeakMemory, LearningWords.PeakCpu, LearningWords.LastRun, LearningWords.Parameters, LearningWords.NoParameters,
            LearningWords.Pinned, LearningWords.Ignored, LearningWords.NotSignificant, LearningWords.Workloads, LearningWords.FindWorkload, LearningWords.PreviousWorkloads,
            LearningWords.NextWorkloads, LearningWords.NoWorkloadMatch, LearningWords.Variants, LearningWords.RecentRuns, LearningWords.NoRuns, LearningWords.Reload,
            LearningWords.Clear, LearningWords.MergeButton, LearningWords.Merge, LearningWords.Keep, LearningWords.AddToMerge, LearningWords.RemoveFromMerge, LearningWords.Kept,
            LearningWords.MovesWithGroup, LearningWords.SplitOut, LearningWords.SplitTitle, LearningWords.Split, LearningWords.Corrections, LearningWords.Name, LearningWords.MinimumRam,
            LearningWords.MinimumCpu, LearningWords.Cores, LearningWords.MinimumsNote, LearningWords.Save, LearningWords.ResetButton, LearningWords.ResetTitle, LearningWords.Reset,
        ];
        Assert.Equal(Shared().Select(Words.Platform).Order(), all.Order());
    }

    // The words the Mac keeps in its own source and not in the shared list: each fixed part of them is in the Swift file they come from, so they cannot drift from it.
    [Theory]
    [InlineData("LearningSection.swift", "MergeTitle")]
    [InlineData("LearningSection.swift", "MergeEffect")]
    [InlineData("LearningSection.swift", "SplitBody")]
    [InlineData("LearningSection.swift", "ResetBody")]
    [InlineData("LearningSection.swift", "ToMerge")]
    [InlineData("LearningSection.swift", "Back")]
    [InlineData("LearningSection.swift", "StopIgnoring")]
    [InlineData("LearningSection.swift", "PinHelp")]
    [InlineData("LearningSection.swift", "IgnoreHelp")]
    [InlineData("LearningSection.swift", "UnpinHelp")]
    [InlineData("LearningSection.swift", "MergeChoose")]
    [InlineData("LearningSection.swift", "MergeIntoItem")]
    [InlineData("LearningSection.swift", "AddItem")]
    [InlineData("LearningSection.swift", "RemoveItem")]
    [InlineData("LearningSection.swift", "ShowGroupItem")]
    [InlineData("AgentLearning.swift", "ConfirmFailed")]
    [InlineData("AgentLearning.swift", "RefreshFailed")]
    public void AMacWordIsInTheMacsSource(string file, string name)
    {
        var text = (string)typeof(LearningWords).GetField(name)!.GetValue(null)!;
        var source = File.ReadAllText(Path.Combine(Repository.Root, "native", "Learning", file));
        foreach (var part in text.Split("{}").Select(p => p.Trim()).Where(p => p.Length >= 3)) Assert.Contains(part, source, StringComparison.Ordinal);
    }

    [Fact]
    public void ThePageWordsAreTheSharedPageWords()
    {
        var page = Copy("learningPage");
        Assert.Equal(LearningWords.SearchHelp, page.GetProperty("searchHelp").GetString());
        Assert.Equal(LearningWords.SignificantHelp, page.GetProperty("significantHelp").GetString());
        Assert.Equal(LearningWords.SignificantName, page.GetProperty("significantName").GetString());
        var titles = page.GetProperty("filterTitles").EnumerateArray().Select(t => Words.Fill(page.GetProperty("filterName").GetString()!, t.GetString()!)).ToArray();
        Assert.Equal([LearningWords.ProjectFilter, LearningWords.ToolFilter, LearningWords.ConfidenceFilter], titles);
        Assert.Equal(LearningWords.ShowGroup, page.GetProperty("showGroup").GetString());
        Assert.Equal(LearningWords.Close, page.GetProperty("close").GetString());
        Assert.Equal(LearningWords.SignificantParameter, page.GetProperty("significantParameter").GetString());
        Assert.Equal(LearningWords.SignificantTagHelp, page.GetProperty("significantTagHelp").GetString());
        Assert.Equal(LearningWords.Minimums, page.GetProperty("minimums").GetString());
        Assert.Equal(LearningWords.Automatic, page.GetProperty("automatic").GetString());
        Assert.Equal(LearningWords.ParametersHelp, page.GetProperty("parametersHelp").GetString());
        Assert.Equal(LearningWords.Truncated, page.GetProperty("truncated").GetString());
        Assert.Equal(LearningWords.WorkloadUnnamed, page.GetProperty("workloadUnnamed").GetString());
        Assert.Equal(LearningWords.LoadFailed, page.GetProperty("loadFailed").GetString());
        Assert.Equal(LearningWords.GroupFailed, page.GetProperty("groupFailed").GetString());
        Assert.Equal(LearningWords.MembersChanged, page.GetProperty("membersChanged").GetString());
        Assert.Equal(LearningWords.MembersWrongPage, page.GetProperty("membersWrongPage").GetString());
    }

    // What this platform adds, and nothing else: pinned here and kept out of the shared record (spec section 1).
    [Fact]
    public void WhatThisPlatformAddsIsPinned()
    {
        Assert.Equal(["Learned workload groups", "Loading learned workloads…", "Dismiss", "Use Refresh to read the learned workloads again.", "Learned workload group", "The group below is as it was before; it was not refreshed.",
            "A change is being made. Open the group again when it has finished.",
            "Add the group to keep to the selection first: use its add button or Ctrl+click it.", "Add groups to the selection, or Ctrl+click them, to merge them.",
            "Agent Queue is still reading. Confirm again when it has finished.", "A recorded status cannot change what is learned."],
            [LearningWords.ListName, LearningWords.Loading, LearningWords.Dismiss, LearningWords.TryAgain, LearningWords.DetailName, LearningWords.NotRefreshed, LearningWords.OpenWhenDone,
                LearningWords.MergeNeedsTarget, LearningWords.MergeHint, LearningWords.Busy, LearningWords.Recorded]);
    }

    [Fact]
    public void EveryParameterIsWordedAsTheMacWordsIt()
    {
        var cases = Copy("learningFindings").EnumerateArray().ToArray();
        Assert.NotEmpty(cases);
        foreach (var item in cases)
        {
            var finding = StrictJson.Parse<LearningSignificance>(item.GetProperty("significance").GetRawText(), "finding");
            Assert.Equal(item.GetProperty("word").GetString(), LearningWords.FindingWord(finding));
            Assert.Equal(item.GetProperty("text").GetString(), LearningWords.Finding(finding, English));
        }
    }

    [Fact]
    public void EveryEstimateRestsOnWhatTheMacSays()
    {
        foreach (var item in Copy("estimates").EnumerateArray())
        {
            var confidence = StrictJson.Parse<LearningProfileWord>($$"""{"confidence": "{{item.GetProperty("confidence").GetString()}}"}""", "confidence").Confidence;
            int? samples = item.TryGetProperty("familySamples", out var count) ? count.GetInt32() : null;
            // The shared record is the Mac's, which says "this Mac"; this platform says "this computer".
            Assert.Equal(Words.Platform(item.GetProperty("text").GetString()!), LearningWords.EstimateBasis(confidence, samples, English));
        }
    }

    private sealed class LearningProfileWord
    {
        public required LearningConfidence Confidence { get; init; }
    }

    [Fact]
    public void TheNumbersAreTheMacsNumbers()
    {
        Assert.Equal("1 run", LearningWords.Plural(1, "run", English));
        Assert.Equal("1,234 runs", LearningWords.Plural(1234, "run", English));
        Assert.Equal("0 runs", LearningWords.Plural(0, "run", English));
        Assert.Equal("1.234 runs", LearningWords.Plural(1234, "run", Dutch));
        Assert.Equal(["300 bytes", "512 MiB", "1.5 MiB", "1 GiB", "4 GiB"], new[] { 300L, 536_870_912, 1_572_864, 1_073_741_824, 4_294_967_296 }.Select(b => LearningWords.MemoryFloor(b, English)));
        Assert.Equal("1,5 MiB", LearningWords.MemoryFloor(1_572_864, Dutch));
        Assert.Equal(["2.0 CPU cores", "1.0 CPU core", "3.5 CPU cores", "0.5 CPU cores", "1024.0 CPU cores"], new[] { 2.0, 1.0, 3.5, 0.5, 1024 }.Select(LearningWords.CpuFloor));
        // The clock puts a narrow no-break space before PM in newer ICU data and a plain one in older: the words are the same.
        Assert.Equal("Dec 20, 2026 at 3:04 PM", Words.DayAndTime(DateTimeOffset.Parse("2026-12-20T15:04:05Z", CultureInfo.InvariantCulture), English, TimeZoneInfo.Utc).Replace('\u202f', ' '));
        Assert.Equal("20 Dec 2026", Words.Day(DateTimeOffset.Parse("2026-12-20T15:04:05Z", CultureInfo.InvariantCulture), Dutch, TimeZoneInfo.Utc));
    }

    [Fact]
    public void ARatioIsWrittenToOneDecimalWithTiesToEven()
    {
        static string Said(double ratio, CultureInfo culture) => System.Text.RegularExpressions.Regex.Match(LearningWords.Finding(new LearningSignificance
        {
            Differences = [new LearningDifference { Median = 1, Metric = LearningMetric.Memory, OtherMedian = 1, OtherRuns = 8, Ratio = ratio, Runs = 8 }],
            Feature = "flag:-race", OneWorkload = false, Pinned = null, Significant = true,
        }, culture), @"use (\S+) ").Groups[1].Value;
        Assert.Equal(["1.2×", "1.2×", "2.5×", "2×"], Ratios.Select(ratio => Said(ratio, English)));
        Assert.Equal("1,5×", Said(1.5, Dutch));
    }

    [Fact]
    public void AGroupsLineAndNameAreWordedFromGosNumbers()
    {
        var catalog = LearningReader.Catalog(Repository.Fixture("learning-catalog.json"));
        var tests = catalog.Profiles[0];
        Assert.Equal("4 runs · 2 incomplete · peak 1 GiB · 1 CPU core · last run Sep 21, 2026", LearningWords.GroupLine(tests, English, TimeZoneInfo.Utc));
        // A group that has not run says nothing of a last run.
        Assert.Equal("0 runs · 0 incomplete · peak 0 GiB · 0 CPU cores", LearningWords.GroupLine(catalog.Profiles[1], English, TimeZoneInfo.Utc));
        Assert.Equal(["go", "tests"], LearningWords.Tags(tests).Skip(1).Select(t => t.ToLowerInvariant()));
        Assert.Equal("Edited tests, Unknown confidence, big, Go, tests, 4 runs · 2 incomplete · peak 1 GiB · 1 CPU core · last run Sep 21, 2026", LearningWords.RowName(tests, English, TimeZoneInfo.Utc));
        Assert.Equal("1–7 of 7", LearningWords.PageLabel(catalog, English));
        Assert.Equal("No learned workloads", LearningWords.PageLabel(LearningReader.Catalog(Repository.Fixture("learning-empty-catalog.json")), English));
        Assert.Equal("Your minimums: RAM 4 GiB · CPU 3.5 CPU cores", LearningWords.MinimumsLine(tests, English));
        Assert.Equal("Your minimums: RAM automatic · CPU automatic", LearningWords.MinimumsLine(catalog.Profiles[1], English));
        Assert.Equal(["Go", "JavaScript", "GNU make", "Xcode"], Tools.Select(LearningWords.ToolName));
    }

    [Fact]
    public void AGroupsDetailIsWordedFromGosNumbers()
    {
        var detail = LearningReader.Detail(Repository.Fixture("learning-confident.json"));
        Assert.Equal("4 GiB · 3.5 CPU cores · about 15s", LearningWords.EstimateLine(detail.Prediction!, English));
        var member = detail.Members[0];
        Assert.Equal(member.Label, LearningWords.MemberLabel(detail, member.Family));
        Assert.Equal("Workload abcdefabcdef", LearningWords.MemberLabel(detail, "abcdefabcdef0123"));
        Assert.Contains(" · peak ", LearningWords.MemberLine(member, English), StringComparison.Ordinal);
        var run = detail.Runs[0];
        Assert.Contains(LearningWords.Succeeded, LearningWords.RunLines(detail, run, English, TimeZoneInfo.Utc).First, StringComparison.Ordinal);
        Assert.Contains(" successful · ", LearningWords.VariantLine(detail, detail.Variants[0], English), StringComparison.Ordinal);
        Assert.Equal("2 workloads", LearningWords.WorkloadsCount(detail, English));
    }

    [Fact]
    public void ASearchIsReadTheWayGoReadsIt()
    {
        // Go normalises to NFC and echoes that, so the page asks for it.
        Assert.Equal("caf\u00e9", LearningWords.SearchText("  cafe\u0301 "));
        var rules = LearningReader.Catalog(Repository.Fixture("learning-catalog.json")).Rules;
        Assert.True(LearningWords.SearchIsValid(new string('a', rules.MaxSearchLength), rules));
        Assert.False(LearningWords.SearchIsValid(new string('a', rules.MaxSearchLength + 1), rules));
        Assert.False(LearningWords.SearchIsValid("a\tb", rules));
        Assert.False(LearningWords.SearchIsValid("a\nb", rules));
        // Go counts runes, not what a person sees as one character: a family of joined emoji is several.
        Assert.True(LearningWords.SearchIsValid(string.Concat(Enumerable.Repeat("\ud83d\ude00", rules.MaxSearchLength)), rules));
        Assert.False(LearningWords.SearchIsValid(string.Concat(Enumerable.Repeat("\ud83d\udc68\u200d\ud83d\udc69\u200d\ud83d\udc67", 30)), rules));
        // A lone surrogate cannot be normalised and is not valid text: it is refused and never crashes.
        Assert.Equal("a\ud83d", LearningWords.SearchText(" a\ud83d "));
        Assert.False(LearningWords.SearchIsValid("a\ud83d", rules));
    }
}
