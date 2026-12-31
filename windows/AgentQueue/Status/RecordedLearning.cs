using System.Text.Json.Nodes;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;

namespace AgentQueue.Status;

/// <summary>
/// Learning for the screenshots and the launch check: the groups are Go's own catalog (<c>learning-catalog.json</c>) and the group is Go's own detail
/// (<c>learning-detail.json</c>), both written by <c>TestLearningContractGolden</c> and never edited. Nothing is asked of Go and nothing changes. This stands in for Go's own
/// search, filters and paging over the recorded groups so the page can be driven through them; it decides nothing the page shows (the words, the confidence and the
/// estimate are the recorded ones), and every answer is read by the same strict reader as a live one. What the page asked is recorded exactly as the controller would have
/// received it.
/// </summary>
internal sealed class RecordedLearning(string catalogPath, string detailPath) : ILearningBackend
{
    private static readonly string[] Searched = ["label", "project", "tool", "operation"];
    private readonly object gate = new();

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

    /// <summary>The next read waits for this to be completed, and the next one that is asked then goes through: the launch check holds a read open to prove what the page does meanwhile.</summary>
    public TaskCompletionSource? HoldNext { get; set; }

    /// <summary>Whether the next read of the list, and of a group, fails with this sentence.</summary>
    public string? FailNextList { get; set; }

    public string? FailNextGroup { get; set; }

    private static JsonObject Read(string path) => JsonNode.Parse(File.ReadAllText(path))!.AsObject();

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
        var catalog = Read(catalogPath);
        if (FirstGroupLabel is { } name) catalog["profiles"]!.AsArray()[0]!["label"] = name;
        var groups = catalog["profiles"]!.AsArray().Select(g => g!.AsObject()).Where(g => Matches(g, query, filter)).ToList();
        catalog["total"] = groups.Count;
        catalog["offset"] = Math.Max(0, offset);
        catalog["limit"] = PageSize;
        catalog["profiles"] = new JsonArray([.. groups.Skip(Math.Max(0, offset)).Take(PageSize).Select(g => (JsonNode)g.DeepClone())]);
        return LearningReader.Catalog(catalog.ToJsonString());
    }

    private static bool Matches(JsonObject group, string query, LearningFilter filter) =>
        (filter.Project is null || (string?)group["project"] == filter.Project)
        && (filter.Tool is null || (string?)group["tool"] == filter.Tool)
        && (filter.Confidence is null || (string?)group["confidence"] == filter.Confidence)
        && (!filter.Significant || group["significantFeatures"]!.AsArray().Count > 0)
        && (query.Length == 0 || Searched.Any(key => ((string?)group[key] ?? "").Contains(query, StringComparison.OrdinalIgnoreCase)));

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
        var detail = Read(detailPath);
        // The recorded group is one; any other group of the recorded catalog is that detail under its own name and numbers.
        var recorded = detail["profile"]!.AsObject();
        if ((string?)recorded["id"] != id)
        {
            var other = Read(catalogPath)["profiles"]!.AsArray().Select(g => g!.AsObject()).FirstOrDefault(g => (string?)g["id"] == id)
                ?? throw new ClientException("The recorded queue has no such learned workload.");
            detail["profile"] = other.DeepClone();
        }
        if (FirstGroupLabel is { } name && (string?)detail["profile"]!["id"] == (string?)Read(catalogPath)["profiles"]!.AsArray()[0]!["id"]) detail["profile"]!["label"] = name;
        if (members is not null || MemberLimit is not null)
        {
            var (query, offset) = members ?? ("", 0);
            var all = detail["members"]!.AsArray().Select(m => m!.AsObject()).Where(m => query.Length == 0 || ((string?)m["label"] ?? "").Contains(query, StringComparison.OrdinalIgnoreCase)).ToList();
            var limit = MemberLimit ?? (int)detail["memberPage"]!["limit"]!;
            detail["members"] = new JsonArray([.. all.Skip(Math.Max(0, offset)).Take(limit).Select(m => (JsonNode)m.DeepClone())]);
            detail["memberPage"] = new JsonObject { ["limit"] = limit, ["offset"] = Math.Max(0, offset), ["query"] = query, ["total"] = all.Count };
            detail["truncated"]!["members"] = all.Count > limit;
        }
        return LearningReader.Detail(detail.ToJsonString());
    }
}
