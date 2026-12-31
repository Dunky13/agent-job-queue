using System.Globalization;

namespace AgentQueue.Core.Shell;

/// <summary>
/// The job detail's words as the Mac writes them. <c>native/tests/fixtures/ui-copy.json</c> (<c>queueRows.detail</c>) is the shared
/// record; the tests compare these against it.
/// </summary>
public static class DetailWords
{
    public const string Project = "Project", Branch = "Branch", Directory = "Directory", Executable = "Executable", Command = "Command", Phase = "Phase",
        Submitted = "Submitted", Started = "Started", Finished = "Finished", Prediction = "Prediction", ExpectedDuration = "Expected duration",
        MeasuredUsage = "Measured usage", CpuCost = "CPU cost", Admission = "Admission", Learning = "Learning", Resources = "Resources";

    /// <summary>The labels in the order the detail may show them.</summary>
    public static readonly IReadOnlyList<string> Labels = [Project, Branch, Directory, Executable, Command, Phase, Submitted, Started, Finished, Prediction,
        ExpectedDuration, MeasuredUsage, CpuCost, Admission, Learning, Resources];

    public const string Done = "Done", Refresh = "Refresh", OpenLog = RowWords.OpenLog, Output = "Output", Tail = "Latest 64 KB",
        NotProvided = "Not provided", NoMeasurements = "No measurements available.", NoResources = "No measurements or predictions available.",
        Loading = "Loading output…", NoLog = "This job has no output log.", Cut = "[Showing the latest 64 KB]", NoOutput = "No output yet.";

    public static string Heading(int id, string statusWord) => $"Job #{id.ToString(CultureInfo.InvariantCulture)} · {statusWord}";

    public static string CannotRead(string reason) => $"Cannot read output: {reason}";
}
