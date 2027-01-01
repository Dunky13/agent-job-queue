using System.Globalization;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>The badge on Queue in the navigation: running plus waiting jobs (the Mac's), and the name a screen reader gets for the item with it.</summary>
public static class QueueBadge
{
    public static int Count(Snapshot? snapshot) => snapshot is null ? 0 : snapshot.Queue.Running + snapshot.Queue.Waiting;

    public static string Name(string page, Snapshot? snapshot) => Count(snapshot) == 0
        ? page
        : string.Create(CultureInfo.InvariantCulture, $"{page}, {snapshot!.Queue.Running} running, {snapshot.Queue.Waiting} waiting");
}
