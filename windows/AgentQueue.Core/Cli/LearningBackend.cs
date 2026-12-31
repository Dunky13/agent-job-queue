using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Cli;

/// <summary>
/// Where Learning gets Go's answers: the groups, one group, and (with the changes) the group after a change. The shell never reaches Go any other way, and a recorded
/// queue answers from Go's recorded answers.
/// </summary>
public interface ILearningBackend
{
    /// <summary>One page of groups from <paramref name="offset"/>, with the search and the filters.</summary>
    Task<LearningCatalog> CatalogAsync(int offset, string query, LearningFilter filter, CancellationToken cancellation);

    /// <summary>One group and, with <paramref name="members"/>, that page of its workloads.</summary>
    Task<LearningDetail> DetailAsync(string id, (string Query, int Offset)? members, CancellationToken cancellation);

    /// <summary>Sends one change with the revision it was made on, and reads Go's answer: the group after the change. A change made elsewhere since is refused by Go in its own words, never overwritten.</summary>
    Task<LearningDetail> ChangeAsync(LearningChange change, CancellationToken cancellation);
}

/// <summary>Learning over the controller: <c>profiles list</c> and <c>profiles show</c>, each answer read strictly.</summary>
public sealed class LearningBackend(QueueClient client) : ILearningBackend
{
    /// <summary>What a group answered for another group says, as the Mac says it.</summary>
    public const string OtherWorkload = "Controller returned a different workload. Reload before trying again.";

    public async Task<LearningCatalog> CatalogAsync(int offset, string query, LearningFilter filter, CancellationToken cancellation)
    {
        async Task<LearningCatalog> Read(int from) =>
            LearningReader.Catalog(await client.RunAsync(QueueCommand.ProfilesList(from, LearningReader.PageSize, query, filter), cancellation).ConfigureAwait(false));

        var page = await Read(offset).ConfigureAwait(false);
        // A merge can shrink the list below this page: the last page that exists is shown.
        return page.Total > 0 && page.Offset >= page.Total ? await Read((page.Total - 1) / LearningReader.PageSize * LearningReader.PageSize).ConfigureAwait(false) : page;
    }

    public async Task<LearningDetail> DetailAsync(string id, (string Query, int Offset)? members, CancellationToken cancellation)
    {
        var detail = LearningReader.Detail(await client.RunAsync(QueueCommand.ProfilesShow(id, members), cancellation).ConfigureAwait(false));
        // Go answers for the group asked for; an answer for another group is not shown as this one.
        return detail.Profile.Id == id ? detail : throw new ClientException(OtherWorkload);
    }

    public async Task<LearningDetail> ChangeAsync(LearningChange change, CancellationToken cancellation) =>
        LearningReader.Detail(await client.RunAsync(QueueCommand.ProfilesChange(change.Operation, change.Id, change.Payload), cancellation).ConfigureAwait(false));
}
