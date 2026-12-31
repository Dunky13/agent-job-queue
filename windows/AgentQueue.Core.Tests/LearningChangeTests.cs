using System.Globalization;
using System.Text.Json.Nodes;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using static AgentQueue.Core.Tests.LearningSessionTests;

namespace AgentQueue.Core.Tests;

/// <summary>
/// Learning's changes without a window: the numbers of the corrections fields never guessed, each change's exact body with its target and the revision the person was looking
/// at, and what the session does with a change's answer, a refusal and the reads around it, over a stand-in for Go that holds each answer until the test gives it.
/// </summary>
public sealed class LearningChangeTests
{
    private static readonly CultureInfo Dutch = CultureInfo.GetCultureInfo("nl-NL");
    private static readonly CultureInfo English = CultureInfo.GetCultureInfo("en-US");

    // ---- Numbers ----

    public static TheoryData<string, double?, NumberRefusal?> Typed() => new()
    {
        { "", null, null },
        { "   ", null, null },
        { "2", 2.0, null },
        { "1.5", 1.5, null },
        { "1,5", 1.5, null },
        { "0.125", 0.125, null },
        { "0,125", 0.125, null },
        { "1024", 1024.0, null },
        { "1.1250", 1.125, null },
        { "1,1250", 1.125, null },
        { "12.34", 12.34, null },
        { "1.024", null, NumberRefusal.Ambiguous },
        { "1,024", null, NumberRefusal.Ambiguous },
        { "12.288", null, NumberRefusal.Ambiguous },
        { "123,456", null, NumberRefusal.Ambiguous },
        { "1.125", null, NumberRefusal.Ambiguous },
        { "1234.567", 1234.567, null },
        { "1,234.567", null, NumberRefusal.Invalid },
        { "0", null, NumberRefusal.Invalid },
        { "0.0", null, NumberRefusal.Invalid },
        { "-1", null, NumberRefusal.Invalid },
        { "+1", null, NumberRefusal.Invalid },
        { "1e3", null, NumberRefusal.Invalid },
        { "1 000", null, NumberRefusal.Invalid },
        { "abc", null, NumberRefusal.Invalid },
        { ".", null, NumberRefusal.Invalid },
        { "١٢٣", null, NumberRefusal.Invalid },
        { "NaN", null, NumberRefusal.Invalid },
    };

    [Theory]
    [MemberData(nameof(Typed))]
    public void ANumberIsTakenOrRefusedAndNeverGuessed(string text, double? value, NumberRefusal? refusal) => Assert.Equal((value, refusal), LearningNumbers.Parse(text));

    [Theory]
    [InlineData(1.125, ".", "1.1250")]
    [InlineData(1.125, ",", "1,1250")]
    [InlineData(2.0, ".", "2")]
    [InlineData(3.5, ",", "3,5")]
    [InlineData(0.125, ".", "0.125")]
    [InlineData(0.125, ",", "0,125")]
    [InlineData(1024.0, ".", "1024")]
    [InlineData(12.288, ".", "12.2880")]
    [InlineData(1234.567, ".", "1234.567")]
    [InlineData(0.000000000001, ".", "0.000000000001")]
    [InlineData(0.0000000000001, ".", "0.0000000000001")]
    [InlineData(1.0000000000004, ".", "1")]
    public void WhatIsShownFollowsThePersonsDecimalSignAndIsNeverATextTheParserRefuses(double value, string sign, string shown)
    {
        Assert.Equal(shown, LearningNumbers.Text(value, sign));
        Assert.Null(LearningNumbers.Parse(shown).Refusal);
    }

    [Fact]
    public void EveryNumberShownCanBeReadBack()
    {
        // A sweep over what the memory in a unit and the cores can be: no text shown is one the parser refuses, in either decimal sign.
        var values = Enumerable.Range(1, 3000).Select(n => n / 8.0).Concat(Enumerable.Range(1, 400).Select(n => n * 1.0)).Concat([0.1, 0.2, 0.3, 1.0 / 3, 2.0 / 3, 1e-9, 7.77777, 1099.511627776]);
        foreach (var value in values)
        {
            foreach (var sign in new[] { ".", "," })
            {
                var shown = LearningNumbers.Text(value, sign);
                var (read, refusal) = LearningNumbers.Parse(shown);
                Assert.True(refusal is null, $"{value} is shown {shown}, which is refused as {refusal}");
                Assert.True(Math.Abs(read!.Value - value) <= Math.Max(1e-12, value * 1e-12), $"{value} is shown {shown}, which reads {read}");
            }
        }
    }

    [Fact]
    public void ANumberThatCouldBeAThousandSaysHowToWriteEach()
    {
        Assert.Equal("‘1,024’ could mean a thousand or a fraction. Write a thousand as 1024, and the fraction with another digit, as 1,0240.", LearningNumbers.Hint("1,024", ","));
        Assert.Equal("‘1.024’ could mean a thousand or a fraction. Write a thousand as 1024, and the fraction with another digit, as 1,0240.", LearningNumbers.Hint("1.024", ","));
        Assert.Equal("‘12.288’ could mean a thousand or a fraction. Write a thousand as 12288, and the fraction with another digit, as 12.2880.", LearningNumbers.Hint(" 12.288 ", "."));
    }

    [Fact]
    public void TheDecimalSignIsThePersonsOwn()
    {
        Assert.Equal(",", LearningNumbers.Sign(Dutch));
        Assert.Equal(".", LearningNumbers.Sign(English));
    }

    private static LearningProfile Profile(long? memory, double? cpu)
    {
        var node = JsonNode.Parse(Repository.Fixture("learning-detail.json"))!["profile"]!.AsObject();
        node["memoryFloorBytes"] = memory;
        node["cpuFloorCores"] = cpu;
        return StrictJson.Parse<LearningProfile>(node.ToJsonString(), "group");
    }

    [Fact]
    public void AUnitSwitchConvertsTheExactNumberAndATypedNumberAsItIs()
    {
        // 1.125 GiB is 1 207 959 552 bytes: untouched, the other unit is that number exactly, not the rounded text.
        var profile = Profile(1_207_959_552, null);
        Assert.Equal("1.1250", LearningNumbers.Text(1_207_959_552 / LearningNumbers.Bytes(MemoryUnit.Gib), "."));
        Assert.Equal("1152", LearningNumbers.SwitchUnit(profile, "1.1250", MemoryUnit.Gib, MemoryUnit.Mib, "."));
        Assert.Equal("1.1250", LearningNumbers.SwitchUnit(profile, "1152", MemoryUnit.Mib, MemoryUnit.Gib, "."));
        // A typed number is converted as typed; text that is no number, and an ambiguous one, are left alone.
        Assert.Equal("2048", LearningNumbers.SwitchUnit(profile, "2", MemoryUnit.Gib, MemoryUnit.Mib, "."));
        Assert.Equal("0,5", LearningNumbers.SwitchUnit(profile, "512", MemoryUnit.Mib, MemoryUnit.Gib, ","));
        Assert.Null(LearningNumbers.SwitchUnit(profile, "abc", MemoryUnit.Gib, MemoryUnit.Mib, "."));
        Assert.Null(LearningNumbers.SwitchUnit(profile, "1.024", MemoryUnit.Gib, MemoryUnit.Mib, "."));
        Assert.Null(LearningNumbers.SwitchUnit(Profile(null, null), "", MemoryUnit.Gib, MemoryUnit.Mib, "."));
    }

    // ---- Each change's exact body ----

    private static LearningDetail Detail(int revision = 3, long? memory = 4_294_967_296, double? cpu = 3.5)
    {
        var node = JsonNode.Parse(Repository.Fixture("learning-detail.json"))!.AsObject();
        node["revision"] = revision;
        node["profile"]!["memoryFloorBytes"] = memory;
        node["profile"]!["cpuFloorCores"] = cpu;
        return LearningReader.Detail(node.ToJsonString());
    }

    private static LearningDetail WithParameters(int revision = 4) => LearningReader.Detail(JsonNode.Parse(Repository.Fixture("learning-significance.json"))!.AsObject().Also(n => n["revision"] = revision).ToJsonString());

    private static string Draft(LearningDetail detail, string label, string memory, string cpu, MemoryUnit unit = MemoryUnit.Gib, string sign = ".") =>
        LearningChange.EditOf(detail, new LearningDraft(label, memory, cpu, unit), sign).Change?.Payload ?? "";

    [Fact]
    public void EachChangeIsSentWithItsTargetItsRevisionAndNothingElse()
    {
        var detail = Detail(revision: 7);
        var id = detail.Profile.Id;
        var family = detail.Members[0].Family;
        Assert.Equal(("split", id, $$"""{"revision":7,"family":"{{family}}"}"""), (LearningChange.SplitOut(detail, family)!.Operation, LearningChange.SplitOut(detail, family)!.Id, LearningChange.SplitOut(detail, family)!.Payload));
        var reset = LearningChange.ResetOf(detail);
        Assert.Equal(("reset", id, """{"revision":7,"confirm":true}"""), (reset.Operation, reset.Id, reset.Payload));

        var parameters = WithParameters();
        var pins = new[] { (LearningPin?)LearningPin.Significant, LearningPin.Ignored, null };
        Assert.Equal(
            ["""{"revision":4,"feature":"scope:all","pin":"significant"}""", """{"revision":4,"feature":"scope:all","pin":"ignored"}""", """{"revision":4,"feature":"scope:all","pin":null}"""],
            pins.Select(pin => LearningChange.PinOf(parameters, "scope:all", pin)!.Payload));
        Assert.All(pins, pin => Assert.Equal(("significance", parameters.Profile.Id), (LearningChange.PinOf(parameters, "flag:-race", pin)!.Operation, LearningChange.PinOf(parameters, "flag:-race", pin)!.Id)));
    }

    [Fact]
    public void ACorrectionThatIsNotListedOrNotSplittableIsNotSent()
    {
        var detail = Detail();
        Assert.Null(LearningChange.PinOf(detail, "flag:-race", LearningPin.Ignored));
        Assert.Null(LearningChange.SplitOut(detail, new string('f', 64)));
        var single = JsonNode.Parse(Repository.Fixture("learning-detail.json"))!.AsObject();
        single["profile"]!["memberCount"] = 1;
        Assert.Null(LearningChange.SplitOut(LearningReader.Detail(single.ToJsonString()), detail.Members[0].Family));
    }

    [Fact]
    public void AMergeKeepsOneGroupMovesTheRestAndCarriesTheRevisionOfTheSelection()
    {
        var rules = Detail().Rules;
        var (a, b, c) = (new string('a', 64), new string('b', 64), new string('c', 64));
        var selection = new LearningSelection();
        Assert.Null(selection.Toggle(LearningItem.Group(a, "A", 5), rules));
        Assert.Null(selection.Toggle(LearningItem.Group(b, "B", 5), rules));
        Assert.Null(selection.Toggle(LearningItem.Workload("w1", "W1", c, 5), rules));
        Assert.Null(selection.Toggle(LearningItem.Workload("w2", "W2", a, 5), rules));
        // The second workload sits in a selected group, so it moves with it and is neither sent nor counted on its own.
        var (change, refusal) = LearningChange.Merge(selection, a, rules);
        Assert.Null(refusal);
        Assert.Equal(("combine", a, $$"""{"revision":5,"profileIds":["{{b}}"],"families":["w1"]}"""), (change!.Operation, change.Id, change.Payload));
        Assert.True(change.MovesSelection);
        Assert.Equal("To merge: 2 groups and 1 workload", selection.Summary(English));
        Assert.Equal([a, b], selection.Targets.Select(t => t.Identity));
        Assert.True(selection.MovesWithItsGroup(selection.Items[3]));
    }

    [Fact]
    public void AMergeThatCannotBeMadeSaysWhyInGosWords()
    {
        var rules = Detail().Rules;
        var a = new string('a', 64);
        var selection = new LearningSelection();
        Assert.Equal(rules.NeedOther, LearningChange.Merge(selection, a, rules).Refusal);
        _ = selection.Toggle(LearningItem.Workload("w", "W", a, 5), rules);
        Assert.Equal(rules.NeedDestination, LearningChange.Merge(selection, a, rules).Refusal);
        Assert.Equal(rules.NeedDestination, LearningChange.Merge(selection, "nothex", rules).Refusal);
        _ = selection.Toggle(LearningItem.Group(a, "A", 5), rules);
        Assert.Equal(rules.NeedOther, LearningChange.Merge(new LearningSelection().Also(s => s.Toggle(LearningItem.Group(a, "A", 5), rules)), a, rules).Refusal);
        // From another reading of the learning: Go's sentence, and nothing is added.
        Assert.Equal(rules.SelectionStale, selection.Toggle(LearningItem.Group(new string('b', 64), "B", 6), rules));
        Assert.Equal(2, selection.Items.Count);
    }

    [Fact]
    public void TheSelectionIsBounded()
    {
        var rules = Detail().Rules;
        var selection = new LearningSelection();
        for (var i = 0; i < rules.MaxSelection; i++) Assert.Null(selection.Toggle(LearningItem.Group(i.ToString("x", CultureInfo.InvariantCulture).PadLeft(64, '0'), $"G{i}", 1), rules));
        Assert.Equal(rules.TooMany, selection.Toggle(LearningItem.Group(new string('f', 64), "one more", 1), rules));
        Assert.Equal(rules.MaxSelection, selection.Items.Count);
    }

    [Fact]
    public void ACorrectionIsTheGroupsNameAndMinimumsAsGoTakesThem()
    {
        var detail = Detail(memory: null, cpu: null);
        Assert.Equal("""{"revision":3,"label":"Go tests","memoryFloorBytes":null,"cpuFloorCores":null}""", Draft(detail, "  Go tests ", "", ""));
        Assert.Equal("""{"revision":3,"label":"x","memoryFloorBytes":2147483648,"cpuFloorCores":1.5}""", Draft(detail, "x", "2", "1.5"));
        Assert.Equal("""{"revision":3,"label":"x","memoryFloorBytes":536870912,"cpuFloorCores":0.25}""", Draft(detail, "x", "512", "0,25", MemoryUnit.Mib, ","));
        Assert.Equal("""{"revision":3,"label":"x","memoryFloorBytes":1152876596,"cpuFloorCores":null}""", Draft(detail, "x", "1.0737", "", MemoryUnit.Gib));
    }

    [Fact]
    public void AnUntouchedFieldSendsGosExactNumberBack()
    {
        // 1.125 GiB shown as 1.1250 and 1 207 959 553 bytes (not a round number of anything) are sent exactly as stored while the field is as it was shown.
        var odd = Detail(memory: 1_207_959_553, cpu: 0.1 + 0.2);
        var draft = LearningChange.DraftOf(odd, MemoryUnit.Gib, ".");
        Assert.Equal("1.125000000931", draft.Memory);
        Assert.Equal("0.3", draft.Cpu);
        Assert.Equal("""{"revision":3,"label":"Edited tests","memoryFloorBytes":1207959553,"cpuFloorCores":0.30000000000000004}""", Draft(odd, "Edited tests", draft.Memory, draft.Cpu));
        Assert.False(LearningChange.IsUnsaved(odd, draft, "."));
        // Touched, the number is the one typed.
        Assert.Equal("""{"revision":3,"label":"Edited tests","memoryFloorBytes":1207959553,"cpuFloorCores":0.31}""", Draft(odd, "Edited tests", draft.Memory, "0.31"));
        Assert.True(LearningChange.IsUnsaved(odd, draft with { Cpu = "0.31" }, "."));

        var shown = Detail(memory: 1_207_959_552, cpu: 1.125);
        var text = LearningChange.DraftOf(shown, MemoryUnit.Gib, ",");
        Assert.Equal(("1,1250", "1,1250"), (text.Memory, text.Cpu));
        Assert.Equal("""{"revision":3,"label":"Edited tests","memoryFloorBytes":1207959552,"cpuFloorCores":1.125}""", Draft(shown, "Edited tests", text.Memory, text.Cpu, sign: ","));
        Assert.False(LearningChange.IsUnsaved(shown, text, ","));
    }

    [Fact]
    public void AFieldGoWouldRefuseIsRefusedHereWithGosSentenceAndNeverSent()
    {
        var detail = Detail();
        var rules = detail.Rules;
        string? Why(string label = "Go tests", string memory = "4", string cpu = "3.5") => LearningChange.EditOf(detail, new LearningDraft(label, memory, cpu, MemoryUnit.Gib), ".").Refusal;
        Assert.Equal(rules.LabelInvalid, Why(label: "  "));
        Assert.Equal(rules.LabelInvalid, Why(label: new string('x', rules.MaxLabelLength + 1)));
        Assert.Equal(rules.LabelInvalid, Why(label: "a\tb"));
        Assert.Null(Why(label: new string('x', rules.MaxLabelLength)));
        Assert.Equal(rules.MemoryNumberInvalid, Why(memory: "abc"));
        Assert.Equal(rules.MemoryNumberInvalid, Why(memory: "0"));
        Assert.Equal(rules.CpuNumberInvalid, Why(cpu: "-2"));
        Assert.Equal(rules.MemoryInvalid, Why(memory: "99999999999"));
        Assert.Equal(rules.CpuInvalid, Why(cpu: (rules.MaxCpuCores + 1).ToString(CultureInfo.InvariantCulture)));
        Assert.Null(Why(cpu: rules.MaxCpuCores.ToString(CultureInfo.InvariantCulture)));
        // A number that could be a thousand or a fraction is refused with the hint, in either field.
        Assert.Equal(LearningNumbers.Hint("1.024", "."), Why(memory: "1.024"));
        Assert.Equal(LearningNumbers.Hint("2,048", "."), Why(cpu: "2,048"));
    }

    // ---- The session ----

    private static async Task<(LearningSession Session, Stand Stand)> Open(int group = 1, bool parameters = false)
    {
        var stand = new Stand();
        var session = new LearningSession(stand, English);
        session.SetNarrow(true);
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        var open = session.OpenAsync(Id(group));
        stand.Answer(0, parameters ? GroupWithParameters(group) : Group(group));
        await (open).Bounded();
        return (session, stand);
    }

    private static LearningDetail GroupWithParameters(int number, int revision = 4)
    {
        var node = JsonNode.Parse(Repository.Fixture("learning-significance.json"))!.AsObject();
        node["profile"]!["id"] = Id(number);
        node["revision"] = revision;
        return LearningReader.Detail(node.ToJsonString());
    }

    private static LearningDetail Answer(LearningDetail from, string message, int? revision = null, int? id = null)
    {
        var node = JsonNode.Parse(System.Text.Json.JsonSerializer.Serialize(from, StrictJson.Options))!.AsObject();
        node["message"] = message;
        node["revision"] = revision ?? from.Revision + 1;
        if (id is { } number) node["profile"]!["id"] = Id(number);
        return LearningReader.Detail(node.ToJsonString());
    }

    [Fact]
    public async Task AChangeIsSentOnceWithTheRevisionOfTheGroupThePersonWasLookingAt()
    {
        var (session, stand) = await Open(parameters: true);
        var pin = session.PinAsync("scope:all", LearningPin.Significant);
        // Everything that acts is off while it is on its way, and a second press sends nothing.
        Assert.Equal(new LearningGates(false, false, false, false, false), session.Gates);
        await (session.PinAsync("scope:all", LearningPin.Ignored)).Bounded();
        Assert.Single(stand.Changes);
        Assert.Equal("""{"revision":4,"feature":"scope:all","pin":"significant"}""", stand.Changes[0].Change.Payload);
        stand.Applied(0, Answer(session.Detail!, "Pin saved. Estimates follow it from the next job."));
        await (pin).Bounded();
        Assert.Equal(("Pin saved. Estimates follow it from the next job.", false, 5), (session.Outcome!.Text, session.Outcome.Refusal, session.Detail!.Revision));
    }

    [Fact]
    public async Task AnAppliedChangeSaysWhatGoSaidWhereThePersonIsLookingOnceAndOnlyForItsGroup()
    {
        var (session, stand) = await Open();
        var events = session.OutcomeEvent;
        var reset = session.ConfirmResetAsync(Id(1), 3);
        stand.Applied(0, Answer(session.Detail!, "Measurements reset. Naming, grouping and minimum reservations are preserved."));
        await (reset).Bounded();
        Assert.Equal(events + 1, session.OutcomeEvent);
        Assert.Equal((Id(1), "Measurements reset. Naming, grouping and minimum reservations are preserved."), (session.ShownOutcome!.Group, session.ShownOutcome.Text));
        Assert.Equal(("reset", """{"revision":3,"confirm":true}"""), (stand.Changes[0].Change.Operation, stand.Changes[0].Change.Payload));
        // The list is read again to show what the change did, and says so if it cannot.
        Assert.Equal(2, stand.Catalogs.Count);
        stand.Fail(1, "no answer");
        await (session.Idle()).Bounded();
        Assert.Equal("The correction was saved, but the list could not refresh. no answer", session.ListError);
        // The refusal of a read is not the change's, and the change's sentence is still there.
        Assert.Equal("Measurements reset. Naming, grouping and minimum reservations are preserved.", session.ShownOutcome!.Text);
        Assert.Equal(events + 1, session.OutcomeEvent);
    }

    [Fact]
    public async Task AReadNeverTakesAnOutcomeAwayButThePersonDoes()
    {
        var (session, stand) = await Open(parameters: true);
        var pin = session.PinAsync("scope:all", LearningPin.Significant);
        stand.Applied(0, Answer(session.Detail!, "Pin saved."));
        await (pin).Bounded();
        stand.Answer(1, Page(0, 3, 3));
        await (session.Idle()).Bounded();

        var refresh = session.RefreshAsync();
        stand.Answer(2, Page(0, 3, 3));
        await (refresh).Bounded();
        var members = session.MembersAsync("race", 0);
        stand.Answer(1, WithPage(session.Detail!, "race", 0));
        await (members).Bounded();
        Assert.Equal("Pin saved.", session.ShownOutcome?.Text);

        // The page opening another group is not the person choosing it: it is hidden while that group is on screen, and back with its own.
        var auto = session.OpenAsync(Id(2), automatic: true);
        stand.Answer(2, Group(2));
        await (auto).Bounded();
        Assert.Null(session.ShownOutcome);
        Assert.NotNull(session.Outcome);
        var back = session.OpenAsync(Id(1), automatic: true);
        stand.Answer(3, GroupWithParameters(1, revision: 5));
        await (back).Bounded();
        Assert.Equal("Pin saved.", session.ShownOutcome?.Text);

        // The person closing it, or choosing another group, takes it away.
        session.DismissOutcome();
        Assert.Null(session.Outcome);
        var again = session.PinAsync("scope:all", null);
        stand.Applied(1, Answer(session.Detail!, "Pin cleared."));
        await (again).Bounded();
        var person = session.OpenAsync(Id(2));
        stand.Answer(4, Group(2));
        await (person).Bounded();
        Assert.Null(session.Outcome);
    }

    [Fact]
    public async Task TheLaterChangeReplacesTheEarlierSentenceAndReloadGroupTakesItAway()
    {
        var (session, stand) = await Open(parameters: true);
        var one = session.PinAsync("scope:all", LearningPin.Significant);
        stand.Applied(0, Answer(session.Detail!, "Pin saved."));
        await (one).Bounded();
        stand.Answer(1, Page(0, 3, 3));
        await (session.Idle()).Bounded();
        var two = session.PinAsync("scope:all", null);
        stand.Applied(1, Answer(session.Detail!, "Pin cleared."));
        await (two).Bounded();
        Assert.Equal("Pin cleared.", session.Outcome!.Text);
        stand.Answer(2, Page(0, 3, 3));
        await (session.Idle()).Bounded();
        var reload = session.ReloadGroupAsync();
        // The sentence stays until the group has been read again.
        Assert.NotNull(session.Outcome);
        stand.Answer(1, GroupWithParameters(1, revision: 6));
        await (reload).Bounded();
        Assert.Null(session.Outcome);
    }

    [Fact]
    public async Task AReadThatWasAskedBeforeARefusalDoesNotTakeTheRefusalAway()
    {
        var (session, stand) = await Open(parameters: true);
        var pin = session.PinAsync("scope:all", LearningPin.Significant);
        stand.Applied(0, Answer(session.Detail!, "Pin saved."));
        await (pin).Bounded();
        stand.Answer(1, Page(0, 3, 3));
        await (session.Idle()).Bounded();
        var reload = session.ReloadGroupAsync();
        // Said while the group is read again: it is newer than the read.
        await (session.ConfirmMergeAsync(Id(1), [])).Bounded();
        Assert.Equal((LearningWords.Busy, true), (session.Outcome!.Text, session.Outcome.Refusal));
        stand.Answer(1, GroupWithParameters(1, revision: 6));
        await (reload).Bounded();
        Assert.Equal(LearningWords.Busy, session.Outcome!.Text);
        // A reload asked after it, and answered, is the person starting again.
        var again = session.ReloadGroupAsync();
        stand.Answer(2, GroupWithParameters(1, revision: 6));
        await (again).Bounded();
        Assert.Null(session.Outcome);
    }

    [Fact]
    public async Task ALaterRefusalReplacesCouldNotConfirmAsOnTheMac()
    {
        var (session, stand) = await Open(parameters: true);
        var save = session.PinAsync("scope:all", LearningPin.Significant);
        stand.Refused(0, "Learning changed since you opened it; refresh before saving");
        await (save).Bounded();
        Assert.StartsWith("Could not confirm the correction.", session.Outcome!.Text, StringComparison.Ordinal);
        stand.Answer(1, Page(0, 3, 3));
        await (session.Idle()).Bounded();
        // The person went on and was refused something else: that is what is said now, and the earlier warning is not kept beside it.
        await (session.ConfirmMergeAsync(Id(1), [])).Bounded();
        Assert.True(session.Outcome!.Refusal);
        Assert.DoesNotContain("Could not confirm", session.Outcome.Text, StringComparison.Ordinal);
    }

    [Fact]
    public async Task AChangeGoRefusesIsToldInGosWordsWithWhatToDoAndKeepsEverything()
    {
        var (session, stand) = await Open();
        session.SetDraft("My name", "2", "1.5");
        var save = session.SaveAsync();
        stand.Refused(0, "Learning changed since you opened it; refresh before saving");
        await (save).Bounded();
        Assert.Equal(("Could not confirm the correction. Learning changed since you opened it; refresh before saving Reload to check whether it was applied before retrying. Your edits are preserved.", true, Id(1)),
            (session.ShownOutcome!.Text, session.ShownOutcome.Refusal, session.ShownOutcome.Group));
        Assert.Equal(("My name", "2", "1.5"), (session.Draft.Label, session.Draft.Memory, session.Draft.Cpu));
        Assert.Equal(3, session.Detail!.Revision);
        // The change may have been made, so the list is read again, and the controls are back.
        Assert.Equal(2, stand.Catalogs.Count);
        Assert.False(session.Gates.CanChange);
        stand.Answer(1, Page(0, 3, 3));
        await (session.Idle()).Bounded();
        Assert.True(session.Gates.CanChange);
    }

    [Fact]
    public async Task AnAnswerForAnotherGroupThanTheOneAskedIsRefused()
    {
        var (session, stand) = await Open();
        var reset = session.ConfirmResetAsync(Id(1), 3);
        stand.Applied(0, Answer(session.Detail!, "done", id: 2));
        await (reset).Bounded();
        Assert.Equal(Id(1), session.Selected);
        Assert.Contains(LearningBackend.OtherWorkload, session.Outcome!.Text, StringComparison.Ordinal);
        Assert.True(session.Outcome.Refusal);
    }

    [Fact]
    public async Task ASplitAnswersWithTheNewGroupWhichTheSessionMovesToWithTheWayBack()
    {
        var (session, stand) = await Open();
        var family = session.Detail!.Members[0].Family;
        var split = session.ConfirmSplitAsync(family, Id(1), 3);
        stand.Applied(0, Answer(session.Detail!, "Workload ungrouped.", id: 9));
        await (split).Bounded();
        Assert.Equal((Id(9), (Id(1), "Group 1")), (session.Selected, session.UngroupedFrom!.Value));
        Assert.Equal(Id(9), session.ShownOutcome!.Group);
        // A split that answers with the group it started from is not a split.
        var (second, other) = await Open();
        var again = second.ConfirmSplitAsync(family, Id(1), 3);
        other.Applied(0, Answer(second.Detail!, "Workload ungrouped."));
        await (again).Bounded();
        Assert.True(second.Outcome!.Refusal);
        Assert.Null(second.UngroupedFrom);
    }

    [Fact]
    public async Task AMergeMovesTheSelectionToTheGroupKeptAndClearsTheSelection()
    {
        var (session, stand) = await Open();
        session.ToggleMerge(LearningItem.Group(Id(1), "Group 1", 5));
        session.ToggleMerge(LearningItem.Group(Id(2), "Group 2", 5));
        var reviewed = session.Merge.Items.ToList();
        var merge = session.ConfirmMergeAsync(Id(2), reviewed);
        Assert.Equal($$"""{"revision":5,"profileIds":["{{Id(1)}}"],"families":[]}""", stand.Changes[0].Change.Payload);
        stand.Applied(0, Answer(Group(2), "Selected groups and workloads merged.", id: 2));
        await (merge).Bounded();
        Assert.Equal((Id(2), true), (session.Selected, session.Merge.IsEmpty));
        Assert.Null(session.UngroupedFrom);
        Assert.Equal(Id(2), session.Outcome!.Group);
    }

    [Fact]
    public async Task AConfirmedQuestionAlwaysSendsOrSaysWhyNot()
    {
        var (session, stand) = await Open();
        var rules = session.Rules!;
        session.ToggleMerge(LearningItem.Group(Id(1), "Group 1", 5));
        session.ToggleMerge(LearningItem.Group(Id(2), "Group 2", 5));
        var reviewed = session.Merge.Items.ToList();

        // While something is read, it says so in words, and nothing is sent.
        var reading = session.ReloadGroupAsync();
        await (session.ConfirmMergeAsync(Id(2), reviewed)).Bounded();
        Assert.Equal(LearningWords.Busy, session.Outcome!.Text);
        await (session.ConfirmResetAsync(Id(1), 3)).Bounded();
        Assert.Equal(LearningWords.Busy, session.Outcome.Text);
        stand.Answer(1, Group(1));
        await (reading).Bounded();
        Assert.Empty(stand.Changes);

        // The selection changed under the question.
        session.ToggleMerge(LearningItem.Group(Id(3), "Group 3", 5));
        await (session.ConfirmMergeAsync(Id(2), reviewed)).Bounded();
        Assert.Equal(rules.SelectionChanged, session.Outcome.Text);
        // A group to keep that is not in the selection.
        await (session.ConfirmMergeAsync(Id(4), session.Merge.Items.ToList())).Bounded();
        Assert.Equal(rules.NeedDestination, session.Outcome.Text);
        // A correction typed and not saved.
        session.SetDraft("changed", session.Draft.Memory, session.Draft.Cpu);
        await (session.ConfirmMergeAsync(Id(2), session.Merge.Items.ToList())).Bounded();
        Assert.Equal(rules.DraftUnsaved, session.Outcome.Text);
        // A question about a group that is no longer the one on screen, or at another revision.
        await (session.ConfirmResetAsync(Id(2), 3)).Bounded();
        Assert.Equal(rules.WorkloadChanged, session.Outcome.Text);
        await (session.ConfirmResetAsync(Id(1), 2)).Bounded();
        Assert.Equal(rules.WorkloadChanged, session.Outcome.Text);
        await (session.ConfirmSplitAsync(new string('f', 64), Id(1), 3)).Bounded();
        Assert.Equal(rules.WorkloadChanged, session.Outcome.Text);
        Assert.Empty(stand.Changes);
    }

    [Fact]
    public async Task ReadsAskedWhileAChangeRunsOpenAndCloseNothing()
    {
        var (session, stand) = await Open();
        var save = session.SaveAsync();
        var calls = (stand.Catalogs.Count, stand.Groups.Count);
        await (session.RefreshAsync()).Bounded();
        await (session.StepAsync(1)).Bounded();
        await (session.SearchAsync("x")).Bounded();
        await (session.FilterAsync(new LearningFilter(Tool: "go"))).Bounded();
        await (session.ReloadGroupAsync()).Bounded();
        await (session.MembersAsync("a", 0)).Bounded();
        Assert.Equal(calls, (stand.Catalogs.Count, stand.Groups.Count));
        // A group asked for (a click, a job's link) is not opened, and says so.
        await (session.OpenAsync(Id(2))).Bounded();
        Assert.Equal((Id(1), LearningWords.OpenWhenDone), (session.Selected, session.Outcome!.Text));
        session.Close();
        Assert.Equal(Id(1), session.Selected);
        stand.Applied(0, Answer(session.Detail!, "Workload corrections saved."));
        await (save).Bounded();
        // The change's own sentence replaces that one, and the list read after it opens and closes nothing even when it comes back empty.
        Assert.Equal("Workload corrections saved.", session.Outcome!.Text);
        stand.Answer(1, Page(0, 0, 0, empty: true));
        await (session.Idle()).Bounded();
        Assert.Equal((Id(1), LearningView.Nothing), (session.Selected, session.View));
        Assert.NotNull(session.Detail);
    }

    [Fact]
    public async Task UnsavedCorrectionsSurviveARefreshANarrowWindowAndAWorkloadSearch()
    {
        var stand = new Stand();
        var session = new LearningSession(stand, English);
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        stand.Answer(0, Group(1));
        await (session.Idle()).Bounded();
        // The page chose this group, so a narrow window would give the list back; a correction typed makes it the person's.
        session.SetDraft("Typed name", "3", "");
        var events = session.DraftEvent;
        var refresh = session.RefreshAsync();
        stand.Answer(1, Page(0, 3, 3));
        await (refresh).Bounded();
        session.SetNarrow(true);
        Assert.Equal(Id(1), session.Selected);
        var members = session.MembersAsync("go", 0);
        stand.Answer(1, WithPage(session.Detail!, "go", 0));
        await (members).Bounded();
        Assert.Equal(("Typed name", "3", events), (session.Draft.Label, session.Draft.Memory, session.DraftEvent));
        Assert.True(session.HasUnsavedCorrections);
        // Reload Group is the person asking to start again.
        var reload = session.ReloadGroupAsync();
        stand.Answer(2, Group(1));
        await (reload).Bounded();
        Assert.Equal(("Group 1", false), (session.Draft.Label, session.HasUnsavedCorrections));
    }

    private static LearningDetail WithPage(LearningDetail detail, string query, int offset)
    {
        var node = JsonNode.Parse(System.Text.Json.JsonSerializer.Serialize(detail, StrictJson.Options))!.AsObject();
        node["memberPage"]!["query"] = query;
        node["memberPage"]!["offset"] = offset;
        return LearningReader.Detail(node.ToJsonString());
    }

    [Fact]
    public async Task TheButtonsFollowTheStateWhateverOrderAnswersArriveIn()
    {
        var stand = new Stand();
        var session = new LearningSession(stand, English);
        session.SetNarrow(true);
        Assert.Equal(new LearningGates(false, true, false, true, false), session.Gates);
        var first = session.ArrivedAsync();
        Assert.False(session.Gates.CanPick);
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        var open = session.OpenAsync(Id(1));
        Assert.False(session.Gates.CanChange);
        Assert.True(session.Gates.CanReload);
        stand.Answer(0, Group(1));
        await (open).Bounded();
        Assert.Equal(new LearningGates(true, true, false, true, true), session.Gates);
        session.ToggleMerge(LearningItem.Group(Id(1), "Group 1", 5));
        Assert.True(session.Gates.CanMerge);
        // A list read on its way turns off what would be replaced, and an older answer arriving last does not turn it back on.
        var older = session.SearchAsync("a");
        var newer = session.SearchAsync("b");
        Assert.False(session.Gates.CanChange || session.Gates.CanPick || session.Gates.CanMerge);
        stand.Answer(1, Page(0, 1, 1));
        Assert.False(session.Gates.CanChange);
        stand.Answer(2, Page(0, 1, 1));
        await (older).Bounded();
        await (newer).Bounded();
        Assert.Equal(new LearningGates(true, true, true, true, true), session.Gates);
        // A member read on its way turns the changes off, too.
        var members = session.MembersAsync("x", 0);
        Assert.False(session.Gates.CanChange);
        stand.Answer(1, WithPage(session.Detail!, "x", 0));
        await (members).Bounded();
        Assert.True(session.Gates.CanChange);
    }

    [Fact]
    public async Task TheLastStateTheButtonsAreToldIsTheStateTheyAreIn()
    {
        var (session, stand) = await Open();
        var told = new List<LearningGates>();
        session.Changed += () => told.Add(session.Gates);
        var save = session.SaveAsync();
        Assert.False(told[^1].CanChange);
        stand.Applied(0, Answer(session.Detail!, "Workload corrections saved."));
        await (save).Bounded();
        // The list is being read to show what the change did: nothing that would replace it is on, and that is what the page was last told.
        Assert.Equal(session.Gates, told[^1]);
        Assert.False(told[^1].CanChange);
        stand.Answer(1, Page(0, 3, 3));
        await (session.Idle()).Bounded();
        Assert.Equal(session.Gates, told[^1]);
        Assert.True(told[^1].CanChange);
        var reload = session.ReloadGroupAsync();
        stand.Answer(1, Group(1, revision: 4));
        await (reload).Bounded();
        Assert.Equal(session.Gates, told[^1]);
        Assert.True(told[^1].CanChange);
    }

    // ---- What the rows carry, what refusals keep, and the signs a person writes ----

    // Go refuses a change made on another revision than the group's: this stand does the same, and answers a change that was not stale with the group at the next one.
    private static void GoAnswers(Stand stand, int index, LearningSession session, int current, string message, int? id = null)
    {
        var sent = (int)JsonNode.Parse(stand.Changes[index].Change.Payload)!["revision"]!;
        if (sent != current) stand.Refused(index, "Learning changed since you opened it; refresh before saving");
        else stand.Applied(index, Answer(session.Detail!, message, revision: current + 1, id: id));
    }

    [Fact]
    public async Task ARowsButtonsActOnTheGroupOnScreenAtTheClickNotTheGroupItWasDrawnFrom()
    {
        var (session, stand) = await Open();
        var family = session.Detail!.Members[0].Family;
        // The rows were drawn at revision 3. A correction is saved: the group is at 4 with the same workloads, so nothing redraws them.
        session.SetDraft("Renamed", session.Draft.Memory, session.Draft.Cpu);
        var save = session.SaveAsync();
        GoAnswers(stand, 0, session, 3, "Workload corrections saved.");
        await (save).Bounded();
        stand.Answer(1, Page(0, 3, 3));
        await (session.Idle()).Bounded();
        Assert.Equal(4, session.Detail!.Revision);

        // Add a workload, without opening the group again: its item is at the group's revision now.
        session.ToggleWorkload(family);
        Assert.Equal(4, Assert.Single(session.Merge.Items).Revision);
        // Split it, as the question does: the candidate is the group as it is now, and Go takes the revision it carries.
        var (now, member) = session.SplitCandidate(family)!.Value;
        Assert.Equal((4, family), (now.Revision, member.Family));
        var split = session.ConfirmSplitAsync(member.Family, now.Profile.Id, now.Revision);
        GoAnswers(stand, 1, session, 4, "Workload ungrouped.", id: 9);
        await (split).Bounded();
        Assert.Equal("""{"revision":4,"family":"%s"}""".Replace("%s", family), stand.Changes[1].Change.Payload);
        Assert.False(session.Outcome!.Refusal);
        // A workload that is not in the group on screen is not a candidate and adds nothing.
        Assert.Null(session.SplitCandidate(new string('f', 64)));
        var before = session.Merge.Items.Count;
        session.ToggleWorkload(new string('f', 64));
        Assert.Equal(before, session.Merge.Items.Count);
    }

    [Fact]
    public async Task AnUnconfirmedChangeIsKeptUntilAReadSucceedsOrThePersonTakesItAway()
    {
        var (session, stand) = await Open();
        var reset = session.ConfirmResetAsync(Id(1), 3);
        stand.Refused(0, "no answer came");
        await (reset).Bounded();
        Assert.StartsWith("Could not confirm the correction. no answer came", session.Outcome!.Text, StringComparison.Ordinal);
        // The change may have been applied, so the list is read again (without saying it was saved), and that read does not take the warning away.
        Assert.Equal(2, stand.Catalogs.Count);
        stand.Fail(1, "still no answer");
        await (session.Idle()).Bounded();
        Assert.Equal("Could not load learned workloads. still no answer", session.ListError);
        Assert.NotNull(session.ShownOutcome);
        // A reload that fails does not take it away either; the one that succeeds does.
        var failing = session.ReloadGroupAsync();
        stand.FailGroup(1, "the controller is down");
        await (failing).Bounded();
        Assert.NotNull(session.ShownOutcome);
        Assert.Equal("Could not load this workload. the controller is down", session.GroupError);
        var reload = session.ReloadGroupAsync();
        stand.Answer(2, Group(1, revision: 4));
        await (reload).Bounded();
        Assert.Null(session.Outcome);
        Assert.Null(session.GroupError);
    }

    [Fact]
    public async Task ARefusalAndItsGroupStayWhenTheWindowNarrows()
    {
        var stand = new Stand();
        var session = new LearningSession(stand, English);
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        stand.Answer(0, GroupWithParameters(1));
        await (session.Idle()).Bounded();
        Assert.True(session.Automatic);
        var pin = session.PinAsync("scope:all", LearningPin.Significant);
        stand.Refused(0, "Learning changed since you opened it; refresh before saving");
        await (pin).Bounded();
        session.SetNarrow(true);
        Assert.Equal(Id(1), session.Selected);
        Assert.True(session.ShownOutcome!.Refusal);
        // A question refused here does the same.
        var other = new Stand();
        var again = new LearningSession(other, English);
        var open = again.ArrivedAsync();
        other.Answer(0, Page(0, 3, 3));
        await (open).Bounded();
        other.Answer(0, Group(1));
        await (again.Idle()).Bounded();
        await (again.ConfirmResetAsync(Id(1), 99)).Bounded();
        again.SetNarrow(true);
        Assert.Equal(Id(1), again.Selected);
        Assert.NotNull(again.ShownOutcome);
    }

    [Fact]
    public async Task NamingTheNewGroupKeepsTheWayBackToTheOneItCameFrom()
    {
        var (session, stand) = await Open();
        var family = session.Detail!.Members[0].Family;
        var split = session.ConfirmSplitAsync(family, Id(1), 3);
        stand.Applied(0, Answer(session.Detail!, "Workload ungrouped.", id: 9));
        await (split).Bounded();
        stand.Answer(1, Page(0, 3, 3));
        await (session.Idle()).Bounded();
        session.SetDraft("Named", session.Draft.Memory, session.Draft.Cpu);
        var save = session.SaveAsync();
        stand.Applied(1, Answer(session.Detail!, "Workload corrections saved."));
        await (save).Bounded();
        Assert.Equal(Id(1), session.UngroupedFrom!.Value.Id);
    }

    [Fact]
    public void ANameIsCountedInRunesAsGoCountsThem()
    {
        var detail = Detail();
        var family = string.Concat(Enumerable.Repeat("\ud83d\udc68\u200d\ud83d\udc69\u200d\ud83d\udc67", 30));
        Assert.Equal(detail.Rules.LabelInvalid, LearningChange.EditOf(detail, new LearningDraft(family, "", "", MemoryUnit.Gib), "." ).Refusal);
        Assert.Null(LearningChange.EditOf(detail, new LearningDraft(new string('x', detail.Rules.MaxLabelLength), "", "", MemoryUnit.Gib), ".").Refusal);
    }

    private static CultureInfo Persian()
    {
        var culture = (CultureInfo)CultureInfo.GetCultureInfo("en-US").Clone();
        culture.NumberFormat.NumberDecimalSeparator = "\u066b";
        return culture;
    }

    [Fact]
    public void ThePersonsSignIsAPointOrACommaAndAnyOtherSignTheirRegionUsesIsTypedNotShown()
    {
        Assert.Equal(("," , null), (LearningNumbers.Sign(Dutch).Shown, LearningNumbers.Sign(Dutch).Also));
        Assert.Equal((".", null), (LearningNumbers.Sign(English).Shown, LearningNumbers.Sign(English).Also));
        var sign = LearningNumbers.Sign(Persian());
        Assert.Equal((".", '\u066b'), (sign.Shown, sign.Also));
        // What is shown is always readable: 1.3 GiB in MiB is 1331.2, written with a point, which the parser takes.
        var profile = Profile(1_395_864_371, null);
        var shown = LearningNumbers.SwitchUnit(profile, LearningNumbers.Text(1_395_864_371 / LearningNumbers.Bytes(MemoryUnit.Gib), sign), MemoryUnit.Gib, MemoryUnit.Mib, sign)!;
        Assert.DoesNotContain('\u066b', shown);
        Assert.StartsWith("1331.1999", shown, StringComparison.Ordinal);
        Assert.Null(LearningNumbers.Parse(shown, sign).Refusal);
        // What the person types with their own sign is read as a decimal point, and a thousand look-alike with it is refused with a hint in the shown sign.
        Assert.Equal((1.5, null), LearningNumbers.Parse("1\u066b5", sign));
        Assert.Equal((null, NumberRefusal.Ambiguous), LearningNumbers.Parse("1\u066b024", sign));
        Assert.Equal("‘1.024’ could mean a thousand or a fraction. Write a thousand as 1024, and the fraction with another digit, as 1.0240.", LearningNumbers.Hint("1\u066b024", sign));
        // A sign nobody uses is no sign.
        Assert.Equal((null, NumberRefusal.Invalid), LearningNumbers.Parse("1\u066b5"));
    }

    [Fact]
    public async Task AUnitSwitchConvertsTheExactNumberThroughTheSession()
    {
        var (session, _) = await Open();
        Assert.Equal(("4", "3.5"), (session.Draft.Memory, session.Draft.Cpu));
        var events = session.DraftEvent;
        session.SetUnit(MemoryUnit.Mib);
        Assert.Equal(("4096", MemoryUnit.Mib, events + 1), (session.Draft.Memory, session.Draft.Unit, session.DraftEvent));
        session.SetDraft(session.Draft.Label, "abc", session.Draft.Cpu);
        session.SetUnit(MemoryUnit.Gib);
        Assert.Equal("abc", session.Draft.Memory);
        Assert.True(session.HasUnsavedCorrections);
    }

    [Fact]
    public async Task ACorrectionThatIsRefusedHereIsNeverSent()
    {
        var (session, stand) = await Open();
        session.SetDraft("Name", "1.024", "");
        await (session.SaveAsync()).Bounded();
        Assert.Equal(LearningNumbers.Hint("1.024", "."), session.Outcome!.Text);
        session.SetDraft("Name", "abc", "");
        await (session.SaveAsync()).Bounded();
        Assert.Equal(session.Rules!.MemoryNumberInvalid, session.Outcome.Text);
        Assert.Empty(stand.Changes);
        session.SetDraft("Name", "", "");
        var save = session.SaveAsync();
        Assert.Equal("""{"revision":3,"label":"Name","memoryFloorBytes":null,"cpuFloorCores":null}""", stand.Changes[0].Change.Payload);
        stand.Applied(0, Answer(session.Detail!, "Workload corrections saved."));
        await (save).Bounded();
        Assert.Equal(4, session.Detail!.Revision);
    }
}

internal static class Fluent
{
    public static T Also<T>(this T value, Action<T> act)
    {
        act(value);
        return value;
    }
}
