using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>
/// The words of the Scheduling page and of the Queue page's two pickers, as the Mac writes them (<c>SchedulingSettings</c> in
/// <c>QueueSettings.swift</c>, <c>QueueSchedulingPickers</c>). <c>native/tests/fixtures/ui-copy.json</c> (<c>schedulingPage</c>) is the shared
/// record, and the tests compare these against it. A constant here is the Mac's sentence; <see cref="Words.Platform"/> words it for this
/// machine where it names the Mac. Go decides the choices, the range and the sentences that refuse a value (ADR 0014); the page shows them.
/// </summary>
public static class SchedulingWords
{
    public static readonly (string Title, string Subtitle, string Row, string Caption) Parallel =
        ("Parallel jobs", "Always allowed to run", "Limit", "That many jobs may always run, whatever the Mac has free. Lowering it lets active jobs finish.");

    public static readonly (string Title, string Subtitle, string Row, string Caption) Mode =
        ("Mode", "Whether extra jobs may start", "Scheduling", "Fixed runs the limit. Adaptive also starts extra jobs it expects to fit in the spare memory and CPU. Running jobs are never stopped automatically.");

    public static readonly (string Title, string Subtitle, string Memory, string Cpu) Headroom = ("Headroom", "Kept free when Adaptive adds jobs", "Memory", "CPU");

    public const string HeadroomCaption = "Extra jobs start only while this much stays free. It never holds back the jobs the limit allows. {}";
    public const string Reading = "Reading the headroom…";
    public const string Unreadable = "The headroom could not be read. Use Refresh to try again.";
    public const string HeadroomName = "{} headroom";
    // Windows only: a number box's spin buttons are "Increase" and "Decrease" to a screen reader, and two boxes sit side by side.
    public const string IncreaseName = "Increase {}", DecreaseName = "Decrease {}";
    // The advice read failure is the System page's; the headroom read failure is this page's.
    public const string ReadFailed = "Could not read the headroom. {}", AdviceReadFailed = "Could not read the queue advice. {}";
    public const string SaveFailed = "Could not save the headroom. {}";

    // The Queue page's pickers (schedulingPage.pickers): the two labels, the limit's name, the limit's help with the range, the mode's help
    // and the advice hint's accessible name; the range is ", 1 to 8", from the limits the controller offers.
    public const string PickerLimit = "Parallel", PickerMode = "Scheduling", PickerLimitName = "Parallel job limit";
    public const string PickerLimitHelp = "How many jobs run at a time{}. Lowering the limit lets active jobs finish.";
    public const string PickerModeHelp = "Fixed runs your parallel limit. Adaptive also starts jobs it knows will fit the spare memory and CPU. Running jobs are never stopped automatically.";
    // Windows only (the Mac refuses a second change by disabling its menus, which would drop the keyboard from the one that has it).
    public const string StillApplying = "The queue is still applying the last change.";
    public const string PickerHint = "{}. {}", LimitRange = ", {} to {}";

    /// <summary>The caption under the headroom, with Go's own range sentence at its end.</summary>
    public static string HeadroomCaptionText(HeadroomRange? range) =>
        Words.Fill(Words.Platform(HeadroomCaption), range?.Text ?? "").Trim();

    /// <summary>The advice hint, while the advice is about the limit the queue has now (the Mac's <c>QueueAdvice.hint(for:)</c>).</summary>
    public static Advice? HintFor(Advice? advice, int? limit) =>
        advice is { Limit: not null, Hint.Length: > 0 } && advice.Limit == limit ? advice : null;

    /// <summary>The limit picker's help: the range of the limits the controller offers, or none before the first status.</summary>
    public static string LimitHelp(IReadOnlyList<Choice<int>> choices) =>
        Words.Fill(PickerLimitHelp, choices.Count == 0 ? "" : Words.Fill(LimitRange, choices[0].Value.ToString(System.Globalization.CultureInfo.InvariantCulture), choices[^1].Value.ToString(System.Globalization.CultureInfo.InvariantCulture)));

    /// <summary>A headroom's accessible name ("Memory headroom"); its value is the box's own number, see the handoff.</summary>
    public static string NameOf(string title) => Words.Fill(HeadroomName, title);

    /// <summary>A spin button's accessible name, with its field: "Increase Memory headroom".</summary>
    public static string IncreaseOf(string title) => Words.Fill(IncreaseName, NameOf(title));

    public static string DecreaseOf(string title) => Words.Fill(DecreaseName, NameOf(title));


    /// <summary>Go's sentence that refuses a value outside the range for this setting.</summary>
    public static string Refusal(HeadroomRange range, HeadroomKey key) => key == HeadroomKey.Memory ? range.MemoryError : range.CpuError;
}
