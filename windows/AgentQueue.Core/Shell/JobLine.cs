using System.Globalization;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>One piece of a job row's detail line: its words, the tone it takes (none is secondary text), whether it is the ticking elapsed time, and the tip on it.</summary>
public readonly record struct LinePart(string Text, Tone? Tone, bool Elapsed = false, string? Help = null);

/// <summary>
/// What a job row says under its name, and how it reads aloud (<c>JobRowContent</c> on the Mac): for a running job its
/// elapsed time and memory against the estimate, for a waiting job why it waits, for a finished one the outcome, how long
/// it ran and when it ended.
/// </summary>
public static class JobLine
{
    public static List<LinePart> Parts(Job job, DateTimeOffset now, CultureInfo culture)
    {
        var parts = new List<LinePart>();
        var prediction = job.Resources?.Prediction;
        void Plain(string text) => parts.Add(new LinePart(text, null));
        void Word() => parts.Add(new LinePart(job.StatusWord, job.Tone));
        switch (job.List)
        {
            case JobList.Running:
                // Go decides whether the line names the status (not for a plain running job) and whether the elapsed time has passed its estimate.
                var showWord = job.StatusInLine;
                if (showWord) Word();
                if (Words.TryMoment(job.StartedAt) is { } began)
                {
                    if (showWord) Plain("·");
                    var elapsed = Math.Max(0, (now - began).TotalSeconds);
                    if (prediction?.DurationSeconds is { } expected && job.ElapsedTone != Tone.Neutral)
                        parts.Add(new LinePart($"{Words.Duration(elapsed)}, over ~{Words.Duration(expected)}", job.ElapsedTone, Elapsed: true, Help: $"Running longer than its ~{Words.Duration(expected)} estimate"));
                    else
                        parts.Add(new LinePart(Words.Duration(elapsed) + (prediction?.DurationSeconds is { } of ? $" of ~{Words.Duration(of)}" : ""), null, Elapsed: true));
                }
                if (job.Resources?.Observed is { } observed)
                {
                    if (showWord || job.StartedAt is not null) Plain("·");
                    Plain(Words.Gibibytes(observed.MemoryBytes, culture) + (prediction is null ? "" : $" of est. {Words.Gibibytes(prediction.MemoryBytes, culture)}"));
                }
                break;
            case JobList.Waiting:
                Word();
                Plain(job.WaitInline ? job.WaitDetail : "· " + job.WaitDetail);
                if (prediction is not null) Plain($"· est. {Words.Gibibytes(prediction.MemoryBytes, culture)}");
                break;
            default:
                Word();
                if (Words.TryMoment(job.StartedAt) is { } from && Words.TryMoment(job.FinishedAt) is { } to) Plain($"· ran {Words.Duration(Math.Max(0, (to - from).TotalSeconds))}");
                if (Words.TryMoment(job.FinishedAt) is { } at) Plain("· " + Words.FinishedAt(at, now.LocalDateTime, culture));
                break;
        }
        return parts;
    }

    /// <summary>
    /// The row's accessible name, as the Mac's row reads when its text is combined: the position of a waiting job, the name,
    /// the status word where the line leaves it out (a plain running job), the line, then the tags. The ticking elapsed time is
    /// left out, so the name does not change every second under a screen reader's cursor.
    /// </summary>
    public static string AccessibleName(Job job, DateTimeOffset now, CultureInfo culture)
    {
        var words = new List<string>();
        if (job is { List: JobList.Waiting, QueuePosition: { } position }) words.Add(RowWords.Position(position));
        words.Add(job.Title);
        if (!job.StatusInLine) words.Add(job.StatusWord);
        // The separators between segments are for the eye; a screen reader pauses at each comma already.
        words.AddRange(Parts(job, now, culture).Where(p => !p.Elapsed).Select(p => p.Text.TrimStart('·', ' ')).Where(t => t.Length > 0));
        words.AddRange(job.Tags.Select(t => t.Text));
        return string.Join(", ", words);
    }
}
