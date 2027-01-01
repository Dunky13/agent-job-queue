using System.Text.Json.Nodes;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>
/// What Learning's session lets happen over a stand-in for Go: the stand holds each read open until the test answers it, in the order the test chooses, so what the
/// session does with an answer that arrives late, early or twice is read from the session and not from a clock. Nothing here sleeps or waits on time.
/// </summary>
public sealed class LearningSessionTests
{
    internal sealed class Stand : ILearningBackend
    {
        public sealed record Read(int Offset, string Query, LearningFilter Filter, TaskCompletionSource<LearningCatalog> Answer);

        public sealed record Show(string Id, (string Query, int Offset)? Members, TaskCompletionSource<LearningDetail> Answer);

        public List<Read> Catalogs { get; } = [];
        public List<Show> Groups { get; } = [];

        public Task<LearningCatalog> CatalogAsync(int offset, string query, LearningFilter filter, CancellationToken cancellation)
        {
            var read = new Read(offset, query, filter, new TaskCompletionSource<LearningCatalog>());
            Catalogs.Add(read);
            return read.Answer.Task;
        }

        public Task<LearningDetail> DetailAsync(string id, (string Query, int Offset)? members, CancellationToken cancellation)
        {
            var show = new Show(id, members, new TaskCompletionSource<LearningDetail>());
            Groups.Add(show);
            return show.Answer.Task;
        }

        public sealed record Sent(LearningChange Change, TaskCompletionSource<LearningDetail> Answer);

        public List<Sent> Changes { get; } = [];

        public Task<LearningDetail> ChangeAsync(LearningChange change, CancellationToken cancellation)
        {
            var sent = new Sent(change, new TaskCompletionSource<LearningDetail>());
            Changes.Add(sent);
            return sent.Answer.Task;
        }

        public void Applied(int index, LearningDetail answer) => Changes[index].Answer.SetResult(answer);

        public void Refused(int index, string why) => Changes[index].Answer.SetException(new ClientException(why));

        public void Answer(int index, LearningCatalog catalog) => Catalogs[index].Answer.SetResult(catalog);

        public void Fail(int index, string why) => Catalogs[index].Answer.SetException(new ClientException(why));

        public void Answer(int index, LearningDetail detail) => Groups[index].Answer.SetResult(detail);

        public void FailGroup(int index, string why) => Groups[index].Answer.SetException(new ClientException(why));
    }

    internal static string Id(int number) => number.ToString("x", System.Globalization.CultureInfo.InvariantCulture).PadLeft(64, '0');

    /// <summary>A page of Go's catalog: <paramref name="count"/> groups from <paramref name="offset"/> of <paramref name="total"/>.</summary>
    internal static LearningCatalog Page(int offset, int total, int count, bool empty = false)
    {
        var page = JsonNode.Parse(Repository.Fixture("learning-catalog.json"))!.AsObject();
        var template = page["profiles"]![0]!.AsObject();
        page["offset"] = offset;
        page["total"] = total;
        page["limit"] = 50;
        page["profiles"] = new JsonArray([.. Enumerable.Range(offset, empty ? 0 : count).Select(n =>
        {
            var group = template.DeepClone().AsObject();
            group["id"] = Id(n + 1);
            group["label"] = $"Group {n + 1}";
            return (JsonNode)group;
        })]);
        return LearningReader.Catalog(page.ToJsonString());
    }

    /// <summary>One group as Go writes it, at a revision.</summary>
    internal static LearningDetail Group(int number, int revision = 3, int members = 2)
    {
        var detail = JsonNode.Parse(Repository.Fixture("learning-detail.json"))!.AsObject();
        detail["profile"]!["id"] = Id(number);
        detail["profile"]!["label"] = $"Group {number}";
        detail["revision"] = revision;
        detail["memberPage"]!["total"] = members;
        return LearningReader.Detail(detail.ToJsonString());
    }

    private static (LearningSession Session, Stand Stand) Start()
    {
        var stand = new Stand();
        return (new LearningSession(stand), stand);
    }

    // ---- The list ----

    [Fact]
    public async Task TheFirstReadAsksForTheFirstPageAndOpensTheFirstGroupBesideIt()
    {
        var (session, stand) = Start();
        var first = session.ArrivedAsync();
        Assert.Equal(LearningView.Loading, session.View);
        Assert.Equal((0, "", new LearningFilter()), (stand.Catalogs[0].Offset, stand.Catalogs[0].Query, stand.Catalogs[0].Filter));
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        Assert.Equal(LearningView.List, session.View);
        // The wide window shows the first group beside the list, as the Mac does, and the page chose it, not the person.
        Assert.Equal((Id(1), true), (session.Selected, session.Automatic));
        Assert.Equal(Id(1), Assert.Single(stand.Groups).Id);
        stand.Answer(0, Group(1));
        await (session.Idle()).Bounded();
        Assert.Equal("Group 1", session.Detail!.Profile.Label);
    }

    [Fact]
    public async Task AnUnexpectedErrorInTheGroupThePageOpensByItselfEndsItsLoadingAndIsReportedOnce()
    {
        var (session, stand) = Start();
        var raised = new TaskCompletionSource<Exception>();
        var count = 0;
        session.Faulted += error =>
        {
            count++;
            raised.TrySetResult(error);
        };
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        Assert.True(session.GroupLoading);

        // Nothing is subscribed to Changed (the page is away), and the error is still reported and the group is no longer said to load.
        stand.Groups[0].Answer.SetException(new InvalidOperationException("not Go's refusal"));
        Assert.Equal("not Go's refusal", (await (raised.Task).Bounded()).Message);
        Assert.Equal(1, count);
        Assert.False(session.GroupLoading);
        Assert.False(session.InFlight);
    }

    [Fact]
    public async Task ANarrowWindowOpensNothingUntilAGroupIsChosen()
    {
        var (session, stand) = Start();
        session.SetNarrow(true);
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        Assert.Null(session.Selected);
        Assert.Empty(stand.Groups);
    }

    [Fact]
    public async Task ARequestIsBuiltFromWhatWasAskedLastAndNotWhatWasAnsweredLast()
    {
        var (session, stand) = Start();
        session.SetNarrow(true);
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 120, 50));
        await (first).Bounded();

        // A search is on its way; a filter chosen meanwhile keeps the search, and a search typed after it keeps the filter.
        var search = session.SearchAsync("go");
        var tools = session.FilterAsync(new LearningFilter(Tool: "go"));
        Assert.Equal(("go", new LearningFilter(Tool: "go")), (session.Wanted.Query, session.Wanted.Filter));
        _ = session.SearchAsync("go tests");
        var request = Assert.Single(stand.Catalogs.Skip(1));
        Assert.Equal(("go", new LearningFilter()), (request.Query, request.Filter));
        stand.Answer(1, Page(0, 1, 1));

        // Only the newest request was sent after the one on its way, and it carries everything the person chose before it.
        Assert.Equal(3, stand.Catalogs.Count);
        Assert.Equal(("go tests", new LearningFilter(Tool: "go"), 0), (stand.Catalogs[2].Query, stand.Catalogs[2].Filter, stand.Catalogs[2].Offset));
        stand.Answer(2, Page(0, 2, 2));
        await (search).Bounded();
        await (tools).Bounded();
        await (session.Idle()).Bounded();
        Assert.Equal(("go tests", new LearningFilter(Tool: "go")), (session.Submitted, session.Filter));
    }

    [Fact]
    public async Task AnAnswerToAnOlderRequestIsDropped()
    {
        var (session, stand) = Start();
        session.SetNarrow(true);
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        var older = session.SearchAsync("old");
        var newer = session.SearchAsync("new");
        stand.Answer(1, Page(0, 1, 1));
        // The older answer is not shown, not even for a moment: the page on screen is still the one Go answered before it.
        Assert.Equal(3, session.Catalog!.Profiles.Count);
        Assert.Equal("", session.Submitted);
        stand.Answer(2, Page(0, 2, 2));
        await (older).Bounded();
        await (newer).Bounded();
        Assert.Equal((2, "new"), (session.Catalog.Profiles.Count, session.Submitted));
    }

    [Fact]
    public async Task APageStepWhileTheListIsBeingReadIsNotTaken()
    {
        var (session, stand) = Start();
        session.SetNarrow(true);
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 120, 50));
        await (first).Bounded();
        var step = session.StepAsync(1);
        _ = session.StepAsync(1);
        _ = session.StepAsync(1);
        Assert.Equal(2, stand.Catalogs.Count);
        Assert.Equal(50, stand.Catalogs[1].Offset);
        stand.Answer(1, Page(50, 120, 50));
        await (step).Bounded();
        Assert.Equal(2, stand.Catalogs.Count);
    }

    [Fact]
    public async Task AfterAnAnswerPreviousAndNextCountFromThePageOnScreen()
    {
        var (session, stand) = Start();
        session.SetNarrow(true);
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 120, 50));
        await (first).Bounded();
        Assert.Equal((false, true), (session.HasPrevious, session.HasNext));

        // A step that fails leaves the page on screen as it was: the next step is the same one, not a step further.
        var step = session.StepAsync(1);
        Assert.Equal(50, session.Wanted.Offset);
        stand.Fail(1, "no answer");
        await (step).Bounded();
        Assert.Equal(0, session.Wanted.Offset);
        var again = session.StepAsync(1);
        Assert.Equal(50, stand.Catalogs[2].Offset);
        stand.Answer(2, Page(50, 120, 50));
        await (again).Bounded();
        Assert.Equal((true, true), (session.HasPrevious, session.HasNext));
        var third = session.StepAsync(1);
        Assert.Equal(100, stand.Catalogs[3].Offset);
        stand.Answer(3, Page(100, 120, 20));
        await (third).Bounded();
        Assert.Equal((true, false), (session.HasPrevious, session.HasNext));
        var back = session.StepAsync(-1);
        Assert.Equal(50, stand.Catalogs[4].Offset);
        stand.Answer(4, Page(50, 120, 50));
        await (back).Bounded();
        Assert.Equal("51–100 of 120", LearningWords.PageLabel(session.Catalog!, System.Globalization.CultureInfo.GetCultureInfo("en-US")));
    }

    [Fact]
    public async Task APageThatCameBackEarlierThanAskedForIsThePageStepsCountFrom()
    {
        var (session, stand) = Start();
        session.SetNarrow(true);
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 120, 50));
        await (first).Bounded();
        var step = session.StepAsync(1);
        // A merge shrank the list: Go (through the backend) answers the last page that exists.
        stand.Answer(1, Page(0, 30, 30));
        await (step).Bounded();
        Assert.Equal((false, false), (session.HasPrevious, session.HasNext));
        Assert.Equal(0, session.Wanted.Offset);
    }

    [Fact]
    public async Task NothingLearnedYetIsSaidOnlyWhenGoSaidSo()
    {
        var (session, stand) = Start();
        var first = session.ArrivedAsync();
        Assert.Equal(LearningView.Loading, session.View);
        stand.Fail(0, "the controller is down");
        await (first).Bounded();
        // A failed first read is not an empty list.
        Assert.Equal(LearningView.Failed, session.View);
        Assert.Equal("Could not load learned workloads. the controller is down", session.ListError);

        var second = session.ArrivedAsync();
        stand.Answer(1, Page(0, 0, 0, empty: true));
        await (second).Bounded();
        Assert.Equal(LearningView.Nothing, session.View);

        // An empty answer to a search is "No matching groups", and so is an empty answer to a filter.
        var search = session.SearchAsync("zzz");
        stand.Answer(2, Page(0, 0, 0, empty: true));
        await (search).Bounded();
        Assert.Equal(LearningView.NoMatch, session.View);
        var clear = session.SearchAsync("");
        var filtered = session.FilterAsync(new LearningFilter(Significant: true));
        stand.Answer(3, Page(0, 0, 0, empty: true));
        stand.Answer(4, Page(0, 0, 0, empty: true));
        await (clear).Bounded();
        await (filtered).Bounded();
        Assert.Equal(LearningView.NoMatch, session.View);
    }

    [Fact]
    public async Task AFailedReadKeepsTheListOnScreenAndSaysWhy()
    {
        var (session, stand) = Start();
        session.SetNarrow(true);
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        var refresh = session.RefreshAsync();
        stand.Fail(1, "the controller is down");
        await (refresh).Bounded();
        Assert.Equal(LearningView.List, session.View);
        Assert.Equal(3, session.Catalog!.Profiles.Count);
        Assert.Equal(("Could not load learned workloads. the controller is down", 1), (session.ListError, session.ListEvent));
        // The next read takes the sentence away, and its failure is a new event.
        var again = session.RefreshAsync();
        Assert.Null(session.ListError);
        stand.Answer(2, Page(0, 3, 3));
        await (again).Bounded();
        Assert.Null(session.ListError);
    }

    [Fact]
    public async Task AFailedFirstReadIsReadAgainWhenThePageIsShownAgain()
    {
        var (session, stand) = Start();
        var first = session.ArrivedAsync();
        stand.Fail(0, "no answer");
        await (first).Bounded();
        Assert.Equal(1, session.Reads);
        var second = session.ArrivedAsync();
        Assert.Equal(2, session.Reads);
        stand.Answer(1, Page(0, 3, 3));
        await (second).Bounded();
        // A list that is there is not read again by being shown again, and a read on its way is not doubled.
        _ = session.ArrivedAsync();
        _ = session.ArrivedAsync();
        Assert.Equal(2, session.Reads);
    }

    [Fact]
    public async Task ARefreshReadsTheListAndNothingElse()
    {
        var (session, stand) = Start();
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        stand.Answer(0, Group(1));
        await (session.Idle()).Bounded();
        var refresh = session.RefreshAsync();
        Assert.Single(stand.Groups);
        stand.Answer(1, Page(0, 3, 3));
        await (refresh).Bounded();
        await (session.Idle()).Bounded();
        // The open group is as it was: not read again, not closed, not replaced by another.
        Assert.Single(stand.Groups);
        Assert.Equal((Id(1), 3), (session.Selected, session.Detail!.Revision));
    }

    [Fact]
    public async Task AGroupOpenedWhileTheListWasBeingReadStaysOpen()
    {
        var (session, stand) = Start();
        var first = session.ShowAsync(Id(3));
        stand.Answer(0, Page(0, 3, 3));
        stand.Answer(0, Group(3));
        await (first).Bounded();
        await (session.Idle()).Bounded();
        Assert.Equal((Id(3), false), (session.Selected, session.Automatic));
        Assert.Equal("Group 3", session.Detail!.Profile.Label);
        Assert.Single(stand.Groups);
    }

    [Fact]
    public async Task ANewSearchOpensTheFirstGroupWhenNoneIsOpenAndLeavesAChosenOneAlone()
    {
        var (session, stand) = Start();
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        stand.Answer(0, Group(1));
        await (session.Idle()).Bounded();
        var open = session.OpenAsync(Id(2));
        stand.Answer(1, Group(2));
        await (open).Bounded();
        var search = session.SearchAsync("x");
        stand.Answer(1, Page(0, 2, 2));
        await (search).Bounded();
        // The person chose group 2: a new search does not take it away.
        Assert.Equal(Id(2), session.Selected);
        Assert.Equal(2, stand.Groups.Count);
        // A page step is a new page: the first group of it opens.
        var step = session.StepAsync(1);
        stand.Answer(2, Page(50, 120, 50));
        await (step).Bounded();
        Assert.Equal(Id(51), session.Selected);
    }

    [Fact]
    public async Task NarrowingTheWindowGivesBackAGroupThePageOpenedButKeepsOneThePersonChose()
    {
        var (session, stand) = Start();
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        stand.Answer(0, Group(1));
        await (session.Idle()).Bounded();
        session.SetNarrow(true);
        Assert.Null(session.Selected);
        session.SetNarrow(false);
        var open = session.OpenAsync(Id(2));
        stand.Answer(1, Group(2));
        await (open).Bounded();
        session.SetNarrow(true);
        Assert.Equal(Id(2), session.Selected);
        Assert.Equal("Group 2", session.Detail!.Profile.Label);
    }

    // ---- A group ----

    private static async Task<(LearningSession Session, Stand Stand)> WithOpenGroup()
    {
        var (session, stand) = Start();
        session.SetNarrow(true);
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        var open = session.OpenAsync(Id(1));
        stand.Answer(0, Group(1));
        await (open).Bounded();
        return (session, stand);
    }

    [Fact]
    public async Task AnAnswerForAnEarlierSelectionIsDroppedAndTheNewestIsRead()
    {
        var (session, stand) = Start();
        session.SetNarrow(true);
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        var one = session.OpenAsync(Id(1));
        var two = session.OpenAsync(Id(2));
        var three = session.OpenAsync(Id(3));
        // One read runs at a time: the newest waits for it, and the one in between is never read.
        Assert.Equal([Id(1)], stand.Groups.Select(g => g.Id));
        stand.Answer(0, Group(1));
        Assert.Null(session.Detail);
        Assert.Equal([Id(1), Id(3)], stand.Groups.Select(g => g.Id));
        stand.Answer(1, Group(3));
        await (one).Bounded();
        await (two).Bounded();
        await (three).Bounded();
        Assert.Equal((Id(3), "Group 3"), (session.Selected, session.Detail!.Profile.Label));
    }

    [Fact]
    public async Task AGroupsErrorAndTheListsErrorStayApart()
    {
        var (session, stand) = Start();
        session.SetNarrow(true);
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        var open = session.OpenAsync(Id(1));
        stand.FailGroup(0, "the group is gone");
        await (open).Bounded();
        Assert.Equal(("Could not load this workload. the group is gone", null, 1), (session.GroupError, session.ListError, session.GroupEvent));
        Assert.Equal(LearningView.List, session.View);
        Assert.Null(session.Detail);
        // The list failing says nothing of the group, and the group stays unavailable until it is read again.
        var refresh = session.RefreshAsync();
        stand.Fail(1, "the list is gone");
        await (refresh).Bounded();
        Assert.Equal(("Could not load this workload. the group is gone", "Could not load learned workloads. the list is gone"), (session.GroupError, session.ListError));
        // Reload Group reads the group, and its answer takes only its own error away.
        var reload = session.ReloadGroupAsync();
        stand.Answer(1, Group(1));
        await (reload).Bounded();
        Assert.Equal((null, "Could not load learned workloads. the list is gone"), (session.GroupError, session.ListError));
    }

    [Fact]
    public async Task ReloadGroupKeepsTheGroupOnScreenWhileItIsRead()
    {
        var (session, stand) = await WithOpenGroup();
        var reload = session.ReloadGroupAsync();
        Assert.Equal((true, "Group 1"), (session.GroupLoading, session.Detail!.Profile.Label));
        stand.Answer(1, Group(1, revision: 4));
        await (reload).Bounded();
        Assert.Equal((false, 4), (session.GroupLoading, session.Detail!.Revision));
    }

    [Fact]
    public async Task CloseGivesTheListBackAndDropsAGroupStillOnItsWay()
    {
        var (session, stand) = Start();
        session.SetNarrow(true);
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        var open = session.OpenAsync(Id(1));
        session.Close();
        Assert.Null(session.Selected);
        stand.Answer(0, Group(1));
        await (open).Bounded();
        Assert.Null(session.Detail);
        Assert.False(session.GroupLoading);
    }

    // What the page draws from must be final when an answer is told: a button whose state follows what is in flight is never left in the state from before the answer.
    [Fact]
    public async Task WhatIsInFlightIsOverWhenAnAnswerIsToldToThePage()
    {
        var (session, stand) = Start();
        session.SetNarrow(true);
        var told = new List<(bool InFlight, bool Loading)>();
        session.Changed += () => told.Add((session.InFlight, session.Loading));
        var first = session.ArrivedAsync();
        Assert.True(told[^1].InFlight);
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        Assert.Equal((false, false), told[^1]);
        var open = session.OpenAsync(Id(1));
        Assert.True(told[^1].InFlight);
        stand.Answer(0, Group(1));
        await (open).Bounded();
        Assert.False(told[^1].InFlight);
        var failing = session.RefreshAsync();
        stand.Fail(1, "no answer");
        await (failing).Bounded();
        Assert.False(told[^1].InFlight);
        var group = session.ReloadGroupAsync();
        stand.FailGroup(1, "no answer");
        await (group).Bounded();
        Assert.False(told[^1].InFlight);
    }

    [Fact]
    public async Task AFailedReloadKeepsTheGroupAndSaysWhyUntilAReadSucceeds()
    {
        var (session, stand) = await WithOpenGroup();
        var told = session.GroupEvent;
        var reload = session.ReloadGroupAsync();
        stand.FailGroup(1, "the controller is down");
        await (reload).Bounded();
        Assert.Equal(("Could not load this workload. the controller is down", told + 1, "Group 1"), (session.GroupError, session.GroupEvent, session.Detail!.Profile.Label));
        var again = session.ReloadGroupAsync();
        stand.Answer(2, Group(1));
        await (again).Bounded();
        Assert.Null(session.GroupError);
    }

    [Fact]
    public async Task WhatARequestedReadFoundIsCountedOnceAndAnInitialReadIsNot()
    {
        var (session, stand) = Start();
        session.SetNarrow(true);
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        Assert.Equal(0, session.ListAnswered);
        var search = session.SearchAsync("a");
        stand.Answer(1, Page(0, 1, 1));
        await (search).Bounded();
        var refresh = session.RefreshAsync();
        stand.Answer(2, Page(0, 1, 1));
        await (refresh).Bounded();
        Assert.Equal(2, session.ListAnswered);
    }

    [Fact]
    public async Task ASearchGoWouldRefuseIsRefusedWithGosSentenceAndNeverSent()
    {
        var (session, stand) = Start();
        session.SetNarrow(true);
        var first = session.ArrivedAsync();
        stand.Answer(0, Page(0, 3, 3));
        await (first).Bounded();
        await (session.SearchAsync(new string('a', session.Catalog!.Rules.MaxSearchLength + 1))).Bounded();
        Assert.Equal(session.Catalog.Rules.SearchInvalid, session.ListError);
        // A lone surrogate, which a paste can leave in a box, is refused and does not end anything.
        await (session.SearchAsync("a\ud83d")).Bounded();
        Assert.Equal(2, session.ListEvent);
        Assert.Single(stand.Catalogs);
    }

    private sealed class Throwing : ILearningBackend
    {
        public int Reads { get; private set; }

        public Task<LearningCatalog> CatalogAsync(int offset, string query, LearningFilter filter, CancellationToken cancellation)
        {
            Reads++;
            throw new InvalidOperationException("not a failure Go can have");
        }

        public Task<LearningDetail> DetailAsync(string id, (string Query, int Offset)? members, CancellationToken cancellation) => throw new InvalidOperationException("not a failure Go can have");

        public Task<LearningDetail> ChangeAsync(LearningChange change, CancellationToken cancellation) => throw new InvalidOperationException("not a failure Go can have");
    }

    [Fact]
    public async Task AnErrorNobodyExpectedIsPassedOnAndDoesNotLockTheReadsOut()
    {
        var stand = new Throwing();
        var session = new LearningSession(stand);
        await (Assert.ThrowsAsync<InvalidOperationException>(session.ArrivedAsync)).Bounded();
        Assert.False(session.InFlight);
        await (Assert.ThrowsAsync<InvalidOperationException>(session.ArrivedAsync)).Bounded();
        Assert.Equal(2, stand.Reads);
    }

    // ---- A group's workloads ----

    [Fact]
    public async Task AWorkloadSearchIsAskedForAtTheRevisionTheGroupWasReadAt()
    {
        var (session, stand) = await WithOpenGroup();
        var search = session.MembersAsync("  race  ", 0);
        Assert.Equal(("race", 0), stand.Groups[1].Members);
        Assert.True(session.MembersLoading);
        var answer = Group(1, members: 1);
        stand.Answer(1, WithPage(answer, "race", 0));
        await (search).Bounded();
        Assert.Equal(("race", false), (session.MemberQuery, session.MembersLoading));
    }

    private static LearningDetail WithPage(LearningDetail detail, string query, int offset)
    {
        var node = JsonNode.Parse(System.Text.Json.JsonSerializer.Serialize(detail, StrictJson.Options))!.AsObject();
        node["memberPage"]!["query"] = query;
        node["memberPage"]!["offset"] = offset;
        return LearningReader.Detail(node.ToJsonString());
    }

    [Fact]
    public async Task AWorkloadSearchGoWouldRefuseIsRefusedHereWithGosSentenceAndNeverSent()
    {
        var (session, stand) = await WithOpenGroup();
        await (session.MembersAsync(new string('a', session.Detail!.Rules.MaxSearchLength + 1), 0)).Bounded();
        Assert.Equal((session.Detail.Rules.SearchInvalid, 1), (session.MemberError, session.MemberEvent));
        await (session.MembersAsync("a\tb", 0)).Bounded();
        Assert.Equal(2, session.MemberEvent);
        Assert.Single(stand.Groups);
    }

    [Fact]
    public async Task AWorkloadReadAskedWhileAnotherReadRunsIsNotSent()
    {
        var (session, stand) = await WithOpenGroup();
        var first = session.MembersAsync("a", 0);
        await (session.MembersAsync("b", 0)).Bounded();
        Assert.Equal(2, stand.Groups.Count);
        var reload = session.ReloadGroupAsync();
        // The member read is dropped by the group being read again, and none is sent while it runs.
        await (session.MembersAsync("c", 0)).Bounded();
        Assert.Equal(3, stand.Groups.Count);
        stand.Answer(2, Group(1));
        await (reload).Bounded();
        stand.Answer(1, WithPage(Group(1), "a", 0));
        await (first).Bounded();
        Assert.Equal("", session.MemberQuery);
    }

    [Fact]
    public async Task AWorkloadAnswerForAGroupThatChangedOrAPageNotAskedForIsRefusedInTheMacsWords()
    {
        var (session, stand) = await WithOpenGroup();
        var changed = session.MembersAsync("a", 0);
        stand.Answer(1, WithPage(Group(1, revision: 4), "a", 0));
        await (changed).Bounded();
        Assert.Equal(LearningWords.MembersChanged, session.MemberError);
        Assert.Equal(3, session.Detail!.Revision);

        var wrong = session.MembersAsync("b", 256);
        stand.Answer(2, WithPage(Group(1), "b", 0));
        await (wrong).Bounded();
        Assert.Equal((LearningWords.MembersWrongPage, 2), (session.MemberError, session.MemberEvent));
    }

    [Fact]
    public async Task AFailedWorkloadReadSaysWhyAndKeepsTheWorkloadsOnScreen()
    {
        var (session, stand) = await WithOpenGroup();
        var failing = session.MembersAsync("a", 0);
        stand.FailGroup(1, "no answer");
        await (failing).Bounded();
        Assert.Equal(("no answer", 2, false), (session.MemberError, session.Detail!.Members.Count, session.MembersLoading));
    }
}
