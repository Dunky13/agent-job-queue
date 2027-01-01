using System.Text.Json.Nodes;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

public sealed class QueueSelectionTests
{
    // Waiting jobs 1..count over the recorded queue's first waiting job, as Go would publish them.
    private static List<Job> Waiting(int count, Action<int, JsonObject>? edit = null)
    {
        var status = JsonNode.Parse(File.ReadAllText(Path.Combine(Repository.Root, "docs", "screenshots", "native-fixture.json")))!.AsObject();
        var jobs = status["jobs"]!.AsArray();
        var template = jobs.First(j => (string?)j!["list"] == "waiting")!.DeepClone();
        jobs.Clear();
        for (var id = 1; id <= count; id++)
        {
            var job = template.DeepClone().AsObject();
            job["id"] = id;
            job["queuePosition"] = id;
            edit?.Invoke(id, job);
            jobs.Add(job);
        }
        return [.. SnapshotParser.Parse(status.ToJsonString(), "waiting jobs").Jobs];
    }

    private static QueueSelection Synced(List<Job> jobs)
    {
        var selection = new QueueSelection();
        selection.Sync(jobs);
        return selection;
    }

    private static int[] Ids(QueueSelection selection) => [.. selection.Selected.Select(j => j.Id)];

    private static void Refuse(JsonObject job, string action, string reason) => job["actions"]![action] = new JsonObject { ["enabled"] = false, ["visible"] = true, ["reason"] = reason };

    [Fact]
    public void AJobIsPickableWhileMoreThanOneWaitsAndGoLetsItRunNext()
    {
        var alone = Synced(Waiting(1));
        alone.Toggle(1);
        Assert.False(alone.CanPick(1));
        Assert.Empty(Ids(alone));

        var two = Synced(Waiting(2, (id, job) => { if (id == 2) Refuse(job, "next", "Held."); }));
        Assert.True(two.CanPick(1));
        Assert.False(two.CanPick(2));
    }

    [Fact]
    public void PicksComeBackInTheOrderTheJobsWait()
    {
        var selection = Synced(Waiting(3));
        selection.Toggle(3);
        selection.Toggle(1);
        Assert.Equal([1, 3], Ids(selection));
        selection.Toggle(3);
        Assert.Equal([1], Ids(selection));
    }

    [Fact]
    public void ShiftExtendsFromTheLastPickAndCtrlKeepsTheOthers()
    {
        var selection = Synced(Waiting(5));
        int[] shown = [1, 2, 3, 4, 5];
        selection.Toggle(5);
        selection.Toggle(2);
        selection.ExtendTo(4, shown, keep: false);
        Assert.Equal([2, 3, 4], Ids(selection));
        selection.ExtendTo(1, shown, keep: false); // the anchor stays where it was
        Assert.Equal([1, 2], Ids(selection));
        selection.Anchor(5);
        selection.ExtendTo(4, shown, keep: true);
        Assert.Equal([1, 2, 4, 5], Ids(selection));
    }

    [Fact]
    public void ShiftWithNothingPickedBeforePicksTheRow()
    {
        var selection = Synced(Waiting(3));
        selection.ExtendTo(2, [1, 2, 3], keep: false);
        Assert.Equal([2], Ids(selection));
    }

    [Fact]
    public void TheSelectionSurvivesARefreshAndDropsAJobThatStoppedWaiting()
    {
        var jobs = Waiting(3);
        var selection = Synced(jobs);
        selection.Toggle(1);
        selection.Toggle(2);
        selection.Sync(Waiting(3));
        Assert.Equal([1, 2], Ids(selection));
        selection.Sync(jobs.Where(j => j.Id != 2));
        Assert.Equal([1], Ids(selection));
        selection.Sync(jobs); // waiting again does not pick it again
        Assert.Equal([1], Ids(selection));
        selection.Remove([1]);
        Assert.Empty(Ids(selection));
    }

    [Fact]
    public void AMoveIsRefusedInGosWordsWhenOnePickedJobMayNotMakeIt()
    {
        var selection = Synced(Waiting(2, (id, job) => { if (id == 2) Refuse(job, "last", "Job 2 holds its place."); }));
        selection.Toggle(1);
        Assert.Null(selection.Refusal(toFront: false));
        selection.Toggle(2);
        Assert.Null(selection.Refusal(toFront: true));
        Assert.Equal("Job 2 holds its place.", selection.Refusal(toFront: false)!.Reason);
    }

    [Fact]
    public void AMoveIsOneCommandWithEveryId()
    {
        Assert.Equal(["next", "9", "4", "--json"], QueueCommand.Move(true, [9, 4]).Arguments);
        Assert.Equal(["last", "9", "--json"], QueueCommand.Move(false, [9]).Arguments);
    }

    [Fact]
    public void TheWordsAreTheMacs()
    {
        var swift = File.ReadAllText(Path.Combine(Repository.Root, "native", "Queue", "QueueSection.swift"));
        foreach (var words in new[] { SelectionWords.Clear, SelectionWords.MoveToTop, SelectionWords.MoveToEnd, SelectionWords.CheckboxHelp, SelectionWords.TopHelp, SelectionWords.EndHelp })
        {
            Assert.Contains($"\"{words}\"", swift);
        }
        Assert.Contains("\"Select job \\(String(job.id))\"", swift);
        Assert.Contains("\"\\(count) selected\"", swift);
        Assert.Equal(("Select job 7", "2 selected"), (SelectionWords.Checkbox(7), SelectionWords.Count(2)));
    }
}
