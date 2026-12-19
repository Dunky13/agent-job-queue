using System.Globalization;

namespace AgentQueue.Core.Shell;

/// <summary>
/// Number words the Mac formats in Swift (<c>durationText</c>, <c>resourceBytes</c>, the fold line). The strings
/// agree with <c>native/tests/fixtures/ui-copy.json</c>, which the tests read.
/// </summary>
public static class Words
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

    public const string ShowFewer = "Show fewer";
}
