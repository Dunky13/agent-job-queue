using System.Globalization;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>The unit of the memory minimum.</summary>
public enum MemoryUnit { Gib, Mib }

/// <summary>Why a number typed in a field was not taken.</summary>
public enum NumberRefusal
{
    /// <summary>Not a positive number: Go's own sentence for the field says so.</summary>
    Invalid,

    /// <summary>"1,024" or "1.024" could be a thousand or a fraction: nothing is guessed, and the text says how to write each.</summary>
    Ambiguous,
}

/// <summary>
/// The decimal sign a person writes: what numbers are shown with (a point or a comma, the one their region uses, a point for any other) and any other sign their region uses,
/// which they may type and which is read as a decimal point. Nothing else is a sign.
/// </summary>
public readonly record struct DecimalSign(string Shown, char? Also = null)
{
    public static implicit operator DecimalSign(string shown) => new(shown);

    public static DecimalSign Of(CultureInfo culture)
    {
        var own = culture.NumberFormat.NumberDecimalSeparator;
        return new(own == "," ? "," : ".", own.Length == 1 && own[0] is not ('.' or ',') && !char.IsDigit(own[0]) && !char.IsWhiteSpace(own[0]) ? own[0] : null);
    }
}

/// <summary>
/// The numbers of the corrections fields (the same rules as the Mac's <c>LearningNumbers</c> and Linux's <c>learning_change.rs</c>), without a guess. A number is read from what was typed and
/// never from a locale's idea of it: only digits and one decimal sign, a point or a comma, are taken. A separator followed by exactly three digits after a whole part of one
/// to three digits that is not zero can mean a thousand as well as a fraction ("1,024", "12.288"), so it is refused with a hint and never read either way ("0,125" and "1,5"
/// are fractions). What is shown follows the person's decimal sign (a Dutch person is shown a comma), and is never a text this parser refuses: a fraction of exactly three
/// digits after a whole part that is not zero gets a fourth ("1.125" is shown "1.1250"). An untouched field is not read at all: the page sends Go's exact number back.
/// </summary>
public static class LearningNumbers
{
    public const string AmbiguousHint = "‘{}’ could mean a thousand or a fraction. Write a thousand as {}, and the fraction with another digit, as {}.";

    public static double Bytes(MemoryUnit unit) => unit == MemoryUnit.Gib ? 1_073_741_824.0 : 1_048_576.0;

    public static string Name(MemoryUnit unit) => unit == MemoryUnit.Gib ? "GiB" : "MiB";

    /// <summary>The decimal sign this person writes.</summary>
    public static DecimalSign Sign(CultureInfo culture) => DecimalSign.Of(culture);

    // "1,024" or "12.288": one to three digits, a separator and exactly three digits (a whole part of four digits or more, or none but zeros, cannot).
    private static bool CouldBeAThousand(string text)
    {
        var at = text.IndexOfAny(['.', ',']);
        if (at < 0) return false;
        var whole = text[..at].TrimStart('0');
        return text.Length - at - 1 == 3 && whole.Length is >= 1 and <= 3;
    }

    /// <summary>A number as a field holds it: no grouping, no exponent, at most twelve decimals, in the person's decimal sign, and never a text <see cref="Parse"/> refuses.</summary>
    public static string Text(double value, DecimalSign sign)
    {
        static string Trim(string text) => text.Contains('.', StringComparison.Ordinal) ? text.TrimEnd('0').TrimEnd('.') : text;
        var text = Trim(value.ToString("0.000000000000", CultureInfo.InvariantCulture));
        // Smaller than twelve decimals can say: the whole of it, never an exponent.
        if (text == "0" && value > 0) text = Trim(value.ToString("0." + new string('0', 30), CultureInfo.InvariantCulture));
        if (CouldBeAThousand(text)) text += "0";
        return text.Replace(".", sign.Shown, StringComparison.Ordinal);
    }

    /// <summary>A number typed in a field: blank is automatic (null). A refusal says which kind; a value is positive and finite.</summary>
    public static (double? Value, NumberRefusal? Refusal) Parse(string text, DecimalSign sign = default)
    {
        var trimmed = Typed(text, sign);
        if (trimmed.Length == 0) return (null, null);
        if (!trimmed.All(c => char.IsAsciiDigit(c) || c is '.' or ',') || trimmed.Count(c => c is '.' or ',') > 1 || !trimmed.Any(char.IsAsciiDigit)) return (null, NumberRefusal.Invalid);
        if (CouldBeAThousand(trimmed)) return (null, NumberRefusal.Ambiguous);
        return double.TryParse(trimmed.Replace(',', '.'), NumberStyles.AllowDecimalPoint, CultureInfo.InvariantCulture, out var value) && double.IsFinite(value) && value > 0
            ? (value, null)
            : (null, NumberRefusal.Invalid);
    }

    // What was typed with the person's own other sign is the same text with a point.
    private static string Typed(string text, DecimalSign sign) => sign.Also is { } also ? text.Trim().Replace(also, '.') : text.Trim();

    /// <summary>What a number that could be read two ways says: how to write a thousand and how to write the fraction, in the person's decimal sign.</summary>
    public static string Hint(string typed, DecimalSign sign)
    {
        var text = Typed(typed, sign);
        var thousand = new string(text.Where(char.IsAsciiDigit).ToArray());
        var fraction = text.Replace(".", sign.Shown, StringComparison.Ordinal).Replace(",", sign.Shown, StringComparison.Ordinal) + "0";
        return Words.Fill(AmbiguousHint, text, thousand, fraction);
    }

    /// <summary>
    /// The unit's new text for the memory field: an untouched field is the stored number in the new unit, a number the person typed is converted as it is; text that is not a
    /// number is left as it is (null). The stored number is exact, never the text that showed it.
    /// </summary>
    public static string? SwitchUnit(LearningProfile profile, string text, MemoryUnit from, MemoryUnit to, DecimalSign sign)
    {
        string? Shown(MemoryUnit unit) => profile.MemoryFloorBytes is { } bytes ? Text(bytes / Bytes(unit), sign) : null;
        if (Shown(from) is { } untouched && text.Trim() == untouched) return Shown(to);
        return Parse(text, sign) is ({ } value, null) ? Text(value * Bytes(from) / Bytes(to), sign) : null;
    }
}
