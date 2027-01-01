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
    public void AnOpenQuestionFollowsItsJob()
    {
        var queue = Queue();
        var job = queue.Jobs.First(j => j.Actions.Cancel is { Visible: true, Enabled: true });
        Assert.Null(OpenQuestion.Unavailable(queue, job.Id, a => a.Cancel));
        Assert.Equal(OpenQuestion.JobLeft, OpenQuestion.Unavailable(queue, 999_999, a => a.Cancel));
        var refused = Queue(status =>
        {
            var cancel = status["jobs"]!.AsArray().First(j => (int)j!["id"]! == job.Id)!["actions"]!["cancel"]!.AsObject();
            cancel["enabled"] = false;
            cancel["reason"] = "Go's reason.";
        });
        Assert.Equal("Go's reason.", OpenQuestion.Unavailable(refused, job.Id, a => a.Cancel));
    }

    private static readonly ScreenRect Desktop = new(0, 0, 1920, 1040), Second = new(1920, 0, 3840, 1040);

    [Theory]
    [InlineData("100 80 900 600", 100, 80, 900, 600)]
    [InlineData("2000 10 900 600", 2000, 10, 900, 600)] // the second monitor
    [InlineData("-7 0 974 1047", -7, 0, 974, 1040)] // snapped: over the edge by the frame, taller than the work area
    public void AWindowGoesBackWhereAMonitorStillIs(string saved, int left, int top, int width, int height) =>
        Assert.Equal(new ScreenRect(left, top, left + width, top + height), WindowPlacement.Restore(saved, [Desktop, Second]));

    [Theory]
    [InlineData("2000 10 900 600")] // that monitor is gone
    [InlineData("-30000 -30000 900 600")]
    [InlineData("100 2000 900 600")]
    [InlineData("100 -200 900 600")] // the title bar is above the screen
    [InlineData("1870 80 900 600")] // too little of it left to drag
    [InlineData("100 80 0 600")]
    [InlineData("2147483647 0 2147483647 600")]
    [InlineData("100 80 900")]
    [InlineData("left top wide tall")]
    [InlineData("")]
    [InlineData(null)]
    public void AWindowNobodyCouldReachIsNotPutBack(string? saved) => Assert.Null(WindowPlacement.Restore(saved, [Desktop]));

    [Fact]
    public void APlaceSurvivesBeingWrittenAndReadBack()
    {
        var frame = new ScreenRect(-1200, 40, -100, 700);
        Assert.Equal(frame, WindowPlacement.Restore(WindowPlacement.Write(frame), [new ScreenRect(-1920, 0, 0, 1040)]));
    }
}
