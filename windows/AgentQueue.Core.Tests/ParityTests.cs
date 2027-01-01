using System.Text.Json.Nodes;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>The Mac's small rules the Windows app shares: the icon's mark, the badge on Queue, an open question about a job, and the window's place.</summary>
public class ParityTests
{
    private static Snapshot Queue(Action<JsonObject>? edit = null)
    {
        var status = JsonNode.Parse(Repository.Fixture("queue.json"))!.AsObject();
        edit?.Invoke(status);
        return StrictJson.Parse<Snapshot>(status.ToJsonString(), "status");
    }

    private static void Calm(JsonObject status) => status["scheduler"]!["notes"] = new JsonArray();

    [Fact]
    public void TheIconIsAttentionUnderPressureAndWhileTheQueueCannotBeRead()
    {
        Assert.Equal(MarkState.Running, PanelModel.From(Queue(Calm), null).Icon);
        // The recorded queue has "Over headroom" and "Swap brake".
        Assert.Equal(MarkState.Attention, PanelModel.From(Queue(), null).Icon);
        // Also after a good read: the last snapshot does not keep the icon calm.
        Assert.Equal(MarkState.Attention, PanelModel.From(Queue(Calm), "no daemon").Icon);
        Assert.Equal(MarkState.Attention, PanelModel.From(null, "no daemon").Icon);
    }

    [Fact]
    public void TheBadgeCountsRunningAndWaitingAndTheNameSaysBoth()
    {
        var queue = Queue();
        Assert.Equal(3, QueueBadge.Count(queue));
        Assert.Equal("Queue, 2 running, 1 waiting", QueueBadge.Name("Queue", queue));
        var idle = Queue(status => (status["queue"]!["running"], status["queue"]!["waiting"]) = (0, 0));
        Assert.Equal(0, QueueBadge.Count(idle));
        Assert.Equal("Queue", QueueBadge.Name("Queue", idle));
        Assert.Equal("Queue", QueueBadge.Name("Queue", null));
    }

    [Fact]
    public void AnOpenQuestionSaysWhatIsTrueOfItsJobNow()
    {
        var queue = Queue();
        var job = queue.Jobs.First(j => j.Actions.Cancel is { Visible: true, Enabled: true });
        JsonObject Of(JsonObject status) => status["jobs"]!.AsArray().First(j => (int)j!["id"]! == job.Id)!.AsObject();
        var now = OpenQuestion.About(queue, job, a => a.Cancel);
        Assert.Null(now.Unavailable);
        Assert.Equal(job.Actions.Cancel.Confirm!.Body, now.Words!.Body);
        // The job moved on and Go words the action anew.
        var reworded = OpenQuestion.About(Queue(status => Of(status)["actions"]!["cancel"]!["confirm"]!["body"] = "Other words."), job, a => a.Cancel);
        Assert.Equal(("Other words.", null), (reworded.Words!.Body, reworded.Unavailable));
        var refused = OpenQuestion.About(Queue(status =>
        {
            var cancel = Of(status)["actions"]!["cancel"]!.AsObject();
            (cancel["enabled"], cancel["reason"]) = (false, "Go's reason.");
            cancel.Remove("confirm");
        }), job, a => a.Cancel);
        Assert.Equal(((Confirm?)null, "Go's reason."), (refused.Words, refused.Unavailable));
        // Another job under the same number is not the one asked about.
        var replaced = OpenQuestion.About(Queue(status => Of(status)["submittedAt"] = "2030-01-01T00:00:00Z"), job, a => a.Cancel);
        Assert.Equal(((Confirm?)null, OpenQuestion.JobLeft), (replaced.Words, replaced.Unavailable));
        var gone = OpenQuestion.About(Queue(status => status["jobs"]!.AsArray().Remove(Of(status))), job, a => a.Cancel);
        Assert.Equal(OpenQuestion.JobLeft, gone.Unavailable);
    }

    [Fact]
    public void APressCountsOnlyWhenItBeganOnTheQuestionAsItIsShown()
    {
        var press = new QuestionPress();
        Assert.True(press.Counts()); // a screen reader's activate: no press
        press.Begins();
        Assert.True(press.Counts());
        press.Begins();
        press.Changed();
        Assert.False(press.Counts());
        // A new press, on the new words, counts.
        press.Begins();
        Assert.True(press.Counts());
        press.Changed();
        Assert.True(press.Counts());
    }

    private static readonly ScreenRect Desktop = new(0, 0, 1920, 1040), Second = new(1920, 0, 3840, 1040);

    [Theory]
    [InlineData("100 80 900 600", 100, 80, 900, 600)]
    [InlineData("2000 10 900 600", 2000, 10, 900, 600)] // the second monitor
    [InlineData("-7 0 974 1047", -7, 0, 974, 1040)] // snapped: over the edge by the border, taller than the work area
    [InlineData("100 -200 900 600", 100, -8, 900, 600)] // the title bar was above the screen
    [InlineData("1500 900 1000 500", 1912, 548, 1000, 500)] // over the bottom and across both: wholly onto the one it was most on
    public void AWindowComesBackWithItsCaptionInReach(string saved, int left, int top, int width, int height) =>
        Assert.Equal((new ScreenRect(left, top, left + width, top + height), false), WindowPlacement.Restore(saved, [Desktop, Second]));

    [Theory]
    [InlineData("1500 900 1000 500", 928, 548)] // taken off a larger monitor
    [InlineData("1870 80 900 600", 1028, 80)]
    public void AWindowMostlyOffTheScreenIsMovedOntoIt(string saved, int left, int top)
    {
        var frame = WindowPlacement.Restore(saved, [Desktop])!.Value.Frame;
        Assert.Equal((left, top), (frame.Left, frame.Top));
    }

    [Theory]
    [InlineData("2000 10 900 600")] // that monitor is gone
    [InlineData("-30000 -30000 900 600")]
    [InlineData("100 2000 900 600")]
    [InlineData("100 80 0 600")]
    [InlineData("2147483647 0 2147483647 600")]
    [InlineData("100 80 900")]
    [InlineData("100 80 900 600 minimized")]
    [InlineData("left top wide tall")]
    [InlineData("")]
    [InlineData(null)]
    public void WhatIsNoPlaceOnAMonitorIsNotPutBack(string? saved) => Assert.Null(WindowPlacement.Restore(saved, [Desktop]));

    [Fact]
    public void APlaceSurvivesBeingWrittenAndReadBack()
    {
        var frame = new ScreenRect(-1200, 40, -100, 700);
        Assert.Equal((frame, false), WindowPlacement.Restore(WindowPlacement.Write(frame), [new ScreenRect(-1920, 0, 0, 1040)]));
        Assert.Equal((frame, true), WindowPlacement.Restore(WindowPlacement.Write(frame, maximized: true), [new ScreenRect(-1920, 0, 0, 1040)]));
    }
}
