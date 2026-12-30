using System.Text;

namespace AgentQueue.Core.Cli;

/// <summary>
/// What a controller's raw output may say of a password: never the password, nor any run of four or more of its characters (a controller that echoes
/// it cut off, or in pieces); a password shorter than four is replaced whole. One pass over the text, linear in it and in the password. Go's own
/// sentences are not passed through this: Go never echoes the password (a Go test pins it), and replacing letters in them garbles the only feedback
/// on a refused password.
/// </summary>
public static class PasswordRedaction
{
    private const int Run = 4;
    public const string Mark = "[redacted]";

    public static string Redact(string text, string password) => Redact(text, password, out _);

    /// <summary>As above, and says how many windows of the text were looked up in the password's set: one for each position, however long either is (the tests hold the cost to that).</summary>
    public static string Redact(string text, string password, out long windowLookups)
    {
        windowLookups = 0;
        var secret = password.EnumerateRunes().ToArray();
        if (secret.Length == 0 || text.Length == 0) return text;
        var characters = text.EnumerateRunes().ToArray();
        var width = Math.Min(secret.Length, Run);
        // A short password is one window; a longer one is every window of four of its characters.
        var windows = new HashSet<string>(StringComparer.Ordinal);
        for (var start = 0; start + width <= secret.Length; start++) windows.Add(Window(secret, start, width));
        var covered = new bool[characters.Length];
        for (var start = 0; start + width <= characters.Length; start++)
        {
            windowLookups++;
            if (!windows.Contains(Window(characters, start, width))) continue;
            for (var i = start; i < start + width; i++) covered[i] = true;
        }
        var result = new StringBuilder(text.Length);
        for (var i = 0; i < characters.Length; i++)
        {
            if (!covered[i]) result.Append(characters[i].ToString());
            else if (i == 0 || !covered[i - 1]) result.Append(Mark);
        }
        return result.ToString();
    }

    private static string Window(Rune[] runes, int start, int width)
    {
        var builder = new StringBuilder(width * 2);
        for (var i = start; i < start + width; i++) builder.Append(runes[i].ToString());
        return builder.ToString();
    }
}
