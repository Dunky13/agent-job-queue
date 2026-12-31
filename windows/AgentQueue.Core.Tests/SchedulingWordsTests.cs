using System.Globalization;
using System.Text.Json;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>
/// The Scheduling page's words, commands and contract against the shared record (<c>native/tests/fixtures/ui-copy.json</c>, <c>schedulingPage</c>) and
/// the headroom Go writes (<c>learning-settings.json</c>, pinned by <c>TestLearningContractGolden</c>).
/// </summary>
public class SchedulingWordsTests
{
    private static JsonElement Page()
    {
        using var copy = JsonDocument.Parse(Repository.Fixture("ui-copy.json"));
        return copy.RootElement.GetProperty("schedulingPage").Clone();
    }

    private static string[] Strings(JsonElement page, string key) => page.GetProperty(key).EnumerateArray().Select(item => item.GetString()!).ToArray();

    private static void Same(IEnumerable<string> expected, IEnumerable<string> actual) => Assert.Equal(expected, actual);

    [Fact]
    public void TheSchedulingCopyIsTheSharedCopy()
    {
        var page = Page();
        Same(Strings(page, "parallel"), [SchedulingWords.Parallel.Title, SchedulingWords.Parallel.Subtitle, SchedulingWords.Parallel.Row, SchedulingWords.Parallel.Caption]);
        Same(Strings(page, "mode"), [SchedulingWords.Mode.Title, SchedulingWords.Mode.Subtitle, SchedulingWords.Mode.Row, SchedulingWords.Mode.Caption]);
        Same(Strings(page, "headroom"), [SchedulingWords.Headroom.Title, SchedulingWords.Headroom.Subtitle, SchedulingWords.Headroom.Memory, SchedulingWords.Headroom.Cpu]);
        Same(Strings(page, "readFailed"), [SchedulingWords.ReadFailed, SchedulingWords.AdviceReadFailed]);
        Same(Strings(page, "pickers"), [SchedulingWords.PickerLimit, SchedulingWords.PickerMode, SchedulingWords.PickerLimitName, SchedulingWords.PickerLimitHelp, SchedulingWords.PickerModeHelp, SchedulingWords.PickerHint]);
        foreach (var (have, key) in new[]
        {
            (SchedulingWords.HeadroomCaption, "headroomCaption"), (SchedulingWords.Reading, "reading"), (SchedulingWords.Unreadable, "unreadable"),
            (SchedulingWords.HeadroomName, "headroomName"), (SchedulingWords.SaveFailed, "saveFailed"),
            (SchedulingWords.LimitRange, "limitRange"),
        })
            Assert.Equal(have, page.GetProperty(key).GetString());
    }

    [Fact]
    public void TheHeadroomCaptionEndsWithGosRangeSentenceAndTheMacBecomesTheComputer()
    {
        var settings = ResourceSettings.Parse(Repository.Fixture("learning-settings.json"));
        Assert.Equal("Extra jobs start only while this much stays free. It never holds back the jobs the limit allows. From 5 to 50 percent.", SchedulingWords.HeadroomCaptionText(settings.Range));
        // Before the headroom is read there is no range sentence, and no trailing space.
        Assert.Equal("Extra jobs start only while this much stays free. It never holds back the jobs the limit allows.", SchedulingWords.HeadroomCaptionText(null));
        Assert.Equal("That many jobs may always run, whatever the computer has free. Lowering it lets active jobs finish.", Words.Platform(SchedulingWords.Parallel.Caption));
    }

    [Fact]
    public void ThePickersSpellTheRangeAndTheNamesAsTheMacDoes()
    {
        var choices = new List<Choice<int>> { new() { Enabled = false, Label = "1", Value = 1 }, new() { Enabled = true, Label = "8", Value = 8 } };
        Assert.Equal("How many jobs run at a time, 1 to 8. Lowering the limit lets active jobs finish.", SchedulingWords.LimitHelp(choices));
        Assert.Equal("How many jobs run at a time. Lowering the limit lets active jobs finish.", SchedulingWords.LimitHelp([]));
        Assert.Equal("Memory headroom", SchedulingWords.NameOf("Memory"));
        // A spin button is named with its field, so the two boxes' buttons are not four "Increase" and "Decrease".
        Assert.Equal("Increase Memory headroom", SchedulingWords.IncreaseOf("Memory"));
        Assert.Equal("Decrease CPU headroom", SchedulingWords.DecreaseOf("CPU"));
    }

    private static Advice Recorded() => StrictJson.Parse<Advice>(Repository.Fixture("learning-advice.json"), "advice");

    [Fact]
    public void TheHintShowsOnlyWhileTheAdviceIsAboutTheLimitTheQueueHas()
    {
        var advice = Recorded();
        Assert.Equal(2, advice.Limit);
        Assert.Same(advice, SchedulingWords.HintFor(advice, 2));
        Assert.Null(SchedulingWords.HintFor(advice, 1));
        Assert.Null(SchedulingWords.HintFor(advice, null));
        Assert.Null(SchedulingWords.HintFor(null, 2));
        Assert.Null(SchedulingWords.HintFor(new Advice
        {
            Action = AdviceAction.Keep, Hint = "", Limit = 2, OtherAppsPressure = false, Reason = "", Tone = Tone.Neutral, Word = "Keep", Signals = advice.Signals,
        }, 2));
        Assert.Equal("Advice: lower to 1. " + advice.Reason, Words.Fill(SchedulingWords.PickerHint, advice.Hint, advice.Reason));
    }

    [Fact]
    public void GosHeadroomIsReadStrictly()
    {
        var settings = ResourceSettings.Parse(Repository.Fixture("learning-settings.json"));
        Assert.Equal((10, 10), (settings.HeadroomMemory, settings.HeadroomCpu));
        Assert.Equal((5, 50, "From 5 to 50 percent."), (settings.Range.Min, settings.Range.Max, settings.Range.Text));
        Assert.Equal("Memory headroom is a whole percent from 5 to 50.", SchedulingWords.Refusal(settings.Range, HeadroomKey.Memory));
        Assert.Equal("CPU headroom is a whole percent from 5 to 50.", SchedulingWords.Refusal(settings.Range, HeadroomKey.Cpu));

        var raw = Repository.Fixture("learning-settings.json");
        Assert.Throws<ContractException>(() => ResourceSettings.Parse(raw.Replace("\"headroom.cpu\": 10,", "\"headroom.cpu\": 10, \"headroom.disk\": 3,", StringComparison.Ordinal)));
        Assert.Throws<ContractException>(() => ResourceSettings.Parse(raw.Replace("\"headroom.cpu\": 10,", "", StringComparison.Ordinal)));
        Assert.Throws<ContractException>(() => ResourceSettings.Parse(raw.Replace("\"headroom.cpu\": 10", "\"headroom.cpu\": \"10\"", StringComparison.Ordinal)));
        // A range that runs backwards is not understood, as on the Mac.
        Assert.Throws<ContractException>(() => ResourceSettings.Parse(raw.Replace("\"max\": 50", "\"max\": 4", StringComparison.Ordinal)));
        Assert.Throws<ContractException>(() => ResourceSettings.Parse("{}"));
    }

    // What the recorded runs answer a saved headroom with is Go's own sentence (written by TestLearningContractGolden from policy.HeadroomSaved), not a copy.
    [Fact]
    public void TheRecordedSavedAnswersAreGosOwnSentences()
    {
        Assert.Equal("Memory headroom saved. The next admission decision uses it.", StrictJson.Parse<ActionResult>(Repository.Fixture("learning-settings-saved-memory.json"), "answer").Message);
        Assert.Equal("CPU headroom saved. The next admission decision uses it.", StrictJson.Parse<ActionResult>(Repository.Fixture("learning-settings-saved-cpu.json"), "answer").Message);
    }

    [Fact]
    public void AModeIsMatchedByItsWireValue()
    {
        Assert.Equal("fixed", SchedulingMode.Fixed.Wire());
        Assert.Equal("adaptive", SchedulingMode.Adaptive.Wire());
    }

    [Fact]
    public void TheCommandsAreTheMacs()
    {
        Assert.Equal(["settings", "get"], QueueCommand.SettingsGet.Arguments);
        Assert.Equal(TimeSpan.FromSeconds(8), QueueCommand.SettingsGet.Timeout);
        Assert.Equal(["settings", "set", "headroom.memory", "25", "--json"], QueueCommand.Headroom(HeadroomKey.Memory, 25).Arguments);
        Assert.Equal(["settings", "set", "headroom.cpu", "5", "--json"], QueueCommand.Headroom(HeadroomKey.Cpu, 5).Arguments);
        Assert.Equal(["limit", "3", "--json"], QueueCommand.Limit(3).Arguments);
        Assert.Equal(["scheduling", "adaptive", "--json"], QueueCommand.Scheduling("adaptive").Arguments);
        // A number is written the same way in every culture.
        var previous = CultureInfo.CurrentCulture;
        try
        {
            CultureInfo.CurrentCulture = CultureInfo.GetCultureInfo("ar-SA");
            Assert.Equal(["settings", "set", "headroom.memory", "25", "--json"], QueueCommand.Headroom(HeadroomKey.Memory, 25).Arguments);
        }
        finally
        {
            CultureInfo.CurrentCulture = previous;
        }
    }
}
