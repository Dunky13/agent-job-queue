using System.Text.Json.Nodes;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Status;

/// <summary>
/// Learning for the screenshots and the launch check: the groups are Go's own catalog (<c>learning-catalog.json</c>) and the group is Go's own detail
/// (<c>learning-detail.json</c>), both written by <c>TestLearningContractGolden</c> and never edited. Nothing is asked of Go and nothing real changes. This stands in for Go's own
/// search, filters, paging and corrections over the recorded groups so the page can be driven through them: a change is applied to a copy kept in memory with the revision
/// after it, and refused as Go refuses a stale one. It decides nothing the page shows (the words, the confidence and the estimate are the recorded ones, and a change's sentence
/// is Go's own wording of it), and every answer is read by the same strict reader as a live one. What the page asked is recorded exactly as the controller would have received it.
/// </summary>
internal sealed class RecordedLearning(string catalogPath, string detailPath) : ILearningBackend
{
    private string detailFile = detailPath;
    private static readonly string[] Searched = ["label", "project", "tool", "operation"];
    private readonly object gate = new();
    private JsonObject? catalogState;
    private readonly Dictionary<string, JsonObject> groups = [];
    private int splits;

    /// <summary>The groups to a page: the recorded catalog is short, so a run that wants to page sets it smaller than Go's fifty.</summary>
    public int PageSize { get; set; } = LearningReader.PageSize;

    /// <summary>Every read the page asked for, in order, as the arguments the controller would have received.</summary>
    public List<string> Requests { get; } = [];

    /// <summary>The workloads of a group to a page, when a run wants fewer than the recorded group's; and a name for the first recorded group, so the page can be shown a name that is text and not markup.</summary>
    public int? MemberLimit { get; set; }

    public string? FirstGroupLabel { get; set; }

    /// <summary>How many reads of the list and of a group were asked.</summary>
    public int ListReads { get; private set; }

    public int GroupReads { get; private set; }

    /// <summary>The learning revision the recorded groups are at: a change carries the one it was made on, and moves it.</summary>
    public int Revision { get; private set; } = -1;

    /// <summary>Each change the page sent, as the controller would have received it (the operation, the group it names and its body on standard input).</summary>
    public List<(string Operation, string Id, string Payload)> Changes { get; } = [];

    /// <summary>The next read waits for this to be completed, and the next one that is asked then goes through: the launch check holds a read open to prove what the page does meanwhile.</summary>
    public TaskCompletionSource? HoldNext { get; set; }

    /// <summary>The next change waits for this, and the next change after it goes through.</summary>
    public TaskCompletionSource? HoldChange { get; set; }

    /// <summary>Whether the next read of the list, a group or a change fails with this sentence.</summary>
    public string? FailNextList { get; set; }

    public string? FailNextGroup { get; set; }

    public string? FailNextChange { get; set; }

    private static JsonObject Read(string path) => JsonNode.Parse(File.ReadAllText(path))!.AsObject();

    private JsonObject Catalog()
    {
        catalogState ??= Read(catalogPath);
        if (Revision < 0) Revision = (int)catalogState["revision"]!;
        return catalogState;
    }

    private async Task Held()
    {
        TaskCompletionSource? held;
        lock (gate)
        {
            held = HoldNext;
            HoldNext = null;
        }
        if (held is not null) await held.Task.ConfigureAwait(false);
    }

    public async Task<LearningCatalog> CatalogAsync(int offset, string query, LearningFilter filter, CancellationToken cancellation)
    {
        lock (gate)
        {
            ListReads++;
            Requests.Add(string.Join(' ', QueueCommand.ProfilesList(offset, PageSize, query, filter).Arguments));
        }
        await Held().ConfigureAwait(false);
        if (FailNextList is { } failure)
        {
            FailNextList = null;
            throw new ClientException(failure);
        }
        var catalog = (JsonObject)Catalog().DeepClone();
        catalog["revision"] = Revision;
        if (FirstGroupLabel is { } name) catalog["profiles"]!.AsArray()[0]!["label"] = name;
        var matching = catalog["profiles"]!.AsArray().Select(g => g!.AsObject()).Where(g => Matches(g, query, filter)).ToList();
        catalog["total"] = matching.Count;
        catalog["offset"] = Math.Max(0, offset);
        catalog["limit"] = PageSize;
        catalog["profiles"] = new JsonArray([.. matching.Skip(Math.Max(0, offset)).Take(PageSize).Select(g => (JsonNode)g.DeepClone())]);
        return LearningReader.Catalog(catalog.ToJsonString());
    }

    private static bool Matches(JsonObject group, string query, LearningFilter filter) =>
        (filter.Project is null || (string?)group["project"] == filter.Project)
        && (filter.Tool is null || (string?)group["tool"] == filter.Tool)
        && (filter.Confidence is null || (string?)group["confidence"] == filter.Confidence)
        && (!filter.Significant || group["significantFeatures"]!.AsArray().Count > 0)
        && (query.Length == 0 || Searched.Any(key => ((string?)group[key] ?? "").Contains(query, StringComparison.OrdinalIgnoreCase)));

    // The recorded group is one; any other group of the recorded catalog is that detail under its own name and numbers.
    private JsonObject Group(string id)
    {
        if (groups.TryGetValue(id, out var known)) return known;
        var detail = Read(detailFile);
        if ((string?)detail["profile"]!["id"] != id)
        {
            var other = Catalog()["profiles"]!.AsArray().Select(g => g!.AsObject()).FirstOrDefault(g => (string?)g["id"] == id)
                ?? throw new ClientException("The recorded queue has no such learned workload.");
            detail["profile"] = other.DeepClone();
        }
        return groups[id] = detail;
    }

    public async Task<LearningDetail> DetailAsync(string id, (string Query, int Offset)? members, CancellationToken cancellation)
    {
        lock (gate)
        {
            GroupReads++;
            Requests.Add(string.Join(' ', QueueCommand.ProfilesShow(id, members).Arguments));
        }
        await Held().ConfigureAwait(false);
        if (FailNextGroup is { } failure)
        {
            FailNextGroup = null;
            throw new ClientException(failure);
        }
        _ = Catalog();
        return LearningReader.Detail(Answer(id, members ?? (MemberLimit is null ? null : ("", 0)), message: null).ToJsonString());
    }

    // One group as Go answers it: at the revision the recorded groups are at, and with the page of workloads asked for.
    private JsonObject Answer(string id, (string Query, int Offset)? members, string? message)
    {
        var detail = (JsonObject)Group(id).DeepClone();
        detail["revision"] = Revision;
        if (FirstGroupLabel is { } name && (string?)detail["profile"]!["id"] == (string?)Catalog()["profiles"]!.AsArray()[0]!["id"]) detail["profile"]!["label"] = name;
        if (members is { } page)
        {
            var all = detail["members"]!.AsArray().Select(m => m!.AsObject()).Where(m => page.Query.Length == 0 || ((string?)m["label"] ?? "").Contains(page.Query, StringComparison.OrdinalIgnoreCase)).ToList();
            var limit = MemberLimit ?? (int)detail["memberPage"]!["limit"]!;
            detail["members"] = new JsonArray([.. all.Skip(Math.Max(0, page.Offset)).Take(limit).Select(m => (JsonNode)m.DeepClone())]);
            detail["memberPage"] = new JsonObject { ["limit"] = limit, ["offset"] = Math.Max(0, page.Offset), ["query"] = page.Query, ["total"] = all.Count };
            detail["truncated"]!["members"] = all.Count > limit;
        }
        if (message is not null) detail["message"] = message;
        return detail;
    }

    private JsonObject CatalogProfile(string id) => Catalog()["profiles"]!.AsArray().Select(g => g!.AsObject()).First(g => (string?)g["id"] == id);

    // Both copies of a group's own numbers (its row and its detail) change together.
    private void Both(string id, Action<JsonObject> change)
    {
        // A group that is not in the list (one a link opened) has only its detail.
        if (Catalog()["profiles"]!.AsArray().Select(g => g!.AsObject()).FirstOrDefault(g => (string?)g["id"] == id) is { } row) change(row);
        change(Group(id)["profile"]!.AsObject());
    }

    /// <summary>Applies a change as Go does, over the recorded groups: stale revisions refused, the group after it answered with Go's own sentence for it.</summary>
    public async Task<LearningDetail> ChangeAsync(LearningChange change, CancellationToken cancellation)
    {
        lock (gate) Changes.Add((change.Operation, change.Id, change.Payload));
        TaskCompletionSource? held;
        lock (gate)
        {
            held = HoldChange;
            HoldChange = null;
        }
        if (held is not null) await held.Task.ConfigureAwait(false);
        if (FailNextChange is { } failure)
        {
            FailNextChange = null;
            throw new ClientException(failure);
        }
        _ = Catalog();
        var body = JsonNode.Parse(change.Payload)!.AsObject();
        if ((int)body["revision"]! != Revision) throw new ClientException("Learning changed since you opened it; refresh before saving");
        var id = change.Id;
        string message;
        switch (change.Operation)
        {
            case "edit":
                Both(id, p =>
                {
                    p["label"] = body["label"]!.DeepClone();
                    p["memoryFloorBytes"] = body["memoryFloorBytes"]?.DeepClone();
                    p["cpuFloorCores"] = body["cpuFloorCores"]?.DeepClone();
                });
                message = "Workload corrections saved.";
                break;
            case "reset":
                Both(id, p =>
                {
                    p["successCount"] = 0;
                    p["incompleteCount"] = 0;
                    p["peakMemoryBytes"] = 0;
                    p["peakCpuCores"] = 0;
                    p["lastRunAt"] = null;
                });
                Group(id)["runs"] = new JsonArray();
                message = "Measurements reset. Naming, grouping and minimum reservations are preserved.";
                break;
            case "significance":
            {
                var feature = (string)body["feature"]!;
                var pin = (string?)body["pin"];
                var found = Group(id)["significance"]!.AsArray().Select(s => s!.AsObject()).First(s => (string?)s["feature"] == feature);
                found["pinned"] = pin;
                found["significant"] = pin == "significant" || (pin is null && found["differences"]!.AsArray().Count > 0);
                message = pin is null ? "Pin cleared. Significance follows the measured runs again." : "Pin saved. Estimates follow it from the next job.";
                break;
            }
            case "split":
            {
                var family = (string)body["family"]!;
                var source = Group(id);
                var member = source["members"]!.AsArray().Select(m => m!.AsObject()).First(m => (string?)m["family"] == family);
                id = new string((char)('a' + (splits++ % 6)), 64);
                var created = (JsonObject)Catalog()["profiles"]!.AsArray()[0]!.DeepClone();
                created["id"] = id;
                created["label"] = (string)member["label"]!;
                created["memberCount"] = 1;
                Catalog()["profiles"]!.AsArray().Add(created);
                var detail = (JsonObject)source.DeepClone();
                detail["profile"] = created.DeepClone();
                detail["members"] = new JsonArray((JsonNode)member.DeepClone());
                detail["memberPage"]!["total"] = 1;
                groups[id] = detail;
                source["members"] = new JsonArray([.. source["members"]!.AsArray().Select(m => m!.AsObject()).Where(m => (string?)m["family"] != family).Select(m => (JsonNode)m.DeepClone())]);
                source["memberPage"]!["total"] = source["members"]!.AsArray().Count;
                Both(change.Id, p => p["memberCount"] = Math.Max(1, (int)p["memberCount"]! - 1));
                message = "Workload ungrouped. Its measurements are preserved and it stays out of automatic grouping.";
                break;
            }
            case "combine":
            {
                var absorbed = body["profileIds"]!.AsArray().Select(n => (string)n!).ToList();
                var added = absorbed.Sum(other => (int)CatalogProfile(other)["memberCount"]!) + body["families"]!.AsArray().Count;
                Both(id, p => p["memberCount"] = (int)p["memberCount"]! + added);
                foreach (var other in absorbed)
                {
                    var row = CatalogProfile(other);
                    Catalog()["profiles"]!.AsArray().Remove(row);
                    groups.Remove(other);
                }
                message = "Selected groups and workloads merged. History and minimum reservations are preserved.";
                break;
            }
            default:
                throw new ClientException($"The recorded queue does not know {change.Operation}.");
        }
        Revision++;
        return LearningReader.Detail(Answer(id, null, message).ToJsonString());
    }

    /// <summary>
    /// Shows the group Go recorded with parameters and more workloads than a page (<c>learning-significance.json</c>, beside the others) instead of the first recorded one,
    /// and answers its id. The groups already read are forgotten, as a controller that was restarted would.
    /// </summary>
    public string UseParameters()
    {
        detailFile = Path.Combine(Path.GetDirectoryName(detailFile)!, "learning-significance.json");
        groups.Clear();
        return (string)Read(detailFile)["profile"]!["id"]!;
    }

    /// <summary>How many groups the recorded catalog holds now, which the launch check reads after a merge.</summary>
    public int GroupCount => Catalog()["profiles"]!.AsArray().Count;
}
