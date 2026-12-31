using System.Globalization;
using AgentQueue.Core.Contract;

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

    /// <summary>"1.25 GiB": up to two decimals, rounded away from zero (the Mac's <c>resourceBytes</c>), in the culture's own number format.</summary>
    public static string Gibibytes(double bytes, CultureInfo culture) =>
        Math.Round(bytes / 1_073_741_824, 2, MidpointRounding.AwayFromZero).ToString("0.##", culture) + " GiB";

    /// <summary>The busy cores of the machine's total, "2.5/8 cores": one decimal, rounded away from zero (the Mac's <c>cpuLoad</c>).</summary>
    public static string CpuLoad(double busy, double cores, CultureInfo culture) =>
        $"{Math.Round(busy, 1, MidpointRounding.AwayFromZero).ToString("0.0", culture)}/{((long)cores).ToString(culture)} cores";

    /// <summary>"9%": a share from 0 to 1 in whole percents, halves away from zero, in the culture's own percent format (the Mac's <c>percent</c>).</summary>
    public static string Percent(double share, CultureInfo culture) =>
        Math.Round(share, 2, MidpointRounding.AwayFromZero).ToString("P0", culture);

    /// <summary>"1 kill", "3 kills": the Mac's <c>learningPlural</c>; <paramref name="plural"/> is the word for more than one.</summary>
    public static string Plural(long count, string word, string plural, CultureInfo culture) => $"{count.ToString("N0", culture)} {(count == 1 ? word : plural)}";

    /// <summary>Fills a shared-copy template: each <c>{}</c> in turn takes the next argument, as the Mac's <c>\(...)</c> interpolations do.</summary>
    public static string Fill(string template, params string[] arguments)
    {
        var parts = template.Split("{}");
        var text = new System.Text.StringBuilder(parts[0]);
        for (var i = 1; i < parts.Length; i++) text.Append(i - 1 < arguments.Length ? arguments[i - 1] : "{}").Append(parts[i]);
        return text.ToString();
    }

    /// <summary>
    /// The Mac's words for the machine and what every other platform says in their place (<c>platformWords</c> in the shared copy; Go words
    /// its own sentences the same way, so the pairs are the same).
    /// </summary>
    public static readonly IReadOnlyList<(string Mac, string Other)> PlatformPairs =
        [("This Mac", "This computer"), ("this Mac", "this computer"), ("The Mac", "The computer"), ("the Mac", "the computer")];

    /// <summary>The Mac's static copy in this platform's words.</summary>
    public static string Platform(string text) => PlatformPairs.Aggregate(text, (current, pair) => current.Replace(pair.Mac, pair.Other, StringComparison.Ordinal));

    public static string MoreWaiting(int count) => $"Show {count} more waiting";

    /// <summary>
    /// "finished 4:33 PM" for today and "finished Dec 18, 2026 at 4:33 PM" for another day (the Mac's abbreviated date, "at" and
    /// the short time), in the culture's own date order and clock. The date and the time are formatted apart: in a custom pattern a lone <c>t</c> is only the
    /// first letter of the AM/PM designator.
    /// </summary>
    public static string FinishedAt(DateTimeOffset finished, DateTime today, CultureInfo culture) => FinishedAt(finished, today, culture, TimeZoneInfo.Local);

    /// <summary>The same in a given time zone (the tests fix one).</summary>
    public static string FinishedAt(DateTimeOffset finished, DateTime today, CultureInfo culture, TimeZoneInfo zone)
    {
        var local = TimeZoneInfo.ConvertTime(finished, zone);
        if (local.Date == today.Date) return "finished " + local.ToString("t", culture);
        return "finished " + Abbreviated(local, "t", culture);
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
    public static string Timestamp(string value, CultureInfo culture) => Timestamp(value, culture, TimeZoneInfo.Local);

    /// <summary>The same in a given time zone (the tests fix one).</summary>
    public static string Timestamp(string value, CultureInfo culture, TimeZoneInfo zone) =>
        TryMoment(value) is { } moment ? Abbreviated(TimeZoneInfo.ConvertTime(moment, zone), "T", culture) : value;

    internal static DateTimeOffset? TryMoment(string? value) =>
        value is not null && DateTimeOffset.TryParse(value, CultureInfo.InvariantCulture, DateTimeStyles.None, out var moment) ? moment : null;

    // The date as the Mac writes it: English copy, so the month is the English abbreviation on every platform; the order is the
    // locale's (month first where it is month-day-year, else day then month; a year-first locale writes day, month, year); then "at" and
    // the time in the culture's own clock. The date is built from the order alone, not from the culture's long pattern, whose words and
    // literals differ between Windows and ICU. The two parts are formatted apart: in a custom pattern a lone t is only the first letter
    // of the AM/PM designator.
    private static string Abbreviated(DateTimeOffset local, string timeFormat, CultureInfo culture) => $"{AbbreviatedDate(local, culture)} at {local.ToString(timeFormat, culture)}";

    /// <summary>"Dec 20, 2026" or "20 Dec 2026": the Mac's abbreviated date with no time, in a given time zone (<c>date: .abbreviated, time: .omitted</c>).</summary>
    public static string Day(DateTimeOffset moment, CultureInfo culture, TimeZoneInfo zone) => AbbreviatedDate(TimeZoneInfo.ConvertTime(moment, zone), culture);

    /// <summary>"Dec 20, 2026 at 3:04 PM": the abbreviated date and the shortened time (<c>date: .abbreviated, time: .shortened</c>), in a given time zone.</summary>
    public static string DayAndTime(DateTimeOffset moment, CultureInfo culture, TimeZoneInfo zone) => Abbreviated(TimeZoneInfo.ConvertTime(moment, zone), "t", culture);

    private static string AbbreviatedDate(DateTimeOffset local, CultureInfo culture)
    {
        // Only the pattern's date tokens count: quoted literals and escaped characters are dropped, and the weekday (ddd, dddd) is not the day.
        var order = System.Text.RegularExpressions.Regex.Replace(culture.DateTimeFormat.ShortDatePattern, @"'(?:[^'\\]|\\.)*'|""(?:[^""\\]|\\.)*""|\\.", " ");
        int Of(string token) => System.Text.RegularExpressions.Regex.Match(order, token) is { Success: true } found ? found.Index : int.MaxValue;
        var (day, month, year) = (Of("(?<!d)dd?(?!d)"), Of("M+"), Of("y+"));
        var monthName = CultureInfo.InvariantCulture.DateTimeFormat.GetAbbreviatedMonthName(local.Month);
        var monthFirst = month < day && month < year;
        return monthFirst
            ? $"{monthName} {local.Day.ToString(CultureInfo.InvariantCulture)}, {local.Year.ToString(CultureInfo.InvariantCulture)}"
            : $"{local.Day.ToString(CultureInfo.InvariantCulture)} {monthName} {local.Year.ToString(CultureInfo.InvariantCulture)}";
    }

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
