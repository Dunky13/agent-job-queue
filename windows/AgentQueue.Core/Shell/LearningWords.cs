using System.Globalization;
using System.Text;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>
/// The Learning page's words and the numbers in them, in the Mac's words (<c>native/Learning</c>, the shared <c>learning</c> and <c>learningPage</c> lists in
/// <c>ui-copy.json</c>) with the platform's words where they name the computer (<see cref="Words.Platform"/>). Go decides everything it can (ADR 0014): the confidence
/// word and its tone, the estimate, the limits and the refusals come from Go. What Go does not word, the Mac words from Go's numbers, and so does this: a parameter's
/// sentence, an estimate's basis, a floor. Those are pinned by the shared cases in <c>ui-copy.json</c>.
/// </summary>
public static class LearningWords
{
    // ---- The list ----
    public const string Search = "Search groups, workloads and projects", SearchHelp = "Press Return to search.";
    public const string Significant = "Significant", SignificantHelp = "Only groups where a parameter, such as a flag or a scope, changes the cost", SignificantName = "Only groups with significant parameters";
    public const string AnyProject = "Any project", AnyTool = "Any tool", AnyConfidence = "Any confidence";
    public const string ProjectFilter = "Project filter", ToolFilter = "Tool filter", ConfidenceFilter = "Confidence filter";
    public const string NoMatchTitle = "No matching groups", NoMatch = "Clear a filter or the search to see more groups.";
    public const string NothingTitle = "Nothing learned yet", Nothing = "Learning fills as jobs run through the queue with resource monitoring on.";
    public const string NoWorkloads = "No learned workloads", PreviousPage = "Previous page", NextPage = "Next page";
    public const string ShowGroup = "Show this group", Close = "Close", LoadingGroup = "Loading group…";
    public const string SignificantTagHelp = "This parameter changes the cost, so jobs with and without it are estimated apart";
    public const string GroupUnavailableTitle = "Group unavailable", GroupUnavailable = "Reload the group to try again.";

    /// <summary>"Significant parameter {}": a significant parameter's tag is read as this.</summary>
    public const string SignificantParameter = "Significant parameter {}";

    // ---- The group ----
    public static readonly string Estimate = Words.Platform("Estimate on this Mac");
    public static readonly string NoEstimate = Words.Platform("No estimate until this Mac is identified. Nothing is invented meanwhile.");
    public const string Minimums = "Your minimums: RAM {} · CPU {}", Automatic = "automatic";
    public const string Runs = "Runs", Successful = "Successful", Incomplete = "Incomplete or failed", PeakMemory = "Peak memory", PeakCpu = "Peak CPU", LastRun = "Last run";
    public const string Parameters = "Parameters", NoParameters = "None yet. One counts once 8 runs with it and 8 without differ by half again or more.";
    public const string ParametersHelp = "A significant parameter, such as a flag or a test scope, changes the cost, so jobs with and without it are estimated separately. Pin one to keep it separate before the runs show it; ignore one to keep a single estimate.";
    public const string Pinned = "Pinned as significant", Ignored = "Ignored", IsSignificant = "Significant", NotSignificant = "Not significant";
    public const string Workloads = "Workloads", FindWorkload = "Find a workload in this group", PreviousWorkloads = "Previous workloads", NextWorkloads = "Next workloads";
    public const string NoWorkloadMatch = "No workload matches this search.", Variants = "Variants", RecentRuns = "Recent runs", NoRuns = "No retained runs.";
    public const string Succeeded = "Succeeded", Reload = "Reload Group", ReloadHelp = "Discard unsaved edits and read the group again";
    public const string Truncated = "Showing a bounded selection of retained {}.", WorkloadUnnamed = "Workload {}";

    // ---- What a failed read says before Go's own words, and what Go's answers for another group or page say ----
    public const string LoadFailed = "Could not load learned workloads. {}", GroupFailed = "Could not load this workload. {}";
    public const string MembersChanged = "This group changed. Reload it to review the latest members; your draft is preserved.";
    public const string MembersWrongPage = "The backend did not return the requested member page. Update the app and reload the group.";

    // ---- The changes: the selection, the questions and what a refused or failed change says (the Mac's words, but for the ones marked Windows) ----
    public const string Clear = "Clear", MergeButton = "Merge…", Merge = "Merge", Keep = "Keep", AddToMerge = "Add to merge selection", RemoveFromMerge = "Remove from merge selection";
    public const string Kept = " (kept)", MovesWithGroup = " (moves with its group)", ToMerge = "To merge: ", Group = "Group", Workload = "Workload";
    public const string SplitOut = "Split into its own group", SplitTitle = "Split this workload out?", Split = "Split", ResetButton = "Reset Measurements…", ResetTitle = "Reset measured runs?", Reset = "Reset", Cancel = "Cancel";
    public const string Corrections = "Corrections", Name = "Name", MinimumRam = "Minimum RAM", MinimumCpu = "Minimum CPU", Cores = "cores", AutomaticField = "Automatic", GroupNameField = "Group name", Save = "Save Corrections";
    public const string MinimumsNote = "Minimums only raise the learned reservation. Leave a field blank for automatic.";
    public const string MergeTitle = "Merge {}?", MergeEffect = "Everything else selected moves into ‘{}’ with its history, keeping that name and the highest minimums. Future runs share one estimate. Active jobs continue.";
    public const string SplitBody = "Move ‘{}’ to its own group with all of its variants and runs. It stays out of automatic grouping, and active jobs continue.";
    public const string ResetBody = "Remove this group's measured runs and return it to cautious first-run estimates. Its name, grouping and minimums stay, and active jobs continue.";
    public const string Back = "Back to {}", PinWord = "Pin", Ignore = "Ignore", Unpin = "Unpin", StopIgnoring = "Stop Ignoring";
    public const string PinHelp = "Always estimate jobs with this parameter separately", IgnoreHelp = "Never estimate jobs with this parameter separately", UnpinHelp = "Let the measured runs decide again";
    public const string ShowGroupItem = "Show Group", AddItem = "Add to Merge Selection", RemoveItem = "Remove from Merge Selection", MergeIntoItem = "Merge Selection into This Group…", SplitItem = "Split into Its Own Group…";
    public const string RamUnit = "RAM unit", MergeChoose = "Choose the group to keep and merge the rest of the selection into it";
    public const string ConfirmFailed = "Could not confirm the correction. {} Reload to check whether it was applied before retrying. Your edits are preserved.";
    public const string RefreshFailed = "The correction was saved, but the list could not refresh. {}";

    // ---- Windows only: names and sentences the Mac does not have (pinned by the words test, kept out of ui-copy.json) ----
    public const string ListName = "Learned workload groups", Loading = "Loading learned workloads…", TryAgain = "Use Refresh to read the learned workloads again.";

    /// <summary>Windows: the Mac's sentence with Ctrl+click for its Command-click.</summary>
    public const string MergeNeedsTarget = "Add the group to keep to the selection first: use its add button or Ctrl+click it.";

    /// <summary>Windows: the line under the list that says how a merge starts (the Mac's also names dragging, which is not ported).</summary>
    public const string MergeHint = "Add groups to the selection, or Ctrl+click them, to merge them.";

    /// <summary>Windows: what a confirmed question says when the page cannot act on it yet; it never closes without saying why.</summary>
    public const string Busy = "Agent Queue is still reading. Confirm again when it has finished.";

    /// <summary>Windows: what a recorded queue says to a change.</summary>
    public const string Recorded = "A recorded status cannot change what is learned.";

    /// <summary>What is shown instead of a group while a change is being made and a group is asked for (a click, a job's link): it is not opened, and says so.</summary>
    public const string OpenWhenDone = "A change is being made. Open the group again when it has finished.";

    /// <summary>Windows: what a failed Reload Group says under Go's sentence, because the group on screen is the one that was not read again.</summary>
    public const string NotRefreshed = "The group below is as it was before; it was not refreshed.";
    public const string DetailName = "Learned workload group";
    public const string Dismiss = "Dismiss";

    /// <summary>What Go's tools and operations are called in a tag: "Go", "JavaScript", "GNU make" (the Mac's <c>learningToolName</c>).</summary>
    public static string ToolName(string tool) => tool switch
    {
        "javascript" => "JavaScript",
        "gmake" => "GNU make",
        _ => Capitalized(tool),
    };

    /// <summary>The first letter in capitals, as the Mac's <c>capitalized</c> on a single word.</summary>
    public static string Capitalized(string word) => word.Length == 0 ? word : char.ToUpperInvariant(word[0]) + word[1..];

    /// <summary>"1 run", "3 runs" (the Mac's <c>learningPlural</c>), with the culture's thousands separator.</summary>
    public static string Plural(long count, string word, CultureInfo culture) => $"{count.ToString("N0", culture)} {word}{(count == 1 ? "" : "s")}";

    public static string Confidence(LearningConfidence confidence) => Capitalized(confidence.Wire());

    /// <summary>The tags under a group's name: its project, tool and operation, each when it has one.</summary>
    public static IReadOnlyList<string> Tags(LearningProfile profile) =>
        new[] { profile.Project, ToolName(profile.Tool), profile.Operation }.Where(tag => tag.Length > 0).ToList();

    /// <summary>"4 runs · 2 incomplete · peak 1 GiB · 1 CPU core · last run Dec 20, 2026": a group's line under its name.</summary>
    public static string GroupLine(LearningProfile profile, CultureInfo culture, TimeZoneInfo zone)
    {
        var line = $"{Plural(profile.SuccessCount, "run", culture)} · {profile.IncompleteCount.ToString(CultureInfo.InvariantCulture)} incomplete · peak {Words.Gibibytes(profile.PeakMemoryBytes, culture)} · {Words.Cores(profile.PeakCpuCores, culture)}";
        return profile.LastRunAt is { } last ? $"{line} · last run {Words.Day(Moment(last), culture, zone)}" : line;
    }

    /// <summary>The moment a Unix time in seconds is.</summary>
    public static DateTimeOffset Moment(double seconds) => DateTimeOffset.FromUnixTimeMilliseconds((long)Math.Round(seconds * 1000, MidpointRounding.AwayFromZero));

    /// <summary>"1–50 of 120", or "No learned workloads" (the Mac's <c>pageLabel</c>).</summary>
    public static string PageLabel(LearningCatalog catalog, CultureInfo culture) =>
        catalog.Total <= 0 || catalog.Profiles.Count == 0
            ? NoWorkloads
            : $"{(catalog.Offset + 1).ToString(culture)}–{(catalog.Offset + catalog.Profiles.Count).ToString(culture)} of {catalog.Total.ToString(culture)}";

    /// <summary>
    /// What a group's accessible name says: its name, Go's confidence word, its tags, its significant parameters and its line, joined with ", " (the same way the
    /// Queue's row is, spec section 1).
    /// </summary>
    public static string RowName(LearningProfile profile, CultureInfo culture, TimeZoneInfo zone) =>
        string.Join(", ", new[] { profile.Label, profile.ConfidenceText }
            .Concat(Tags(profile))
            .Concat(profile.SignificantFeatures.Select(f => Words.Fill(SignificantParameter, f)))
            .Append(GroupLine(profile, culture, zone))
            .Where(part => part.Length > 0));

    /// <summary>
    /// What a group's estimate rests on (the Mac's <c>learningEstimateBasis</c>): its confidence, and the successful runs of the last 30 days on this computer when Go
    /// counted them.
    /// </summary>
    public static string EstimateBasis(LearningConfidence confidence, int? familySamples, CultureInfo culture)
    {
        var runs = familySamples is { } samples ? $", from {Plural(samples, "successful run", culture)} on this Mac in the last 30 days" : "";
        return Words.Platform($"{Confidence(confidence)} confidence{runs}. A workload new to the group borrows this estimate.");
    }

    /// <summary>"4 GiB · 3.5 CPU cores · about 1m 40s": the estimate's line.</summary>
    public static string EstimateLine(LearningPrediction prediction, CultureInfo culture)
    {
        var line = $"{Words.Gibibytes(prediction.MemoryBytes, culture)} · {Words.Cores(prediction.CpuCores, culture)}";
        return prediction.DurationSeconds is { } seconds ? $"{line} · about {Words.Duration(seconds)}" : line;
    }

    /// <summary>One phrase for a parameter's state (the Mac's <c>learningFindingWord</c>).</summary>
    public static string FindingWord(LearningSignificance finding) => finding.Pinned switch
    {
        LearningPin.Significant => Pinned,
        LearningPin.Ignored => Ignored,
        _ => finding.Significant ? IsSignificant : NotSignificant,
    };

    /// <summary>A factor with at most one decimal, ties to even as the Mac's number style writes it: "8", "1.5".</summary>
    private static string Factor(double value, CultureInfo culture) => Math.Round(value, 1, MidpointRounding.ToEven).ToString("#,##0.#", culture);

    /// <summary>One sentence on what a parameter does to the cost (the Mac's <c>learningFinding</c>).</summary>
    public static string Finding(LearningSignificance finding, CultureInfo culture)
    {
        string sentence;
        if (finding.Differences.FirstOrDefault() is { Ratio: > 0 } difference)
        {
            var metric = difference.Metric switch { LearningMetric.Memory => "memory", LearningMetric.Cpu => "CPU", _ => "time" };
            var (amount, direction) = difference.Ratio >= 1 ? (difference.Ratio, "more") : (1 / difference.Ratio, "less");
            sentence = $"Runs with it use {Factor(amount, culture)}× {direction} {metric} than runs without it ({difference.Runs.ToString(CultureInfo.InvariantCulture)} against {difference.OtherRuns.ToString(CultureInfo.InvariantCulture)} runs).";
        }
        else
        {
            sentence = finding.Significant ? "Kept apart by your pin." : "Not enough difference measured to keep it apart.";
        }
        switch (finding.Pinned)
        {
            case LearningPin.Ignored: sentence += " Ignored by you, so estimates borrow across it."; break;
            case LearningPin.Significant when finding.Differences.Count > 0: sentence += " Pinned by you."; break;
        }
        return finding.OneWorkload ? sentence + " Only one workload has it." : sentence;
    }

    /// <summary>A memory minimum: "512 MiB", "4 GiB", "300 bytes" (the Mac's <c>learningMemoryFloor</c>).</summary>
    public static string MemoryFloor(long bytes, CultureInfo culture)
    {
        const long mebibyte = 1_048_576, gibibyte = 1_073_741_824;
        if (bytes < mebibyte) return $"{bytes.ToString("N0", culture)} bytes";
        if (bytes < gibibyte) return $"{Math.Round((double)bytes / mebibyte, 2, MidpointRounding.AwayFromZero).ToString("#,##0.##", culture)} MiB";
        return Words.Gibibytes(bytes, culture);
    }

    /// <summary>A CPU minimum: "2.0 CPU cores", "1.0 CPU core" (the Mac's <c>learningCPUFloor</c>, which spells a double as Swift does: always a point, never grouped).</summary>
    public static string CpuFloor(double value)
    {
        var text = value.ToString("R", CultureInfo.InvariantCulture);
        if (!text.Contains('.') && !text.Contains('E', StringComparison.Ordinal)) text += ".0";
        return $"{text} CPU {(value == 1 ? "core" : "cores")}";
    }

    /// <summary>The minimums line under the estimate.</summary>
    public static string MinimumsLine(LearningProfile profile, CultureInfo culture) =>
        Words.Fill(Minimums, profile.MemoryFloorBytes is { } memory ? MemoryFloor(memory, culture) : Automatic, profile.CpuFloorCores is { } cpu ? CpuFloor(cpu) : Automatic);

    /// <summary>The name of a workload a run or a variant belongs to: its label, or "Workload" and the start of its identity.</summary>
    public static string MemberLabel(LearningDetail detail, string family) =>
        detail.Members.FirstOrDefault(m => m.Family == family)?.Label ?? Words.Fill(WorkloadUnnamed, family.Length > 12 ? family[..12] : family);

    /// <summary>"Go tests · 2 successful · 1 incomplete · 1 GiB · 1 CPU core": a variant's line.</summary>
    public static string VariantLine(LearningDetail detail, LearningVariant variant, CultureInfo culture) =>
        $"{MemberLabel(detail, variant.Family)} · {variant.SuccessCount.ToString(CultureInfo.InvariantCulture)} successful · {variant.IncompleteCount.ToString(CultureInfo.InvariantCulture)} incomplete · {Words.Gibibytes(variant.PeakMemoryBytes, culture)} · {Words.Cores(variant.PeakCpuCores, culture)}";

    /// <summary>A recent run's two lines.</summary>
    public static (string First, string Second) RunLines(LearningDetail detail, LearningRun run, CultureInfo culture, TimeZoneInfo zone) =>
        ($"{MemberLabel(detail, run.Family)} · {Words.DayAndTime(Moment(run.SampledAt), culture, zone)} · {(run.Success ? Succeeded : Incomplete)}",
            $"{Words.Gibibytes(run.MemoryBytes, culture)} · {Words.Cores(run.CpuCores, culture)} · {Words.Duration(run.DurationSeconds)}");

    /// <summary>A workload's measurement line in the group's list of workloads.</summary>
    public static string MemberLine(LearningMember member, CultureInfo culture) =>
        $"{Plural(member.Measurements.SuccessCount, "run", culture)} · peak {Words.Gibibytes(member.Measurements.PeakMemoryBytes, culture)} · {Words.Cores(member.Measurements.PeakCpuCores, culture)}";

    /// <summary>A workload's second line: its project and executable, each when it has one.</summary>
    public static string MemberWhere(LearningMember member) => string.Join(" · ", new[] { member.Project, member.Executable }.Where(part => part.Length > 0));

    /// <summary>"4 workloads · 2 variants": the heading's counts.</summary>
    public static string Counts(LearningProfile profile, CultureInfo culture) => $"{Plural(profile.MemberCount, "workload", culture)} · {Plural(profile.VariantCount, "variant", culture)}";

    /// <summary>"4 workloads": the Workloads heading's trailing words.</summary>
    public static string WorkloadsCount(LearningDetail detail, CultureInfo culture) => Plural(Math.Max(0, detail.MemberPage.Total), "workload", culture);

    /// <summary>A search as Go reads it: Go normalises to NFC and echoes that, so the page asks for it and compares like with like (the Mac's string comparison is canonical).</summary>
    public static string SearchText(string text)
    {
        try
        {
            return text.Trim().Normalize(NormalizationForm.FormC);
        }
        catch (ArgumentException)
        {
            // Text that is not valid Unicode (a lone surrogate a paste can leave) cannot be normalised: it is kept as it is, and Go's limit refuses it below.
            return text.Trim();
        }
    }

    /// <summary>Whether a search the person typed is one Go would take: its bound and no control characters (the Mac checks the member search this way with Go's own limit and sentence).</summary>
    public static bool SearchIsValid(string query, LearningRules rules) => WellFormed(query) && query.EnumerateRunes().Count() <= rules.MaxSearchLength && !query.Any(char.IsControl);

    // Text with a surrogate that has no partner (a paste can leave one) is not Unicode: Go would refuse it, and it cannot be normalised.
    private static bool WellFormed(string text)
    {
        for (var i = 0; i < text.Length; i++)
        {
            if (char.IsHighSurrogate(text[i]) && i + 1 < text.Length && char.IsLowSurrogate(text[i + 1])) i++;
            else if (char.IsSurrogate(text[i])) return false;
        }
        return true;
    }
}
