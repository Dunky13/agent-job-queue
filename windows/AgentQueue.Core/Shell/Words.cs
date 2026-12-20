using System.Globalization;
using System.Text.RegularExpressions;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>
/// Number words the Mac formats in Swift (<c>durationText</c>, <c>resourceBytes</c>, the fold line). The strings
/// agree with <c>native/tests/fixtures/ui-copy.json</c>, which the tests read.
/// </summary>
public static partial class Words
{
    public static string Duration(double seconds)
    {
        var total = (long)Math.Round(seconds, MidpointRounding.AwayFromZero);
        long[] size = [86_400, 3_600, 60, 1];
        string[] units = ["d", "h", "m", "s"];
        var first = Array.FindIndex(size, s => total >= s);
        if (first < 0) return "0s";
        // The largest unit and the one after it, the smaller rounded to nearest (3875 s is "1h 5m"), as the
        // Mac's narrow units format with two units at most. A zero smaller unit is left out.
        var major = total / size[first];
        var remainder = total % size[first];
        if (first == size.Length - 1) return major + units[first];
        var minor = (long)Math.Round((double)remainder / size[first + 1], MidpointRounding.AwayFromZero);
        if (minor * size[first + 1] >= size[first]) { major++; minor = 0; }
        return minor == 0 ? major + units[first] : major + units[first] + " " + minor + units[first + 1];
    }

    public static string Gibibytes(double bytes) =>
        Math.Round(bytes / 1_073_741_824, 2, MidpointRounding.AwayFromZero).ToString("0.##", CultureInfo.InvariantCulture) + " GiB";

    public static string MoreWaiting(int count) => $"Show {count} more waiting";

    /// <summary>
    /// "finished 4:33 PM" for today and "finished Dec 18, 4:33 PM" for an earlier day, in the culture's own month-day
    /// order and clock. The date and the time are formatted apart: in a custom pattern a lone <c>t</c> is only the
    /// first letter of the AM/PM designator.
    /// </summary>
    public static string FinishedAt(DateTimeOffset finished, DateTime today, CultureInfo culture)
    {
        var local = finished.ToLocalTime();
        var time = local.ToString("t", culture);
        if (local.Date == today.Date) return "finished " + time;
        var monthDay = culture.DateTimeFormat.MonthDayPattern.Replace("MMMM", "MMM", StringComparison.Ordinal);
        return $"finished {local.ToString(monthDay, culture)}, {time}";
    }

    /// <summary>"2.5 CPU cores", "1 CPU core": at most one decimal, rounded away from zero, in the culture's own number format.</summary>
    public static string Cores(double value, CultureInfo culture)
    {
        var count = Math.Round(value, 1, MidpointRounding.AwayFromZero).ToString("0.#", culture);
        return $"{count} CPU {(count == "1" ? "core" : "cores")}";
    }

    /// <summary>
    /// A moment as the Mac's detail prints it (an abbreviated date, "at" and the time with seconds): "Dec 20, 2026 at 3:04:05 PM".
    /// A value that is not a moment is shown as it came.
    /// </summary>
    public static string Timestamp(string value, CultureInfo culture) =>
        TryMoment(value) is { } moment ? Abbreviated(moment.ToLocalTime(), "T", culture) : value;

    internal static DateTimeOffset? TryMoment(string? value) =>
        value is not null && DateTimeOffset.TryParse(value, CultureInfo.InvariantCulture, DateTimeStyles.None, out var moment) ? moment : null;

    // The culture's long date without the weekday and with the abbreviated month, then the time. The two are
    // formatted apart: in a custom pattern a lone t is only the first letter of the AM/PM designator.
    private static string Abbreviated(DateTimeOffset local, string timeFormat, CultureInfo culture)
    {
        var pattern = culture.DateTimeFormat.LongDatePattern.Replace("MMMM", "MMM", StringComparison.Ordinal);
        pattern = Weekday().Replace(pattern, "").Trim(' ', ',', '.');
        return $"{local.ToString(pattern, culture)} at {local.ToString(timeFormat, culture)}";
    }

    [GeneratedRegex(@"\s*[,.]?\s*d{3,4}\s*[,.]?\s*")]
    private static partial Regex Weekday();

    /// <summary>
    /// The drain notice's sentence, from the end time and Go's own "what draining does": "Draining until 4:33 PM. ...", "tomorrow
    /// 1:00 AM" for the next day and the date for a later one. An end that is not a moment is shown as reported, and an
    /// untrusted drain file shows its problem alone (<c>drainBanner</c> on the Mac).
    /// </summary>
    public static string DrainBanner(QueueSummary queue, DateTimeOffset now, CultureInfo culture)
    {
        if (queue.DrainError is { } problem) return problem;
        var effect = queue.Actions?.Drain.Effect ?? "";
        if (TryMoment(queue.DrainUntil) is not { } until) return $"Draining until {queue.DrainUntil ?? "an unknown time"}. {effect}";
        var local = until.ToLocalTime();
        var today = now.ToLocalTime().Date;
        var time = local.ToString("t", culture);
        var end = local.Date == today ? time
            : local.Date == today.AddDays(1) ? $"tomorrow {time}"
            : Abbreviated(local, "t", culture);
        return $"Draining until {end}. {effect}";
    }

    public const string ShowFewer = "Show fewer";
}
