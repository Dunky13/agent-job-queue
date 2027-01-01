using System.Globalization;

namespace AgentQueue.Core.Shell;

/// <summary>
/// The main window's size and place across restarts, as the Mac keeps them: written as four numbers in the app's own state, and put back only where a
/// monitor still is, so a window is never restored where nobody can reach it.
/// </summary>
public static class WindowPlacement
{
    // How much of the window's top strip must be on a monitor for a person to drag it back.
    private const int Grip = 100, Caption = 32;

    /// <summary>A frame as it is kept: left, top, width and height in physical pixels.</summary>
    public static string Write(ScreenRect frame) => string.Create(CultureInfo.InvariantCulture, $"{frame.Left} {frame.Top} {frame.Width} {frame.Height}");

    /// <summary>The saved frame made to fit the work area its top strip is on; null when the text is not a frame or no monitor is there.</summary>
    public static ScreenRect? Restore(string? saved, IEnumerable<ScreenRect> workAreas)
    {
        var parts = saved?.Split(' ', StringSplitOptions.RemoveEmptyEntries | StringSplitOptions.TrimEntries) ?? [];
        var n = new int[4];
        if (parts.Length != 4) return null;
        for (var i = 0; i < 4; i++)
        {
            // The bound is far past any desktop and keeps the sums below from overflowing.
            if (!int.TryParse(parts[i], NumberStyles.AllowLeadingSign, CultureInfo.InvariantCulture, out n[i]) || Math.Abs((long)n[i]) > 1_000_000) return null;
        }
        var (left, top, width, height) = (n[0], n[1], n[2], n[3]);
        if (width < Grip || height < Caption) return null;
        foreach (var work in workAreas)
        {
            var across = Math.Min(left + width, work.Right) - Math.Max(left, work.Left);
            // A window snapped to the top edge sits a few pixels above its work area.
            if (across < Grip || top < work.Top - Caption / 2 || top > work.Bottom - Caption) continue;
            return new ScreenRect(left, top, left + Math.Min(width, work.Width), top + Math.Min(height, work.Height));
        }
        return null;
    }
}
