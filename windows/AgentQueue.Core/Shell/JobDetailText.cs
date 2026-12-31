using System.Globalization;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>One label and value line of the job detail.</summary>
public sealed record DetailRow(string Label, string Value);

/// <summary>
/// What the job detail says, in the Mac's order and words (<c>JobDetail</c>, <c>ResourcePrediction.summary</c> and its
/// neighbours in <c>QueueModels.swift</c>). The sentences about a job's resources are formatted from Go's numbers here
/// as they are on the Mac; the learning reference and every other word is Go's.
/// </summary>
public static class JobDetailText
{
    public const string NoValue = DetailWords.NotProvided;
    public const string NoOutputLog = DetailWords.NoLog;
    public const string LoadingOutput = DetailWords.Loading;

    public static IReadOnlyList<DetailRow> Rows(Job job, CultureInfo culture)
    {
        var rows = new List<DetailRow>
        {
            new(DetailWords.Project, job.Project),
            new(DetailWords.Branch, job.Branch),
            new(DetailWords.Directory, job.Directory),
            new(DetailWords.Executable, job.Executable),
            new(DetailWords.Command, job.Command ?? ""),
        };
        // The phase only when it says more than the status above.
        if (job.PhaseText.Length > 0) rows.Add(new(DetailWords.Phase, job.PhaseText));
        if (job.SubmittedAt is { } submitted) rows.Add(new(DetailWords.Submitted, Words.Timestamp(submitted, culture)));
        if (job.StartedAt is { } started) rows.Add(new(DetailWords.Started, Words.Timestamp(started, culture)));
        if (job.FinishedAt is { } finished) rows.Add(new(DetailWords.Finished, Words.Timestamp(finished, culture)));
        if (job.Resources is not { } resources)
        {
            rows.Add(new(DetailWords.Resources, DetailWords.NoResources));
            return rows;
        }
        rows.Add(new(DetailWords.Prediction, PredictionSummary(resources.Prediction, culture)));
        if (resources.Prediction.DurationSeconds is { } expected) rows.Add(new(DetailWords.ExpectedDuration, Words.Duration(expected)));
        rows.Add(new(DetailWords.MeasuredUsage, resources.Observed is { } measured ? ObservationSummary(measured, culture) : DetailWords.NoMeasurements));
        if (resources.Observed is { } observed)
        {
            rows.Add(new(DetailWords.CpuCost, $"{observed.CpuSeconds.ToString("0.0", culture)} CPU-seconds over {Words.Duration(observed.DurationSeconds)} ({Count(observed.Samples)} samples)"));
        }
        if (resources.Decision is { } decision) rows.Add(new(DetailWords.Admission, decision.Reason));
        return rows;
    }

    /// <summary>The value a row shows: an empty one reads "Not provided".</summary>
    public static string Shown(DetailRow row) => row.Value.Length == 0 ? NoValue : row.Value;

    public static string PredictionSummary(Prediction prediction, CultureInfo culture) =>
        $"Estimate {Words.Gibibytes(prediction.MemoryBytes, culture)} · {Words.Cores(prediction.CpuCores, culture)} · {prediction.Confidence} confidence ({Count(prediction.Samples)} runs, {prediction.Source})";

    public static string ObservationSummary(Observation observation, CultureInfo culture)
    {
        var coverage = observation.Complete ? "" : observation.Samples > 0 ? " · partial sample coverage" : " · collecting";
        return $"Memory {Words.Gibibytes(observation.MemoryBytes, culture)} · peak {Words.Gibibytes(observation.PeakMemoryBytes, culture)} · {Words.Cores(observation.CpuCores, culture)}{coverage}";
    }

    // The wire carries counts as numbers; the Mac prints them as integers.
    private static string Count(double value) => ((long)value).ToString(CultureInfo.InvariantCulture);
}
