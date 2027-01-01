using System.Globalization;

namespace AgentQueue.Core.Shell;

/// <summary>
/// The main window's size and place across restarts, as the Mac keeps them: its size and place while neither maximized nor minimized, and whether it was maximized,
/// written in the app's own state. It comes back on the monitor it was on with its caption in reach.
/// </summary>
public static class WindowPlacement
{
    // A snapped window's invisible border sits this far outside its work area.
    private const int Border = 8;
    private const int Smallest = 100;

    /// <summary>A frame as it is kept: left, top, width and height in physical pixels, then "maximized" when it was.</summary>
    public static string Write(ScreenRect frame, bool maximized = false) =>
        string.Create(CultureInfo.InvariantCulture, $"{frame.Left} {frame.Top} {frame.Width} {frame.Height}") + (maximized ? " maximized" : "");

    /// <summary>
    /// The saved frame on the work area it is most on, made to fit it and moved wholly into it; null when the text is not a frame or no monitor has any of it,
    /// which leaves the window centred at its usual size.
    /// </summary>
    public static (ScreenRect Frame, bool Maximized)? Restore(string? saved, IEnumerable<ScreenRect> workAreas)
    {
        var parts = saved?.Split(' ', StringSplitOptions.RemoveEmptyEntries | StringSplitOptions.TrimEntries) ?? [];
        var maximized = parts.Length == 5 && parts[4] == "maximized";
        var n = new int[4];
        if (parts.Length != 4 && !maximized) return null;
        for (var i = 0; i < 4; i++)
        {
            // The bound is far past any desktop and keeps the sums below from overflowing.
            if (!int.TryParse(parts[i], NumberStyles.AllowLeadingSign, CultureInfo.InvariantCulture, out n[i]) || Math.Abs((long)n[i]) > 1_000_000) return null;
        }
        var (left, top, width, height) = (n[0], n[1], n[2], n[3]);
        if (width < Smallest || height < Smallest) return null;
        long Shown(ScreenRect work) =>
            (long)Math.Max(0, Math.Min(left + width, work.Right) - Math.Max(left, work.Left)) * Math.Max(0, Math.Min(top + height, work.Bottom) - Math.Max(top, work.Top));
        var areas = workAreas.ToList();
        if (areas.Count == 0) return null;
        var work = areas.MaxBy(Shown);
        if (Shown(work) == 0) return null;
        (width, height) = (Math.Min(width, work.Width), Math.Min(height, work.Height));
        left = Math.Clamp(left, work.Left - Border, work.Right - width + Border);
        top = Math.Clamp(top, work.Top - Border, work.Bottom - height + Border);
        return (new ScreenRect(left, top, left + width, top + height), maximized);
    }
}
