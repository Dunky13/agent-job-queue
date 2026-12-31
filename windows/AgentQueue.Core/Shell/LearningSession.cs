using System.Globalization;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>What the list area shows: Go's page, or why there is none. "Nothing learned yet" is only ever Go's own answer of an empty list with nothing asked.</summary>
public enum LearningView { Loading, Failed, Nothing, NoMatch, List }

/// <summary>
/// What Learning holds between Go's answers, as the Mac's <c>LearningStore</c> does (<c>native/Learning/AgentLearning.swift</c>): the groups Go last answered, the
/// request asked last, the group open beside them and the reads in flight. It decides nothing about what is learned (Go does, ADR 0014); it decides what the page may
/// ask next and what an answer may change, so the order answers arrive in never matters:
/// <list type="bullet">
/// <item>A request is built from what was asked last, not from what was answered last, so a search, a filter and a page step asked while a read is on its way keep
/// what the person chose before them. One read of the list and one of a group run at a time; an answer that is not for the newest request is dropped.</item>
/// <item>The list's error and a group's error are kept apart: an answer touches only its own.</item>
/// <item>After an answer, what was asked is the page on screen, so Previous and Next count from it, also after a failure.</item>
/// <item>The page is read again when it is shown and there is no list (a failed first read is not final).</item>
/// </list>
/// Everything runs on the window's thread: the backend's tasks are the only thing that waits for a process.
/// </summary>
public sealed class LearningSession(ILearningBackend backend, CultureInfo? culture = null)
{
    /// <summary>One read of the list: the page, the search and the filters it is for, and whether an open group stays open.</summary>
    internal sealed record ListRequest(int Offset, string Query, LearningFilter Filter, bool Keep, int Generation, bool Person, ReadAfter After = ReadAfter.No);

    // ClearsOutcome: what the last change said when a Reload Group was asked, which is taken away only if nothing has been said since.
    private sealed record GroupRequest(string Id, int Generation, int? ClearsOutcome = null);

    // The list.
    private ListRequest? asked, queued;
    private bool listRunning, groupRunning;
    private Task listTask = Task.CompletedTask, groupTask = Task.CompletedTask;

    // The group.
    private GroupRequest? queuedGroup;
    private int selectGeneration, memberGeneration;

    /// <summary>Raised after every change of what the page shows; the page draws from the properties below.</summary>
    public event Action? Changed;

    public LearningCatalog? Catalog { get; private set; }

    /// <summary>The controller's limits and refusals; null until the first page or group is read.</summary>
    public LearningRules? Rules => Catalog?.Rules ?? Detail?.Rules;

    /// <summary>What the list on screen answers: the filters and the search.</summary>
    public LearningFilter Filter { get; private set; } = new();

    public string Submitted { get; private set; } = "";

    public bool Loading { get; private set; }

    /// <summary>What the last read of the list said, apart from what a group's said.</summary>
    public string? ListError { get; private set; }

    public int ListEvent { get; private set; }

    /// <summary>Counts each read the person asked for (a search, a filter, a page, Refresh) that Go answered, so what it found can be said once.</summary>
    public int ListAnswered { get; private set; }

    /// <summary>How many reads of the list were started, which the tests and the launch check count.</summary>
    public int Reads { get; private set; }

    public bool Narrow { get; private set; }

    public string? Selected { get; private set; }

    /// <summary>The group was opened by the page, not chosen: a narrow window gives the list back.</summary>
    public bool Automatic { get; private set; }

    public LearningDetail? Detail { get; private set; }
    public bool GroupLoading { get; private set; }
    public string? GroupError { get; private set; }
    public int GroupEvent { get; private set; }

    public bool MembersLoading { get; private set; }
    public string? MemberError { get; private set; }
    public int MemberEvent { get; private set; }

    /// <summary>The workload search the open group's list answers.</summary>
    public string MemberQuery { get; private set; } = "";

    /// <summary>The culture the numbers are worded in, and the decimal sign the person writes.</summary>
    public CultureInfo Culture { get; } = culture ?? CultureInfo.CurrentCulture;

    /// <summary>What a merge will take, across pages, filters and groups.</summary>
    public LearningSelection Merge { get; } = new();

    /// <summary>A change is on its way to Go: nothing that would replace what it is about is taken meanwhile.</summary>
    public bool Changing { get; private set; }

    /// <summary>What the last change said, apart from what a read said: its result or Go's refusal. Only the person or a later applied change takes it away; a read never does.</summary>
    public LearningOutcome? Outcome { get; private set; }

    /// <summary>Counts each new outcome, so it is announced once whatever redraws it.</summary>
    public int OutcomeEvent { get; private set; }

    /// <summary>The outcome as the person looks at it: one that belongs to the group on screen, or to no group.</summary>
    public LearningOutcome? ShownOutcome => Outcome is { } outcome && (outcome.Group is null || outcome.Group == Selected) ? outcome : null;

    /// <summary>The group a workload was split out of, so the new group offers the way back.</summary>
    public (string Id, string Label)? UngroupedFrom { get; private set; }

    /// <summary>The corrections fields, as the page last reported them (or as the session set them): the page's text boxes show them and nothing else holds them.</summary>
    public LearningDraft Draft { get; private set; } = new("", "", "", MemoryUnit.Gib);

    /// <summary>Counts each time the session itself sets the fields (a group read, a change, a unit), so the page copies them into its boxes then and never over what is being typed.</summary>
    public int DraftEvent { get; private set; }

    private DecimalSign Sign => LearningNumbers.Sign(Culture);

    /// <summary>Whether the fields hold something the open group does not.</summary>
    public bool HasUnsavedCorrections => Detail is { } detail && LearningChange.IsUnsaved(detail, Draft, Sign);

    /// <summary>Whether a read of the list, a group or workloads is on its way or waits for one that is.</summary>
    public bool InFlight => listRunning || groupRunning || MembersLoading;

    /// <summary>Ends when the reads of the list and of a group that are on their way have.</summary>
    public Task Idle() => Task.WhenAll(listTask, groupTask);

    /// <summary>The page, the search and the filters the list answers or, when a newer request was asked, that one.</summary>
    public (int Offset, string Query, LearningFilter Filter) Wanted =>
        asked is { } request ? (request.Offset, request.Query, request.Filter) : (Catalog?.Offset ?? 0, Submitted, Filter);

    public bool IsFiltered => Submitted.Length > 0 || !Filter.IsEmpty;

    public LearningView View =>
        Catalog is null ? ListError is not null && !Loading ? LearningView.Failed : LearningView.Loading
        : Catalog.Profiles.Count > 0 ? LearningView.List
        : IsFiltered ? LearningView.NoMatch
        : LearningView.Nothing;

    /// <summary>The project menu's choices: every project Go lists, and the one asked for while Go has not listed it.</summary>
    public IReadOnlyList<string> Projects
    {
        get
        {
            var projects = Catalog?.Projects.ToList() ?? [];
            if (Wanted.Filter.Project is { } wanted && !projects.Contains(wanted)) projects.Add(wanted);
            return projects;
        }
    }

    /// <summary>The sentence under the group's name: whether the controller has applied the learning, in the controller's words (the open group's, else the page's).</summary>
    public string? ControllerMessage => Detail?.ControllerText ?? Catalog?.ControllerText;

    /// <summary>The state of Previous and Next, from the page on screen and nothing else.</summary>
    public bool HasPrevious => Catalog is { Offset: > 0, Total: > 0 };

    public bool HasNext => Catalog is { } catalog && catalog.Offset + catalog.Profiles.Count < catalog.Total;

    public bool HasPreviousMembers => Detail is { MemberPage.Offset: > 0 };

    public bool HasNextMembers => Detail is { } detail && detail.MemberPage.Offset + detail.Members.Count < detail.MemberPage.Total;

    /// <summary>The group's workloads are searched and paged once there is more than a page, or while a search holds.</summary>
    public bool ShowsMemberSearch => Detail is { } detail && (detail.MemberPage.Total > detail.MemberPage.Limit || detail.MemberPage.Query.Length > 0);

    private void Raise() => Changed?.Invoke();

    // ---- The list ----

    /// <summary>The page comes on screen: its first reading, and again while there is no list. It keeps its place otherwise.</summary>
    public Task ArrivedAsync() => Catalog is null && !listRunning ? AskAsync(0, "", new LearningFilter(), keep: false) : listTask;

    /// <summary>Refresh: the list on screen again with its search and filters. The open group stays as it is; Reload Group reads that.</summary>
    public Task RefreshAsync()
    {
        var (offset, query, filter) = Wanted;
        return AskAsync(offset, query, filter, keep: true, person: true);
    }

    /// <summary>Return in the search box: the search as Go reads it, from the first page, with the filters asked last.</summary>
    public Task SearchAsync(string text)
    {
        var (_, _, filter) = Wanted;
        var query = LearningWords.SearchText(text);
        // A search Go would refuse is refused here with Go's own sentence (once it has said it), and is never sent.
        if (Catalog?.Rules is { } rules && !LearningWords.SearchIsValid(query, rules))
        {
            ListError = rules.SearchInvalid;
            ListEvent++;
            Raise();
            return listTask;
        }
        return AskAsync(0, query, filter, keep: true, person: true);
    }

    /// <summary>A filter chosen: its first page, with the search asked last. Nothing is asked when it is what was asked.</summary>
    public Task FilterAsync(LearningFilter next)
    {
        var (_, query, filter) = Wanted;
        return next == filter ? listTask : AskAsync(0, query, next, keep: true, person: true);
    }

    /// <summary>Previous (-1) and Next (+1). A step asked while the page before it is still being read is not taken: the person has not seen that page yet.</summary>
    public Task StepAsync(int direction)
    {
        if (listRunning) return listTask;
        var (offset, query, filter) = Wanted;
        return AskAsync(Math.Max(0, offset + (direction * (Catalog?.Limit ?? LearningReader.PageSize))), query, filter, keep: false, person: true);
    }

    private Task AskAsync(int offset, string query, LearningFilter filter, bool keep, bool person = false, ReadAfter after = ReadAfter.No)
    {
        // The list is not replaced under a change that is being made, as on the Mac; the controls are off then.
        if (Changing) return listTask;
        var request = new ListRequest(offset, query, filter, keep, selectGeneration, person, after);
        asked = request;
        if (listRunning)
        {
            // The newest request waits for the read on its way, and only the newest is kept: that read's answer is dropped.
            queued = request;
            Raise();
            return listTask;
        }
        listRunning = true;
        listTask = ListLoopAsync(request);
        return listTask;
    }

    // The read is over before what the page shows is told, so the state the page draws from (what is in flight) is never the state from before the answer.
    private async Task ListLoopAsync(ListRequest first)
    {
        try
        {
            await ReadListAsync(first);
        }
        catch
        {
            // Whatever was not expected goes on to whoever awaits this (the page ends the app visibly), and the next read is not locked out by it.
            listRunning = false;
            Loading = false;
            throw;
        }
    }

    private async Task ReadListAsync(ListRequest first)
    {
        var request = first;
        while (true)
        {
            Loading = true;
            ListError = null;
            Reads++;
            Raise();
            LearningCatalog? answer = null;
            string? failure = null;
            try
            {
                answer = await backend.CatalogAsync(request.Offset, request.Query, request.Filter, CancellationToken.None);
            }
            catch (Exception error) when (error is ClientException or ContractException or IOException or UnauthorizedAccessException)
            {
                failure = error.Message;
            }
            Loading = false;
            if (queued is { } newer)
            {
                // An answer that is not for the newest request is dropped; the newest is read next.
                queued = null;
                request = newer;
                continue;
            }
            listRunning = false;
            Arrived(request, answer, failure);
            return;
        }
    }

    private void Arrived(ListRequest request, LearningCatalog? answer, string? failure)
    {
        // What was asked is, from here on, the page on screen: steps count from it, also when this read failed.
        asked = null;
        string? open = null;
        var opens = false;
        if (answer is not null)
        {
            // A group opened while this read ran stays open. A list that is read again (Refresh) leaves the group open or closed as the person has it; a first list or
            // a page opens one, and so does a new search or filter when none is open, as on the Mac.
            var newAsk = request.Query != Submitted || request.Filter != Filter;
            // Nothing opens or closes while a change runs, or for the read that only shows what a change did: the group on screen is the one the change is about.
            opens = request.After == ReadAfter.No && (!request.Keep || Catalog is null || (newAsk && Selected is null)) && selectGeneration == request.Generation;
            open = answer.Profiles.FirstOrDefault()?.Id;
            Catalog = answer;
            Submitted = request.Query;
            Filter = request.Filter;
            if (request.Person) ListAnswered++;
        }
        else
        {
            // After a change that was applied, the list is "saved, but could not refresh".
            ListError = Words.Fill(request.After == ReadAfter.Applied ? LearningWords.RefreshFailed : LearningWords.LoadFailed, failure ?? "");
            ListEvent++;
        }
        Raise();
        if (!opens) return;
        // A wide window shows the first group beside the list, as the Mac does; a narrow one would cover the list with it.
        if (open is not null && !Narrow) Observe(OpenAsync(open, automatic: true));
        else ClearSelection();
    }

    /// <summary>Raised when a read ends in an error nobody expected (not Go's refusal, which is a sentence); the page ends the app visibly, as it does for any other.</summary>
    public event Action<Exception>? Faulted;

    // A group the page opens by itself is read on its own, and the list read that opened it does not wait for it; what it ends in is still not lost.
    // Started on the page's thread, the report comes back to it.
    private async void Observe(Task task)
    {
        try
        {
            await task;
        }
        catch (Exception error)
        {
            Faulted?.Invoke(error);
        }
    }

    // ---- A group ----

    /// <summary>Shows this group, as a job's link asks (the Mac's <c>show(.learning, profileID:)</c>): the list is read first when there is none.</summary>
    public Task ShowAsync(string id)
    {
        return Task.WhenAll(ArrivedAsync(), OpenAsync(id, automatic: false));
    }

    /// <summary>Opens a group beside the list and reads it. The newest selection waits for a read on its way, and an answer for an earlier one is dropped.</summary>
    public Task OpenAsync(string id, bool automatic = false)
    {
        // A group asked for while a change is being made is not opened, and says so.
        if (Changing && Selected != id)
        {
            Tell(null, LearningWords.OpenWhenDone, refusal: true);
            return groupTask;
        }
        if (Selected == id && (Detail?.Profile.Id == id || GroupLoading))
        {
            // The same group again: it stays as it is, and the person has now chosen it.
            if (!automatic) Automatic = false;
            Raise();
            return groupTask;
        }
        CancelMemberRead();
        MemberQuery = "";
        selectGeneration++;
        Selected = id;
        Automatic = automatic;
        Detail = null;
        GroupError = null;
        ClearDraft();
        UngroupedFrom = null;
        // The person choosing another group takes away what the last change said; the page choosing one does not.
        if (!automatic) Outcome = null;
        return ReadGroupAsync();
    }

    /// <summary>Reload Group: the open group read again. It stays on screen while it is read.</summary>
    public Task ReloadGroupAsync()
    {
        if (Changing) return groupTask;
        if (Selected is null) return RefreshAsync();
        CancelMemberRead();
        selectGeneration++;
        GroupError = null;
        // Reload Group discards what was typed, and takes what the last change said away once the group has been read again: that read is how the person checks a change
        // that could not be confirmed. If it fails, the sentence stays.
        return ReadGroupAsync(reload: true);
    }

    private Task ReadGroupAsync(bool reload = false)
    {
        var request = new GroupRequest(Selected!, selectGeneration, reload ? OutcomeEvent : null);
        GroupLoading = true;
        if (groupRunning)
        {
            queuedGroup = request;
            Raise();
            return groupTask;
        }
        groupRunning = true;
        groupTask = GroupLoopAsync(request);
        return groupTask;
    }

    private async Task GroupLoopAsync(GroupRequest first)
    {
        try
        {
            await ReadGroupLoopAsync(first);
        }
        catch
        {
            groupRunning = false;
            GroupLoading = false;
            Raise();
            throw;
        }
    }

    private async Task ReadGroupLoopAsync(GroupRequest first)
    {
        var request = first;
        while (true)
        {
            Raise();
            LearningDetail? answer = null;
            string? failure = null;
            try
            {
                answer = await backend.DetailAsync(request.Id, null, CancellationToken.None);
            }
            catch (Exception error) when (error is ClientException or ContractException or IOException or UnauthorizedAccessException)
            {
                failure = error.Message;
            }
            if (queuedGroup is { } newer)
            {
                queuedGroup = null;
                request = newer;
                continue;
            }
            groupRunning = false;
            GroupArrived(request, answer, failure);
            return;
        }
    }

    private void GroupArrived(GroupRequest request, LearningDetail? answer, string? failure)
    {
        GroupLoading = false;
        // An answer for a group that is no longer the one asked for is dropped; so is a failure.
        if (request.Generation == selectGeneration && Selected == request.Id)
        {
            if (answer is not null)
            {
                Detail = answer;
                MemberQuery = answer.MemberPage.Query;
                GroupError = null;
                RestoreDraft(answer);
                // A refusal said while this read was on its way is newer than the read and stays.
                if (request.ClearsOutcome == OutcomeEvent) Outcome = null;
            }
            else
            {
                GroupError = Words.Fill(LearningWords.GroupFailed, failure ?? "");
                GroupEvent++;
            }
        }
        Raise();
    }

    /// <summary>Closes the group beside the list.</summary>
    public void Close()
    {
        if (Changing) return;
        CancelMemberRead();
        Outcome = null;
        ClearSelection();
    }

    private void ClearSelection()
    {
        if (Selected is null && Detail is null && !GroupLoading) return;
        selectGeneration++;
        queuedGroup = null;
        Selected = null;
        Detail = null;
        GroupLoading = false;
        GroupError = null;
        Automatic = false;
        UngroupedFrom = null;
        ClearDraft();
        Raise();
    }

    /// <summary>The window's width as the page lays out: a group the page opened by itself gives the list back when the window turns narrow; one the person chose stays.</summary>
    public void SetNarrow(bool narrow)
    {
        if (Narrow == narrow) return;
        Narrow = narrow;
        if (narrow && Automatic && !Changing) ClearSelection();
        else Raise();
    }

    // ---- Changes ----

    /// <summary>
    /// What each button that acts on the page may do, from the state as it is now and nowhere else, so it is right whatever order answers arrived in: a change needs a group
    /// that is on screen and no read or change on its way (the Mac's <c>canSave</c>); the selection is not touched while the list is read or a change runs; a merge needs the
    /// selection and nothing on its way.
    /// </summary>
    public LearningGates Gates => new(
        CanChange: Detail is not null && !Changing && !InFlight,
        CanPick: !listRunning && !Changing,
        CanMerge: !InFlight && !Changing && !Merge.IsEmpty,
        CanClear: !Changing,
        CanReload: !Changing && Selected is not null);

    private void Tell(string? group, string text, bool refusal)
    {
        Outcome = new LearningOutcome(group, text, refusal);
        OutcomeEvent++;
        Raise();
    }

    /// <summary>The person closes what the last change said.</summary>
    public void DismissOutcome()
    {
        if (Outcome is null) return;
        Outcome = null;
        Raise();
    }

    private void ClearDraft()
    {
        Draft = new LearningDraft("", "", "", Draft.Unit);
        DraftEvent++;
    }

    private void RestoreDraft(LearningDetail detail)
    {
        Draft = LearningChange.DraftOf(detail, Draft.Unit, Sign);
        DraftEvent++;
    }

    /// <summary>The fields as the person typed them. A group with a correction typed is one the person chose, so a narrow window keeps it.</summary>
    public void SetDraft(string label, string memory, string cpu)
    {
        Draft = new LearningDraft(label, memory, cpu, Draft.Unit);
        if (HasUnsavedCorrections) Automatic = false;
    }

    /// <summary>The unit of the memory minimum: the number is converted, an untouched one from Go's exact number, and text that is no number is left as it is.</summary>
    public void SetUnit(MemoryUnit unit)
    {
        if (unit == Draft.Unit) return;
        var memory = Detail is { } detail ? LearningNumbers.SwitchUnit(detail.Profile, Draft.Memory, Draft.Unit, unit, Sign) : null;
        Draft = Draft with { Unit = unit, Memory = memory ?? Draft.Memory };
        DraftEvent++;
        Raise();
    }

    /// <summary>Adds the group or workload to the merge selection, or takes it out; Go's sentence says why one cannot be added.</summary>
    public void ToggleMerge(LearningItem item)
    {
        if (!Gates.CanPick || Rules is not { } rules) return;
        if (Merge.Toggle(item, rules) is { } refusal) Tell(null, refusal, refusal: true);
        else Raise();
    }

    /// <summary>
    /// Adds a workload of the open group to the merge selection, or takes it out. The item and its revision are those of the group on screen at this moment, never a
    /// revision from when the row was drawn: Go refuses a selection from another revision, and a row that outlives a change must not carry the old one.
    /// </summary>
    public void ToggleWorkload(string family)
    {
        if (Detail is not { } detail || detail.Members.FirstOrDefault(m => m.Family == family) is not { } member) return;
        ToggleMerge(LearningItem.Workload(member.Family, member.Label, detail.Profile.Id, detail.Revision));
    }

    /// <summary>The group on screen and its workload, as they are now, for a question about splitting it out; null when the workload is not there.</summary>
    public (LearningDetail Detail, LearningMember Member)? SplitCandidate(string family) =>
        Detail is { } detail && detail.Members.FirstOrDefault(m => m.Family == family) is { } member ? (detail, member) : null;

    public void ClearMerge()
    {
        if (!Gates.CanClear) return;
        Merge.Clear();
        Raise();
    }

    // What every confirmed question does first: say why it cannot be sent, instead of closing and doing nothing. The refusal is shown with its group, which stays when the window narrows.
    private bool Refuse(string? text)
    {
        if (text is null) return false;
        Automatic = false;
        Tell(Selected, text, refusal: true);
        return true;
    }

    /// <summary>The merge the person confirmed: the selection as it was reviewed, into the group chosen to keep. It sends, or says why not.</summary>
    public Task ConfirmMergeAsync(string target, IReadOnlyList<LearningItem> reviewed)
    {
        if (Rules is not { } rules || Changing || InFlight) return Said(LearningWords.Busy);
        if (!reviewed.SequenceEqual(Merge.Items)) return Said(rules.SelectionChanged);
        if (HasUnsavedCorrections) return Said(rules.DraftUnsaved);
        var (change, refusal) = LearningChange.Merge(Merge, target, rules);
        return change is null ? Said(refusal!) : RunAsync(change);
    }

    /// <summary>The split the person confirmed, for the group and revision the question was asked on.</summary>
    public Task ConfirmSplitAsync(string family, string sourceId, int revision)
    {
        if (!Gates.CanChange || Detail is not { } detail) return Said(LearningWords.Busy);
        if (Selected != sourceId || detail.Revision != revision || LearningChange.SplitOut(detail, family) is not { } change) return Said(detail.Rules.WorkloadChanged);
        return RunAsync(change);
    }

    /// <summary>The reset the person confirmed, for the group and revision the question was asked on.</summary>
    public Task ConfirmResetAsync(string sourceId, int revision)
    {
        if (!Gates.CanChange || Detail is not { } detail) return Said(LearningWords.Busy);
        return Selected != sourceId || detail.Revision != revision ? Said(detail.Rules.WorkloadChanged) : RunAsync(LearningChange.ResetOf(detail));
    }

    /// <summary>Save Corrections: the fields as Go takes them, or Go's sentence for what is wrong with one, which is never sent.</summary>
    public Task SaveAsync()
    {
        if (!Gates.CanChange || Detail is not { } detail) return Said(LearningWords.Busy);
        var (change, refusal) = LearningChange.EditOf(detail, Draft, Sign);
        return change is null ? Said(refusal!) : RunAsync(change);
    }

    /// <summary>Pins a parameter as significant or ignored, or clears the pin with null.</summary>
    public Task PinAsync(string feature, LearningPin? pin)
    {
        if (!Gates.CanChange || Detail is not { } detail) return Said(LearningWords.Busy);
        return LearningChange.PinOf(detail, feature, pin) is { } change ? RunAsync(change) : Said(detail.Rules.WorkloadChanged);
    }

    private Task Said(string text)
    {
        _ = Refuse(text);
        return Task.CompletedTask;
    }

    /// <summary>
    /// Sends one change with the revision of the group the person was looking at, and shows what Go answered where the person is looking: its sentence, or its refusal in its own
    /// words with what to do. Nothing that is read meanwhile replaces it, and a read of the list afterwards only shows what the change did.
    /// </summary>
    private async Task RunAsync(LearningChange change)
    {
        var original = Selected;
        var generation = selectGeneration;
        var from = Detail is { } before ? (before.Profile.Id, before.Profile.Label) : default((string, string)?);
        CancelMemberRead();
        // A change is the person's own: a group the page opened by itself is theirs from here on, so narrowing the window never closes it over the answer.
        Automatic = false;
        Changing = true;
        Outcome = null;
        Raise();
        LearningDetail? answer = null;
        string? failure = null;
        try
        {
            answer = await backend.ChangeAsync(change, CancellationToken.None);
            if (!change.Accepts(answer))
            {
                answer = null;
                failure = LearningBackend.OtherWorkload;
            }
        }
        catch (Exception error) when (error is ClientException or ContractException or IOException or UnauthorizedAccessException)
        {
            failure = error.Message;
        }
        Changing = false;
        if (answer is null)
        {
            Tell(original, Words.Fill(LearningWords.ConfirmFailed, failure ?? ""), refusal: true);
            // The change may have been applied (the answer never came): the list is read again, without saying it was saved.
            var (shownOffset, shownQuery, shownFilter) = Wanted;
            Observe(AskAsync(shownOffset, shownQuery, shownFilter, keep: true, after: ReadAfter.Unconfirmed));
            return;
        }
        Merge.Clear();
        // The group on screen is the one the change is about unless the person went elsewhere meanwhile.
        if (Selected == original && selectGeneration == generation)
        {
            if (change.MovesSelection)
            {
                selectGeneration++;
                Selected = answer.Profile.Id;
            }
            Detail = answer;
            MemberQuery = answer.MemberPage.Query;
            GroupError = null;
            Automatic = false;
            RestoreDraft(answer);
            // The way back to the group a workload was split out of stays until the group is left; a merge ends it.
            if (change.Operation == "split") UngroupedFrom = from;
            else if (change.Operation == "combine") UngroupedFrom = null;
        }
        Tell(answer.Profile.Id, answer.Message ?? "", refusal: false);
        // The list is read again to show what the change did; it opens and closes nothing.
        var (offset, query, filter) = Wanted;
        Observe(AskAsync(offset, query, filter, keep: true, after: ReadAfter.Applied));
    }

    // ---- The open group's workloads ----

    private void CancelMemberRead()
    {
        memberGeneration++;
        MemberError = null;
        MembersLoading = false;
    }

    /// <summary>
    /// A search or a page among the open group's workloads. Not sent while another read runs (the Mac does the same), and a search Go would refuse is refused here with
    /// Go's sentence. The answer must be for this group, at the revision the person was looking at, and for the page asked.
    /// </summary>
    public async Task MembersAsync(string text, int offset)
    {
        if (Detail is not { } detail || MembersLoading || listRunning || groupRunning || Changing) return;
        var query = LearningWords.SearchText(text);
        offset = Math.Max(0, offset);
        if (!LearningWords.SearchIsValid(query, detail.Rules))
        {
            MemberError = detail.Rules.SearchInvalid;
            MemberEvent++;
            Raise();
            return;
        }
        CancelMemberRead();
        var generation = memberGeneration;
        string sourceId = detail.Profile.Id;
        var revision = detail.Revision;
        MembersLoading = true;
        Raise();
        LearningDetail? next = null;
        string? failure = null;
        try
        {
            next = await backend.DetailAsync(sourceId, (query, offset), CancellationToken.None);
            if (next.Profile.Id != sourceId || next.Revision != revision) failure = LearningWords.MembersChanged;
            else if (next.MemberPage.Offset != offset || next.MemberPage.Query != query) failure = LearningWords.MembersWrongPage;
        }
        catch (Exception error) when (error is ClientException or ContractException or IOException or UnauthorizedAccessException)
        {
            failure = error.Message;
        }
        // An answer for a search that was superseded, or for a group that is no longer open, is dropped.
        if (memberGeneration != generation || Selected != sourceId) return;
        MembersLoading = false;
        if (failure is null && next is not null)
        {
            Detail = next;
            MemberQuery = query;
        }
        else
        {
            MemberError = failure;
            MemberEvent++;
        }
        Raise();
    }

}

/// <summary>What the last change said: its result or Go's refusal, and the group it belongs to (null for none), shown only while that group is on screen.</summary>
public sealed record LearningOutcome(string? Group, string Text, bool Refusal);

/// <summary>What each control that acts on the page may do now.</summary>
public sealed record LearningGates(bool CanChange, bool CanPick, bool CanMerge, bool CanClear, bool CanReload);

/// <summary>What a read of the list that follows a change is for: nothing, showing what an applied change did, or checking a change whose answer never came.</summary>
public enum ReadAfter { No, Applied, Unconfirmed }
