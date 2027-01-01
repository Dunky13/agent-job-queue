using System.Drawing;
using System.Drawing.Drawing2D;
using System.Reflection;
using AgentQueue.Core.Mark;
using Microsoft.Win32;

namespace AgentQueue.Tray;

/// <summary>
/// Draws the queue mark for a state as an icon. The shapes are the generated <c>design/mark/*.svg</c> the build
/// embeds; only the color is chosen here, light glyph on a dark taskbar and dark glyph on a light one, following
/// the taskbar theme (<c>SystemUsesLightTheme</c>) and not the app theme.
/// </summary>
internal static class MarkIcon
{
    private static readonly Dictionary<string, IReadOnlyList<MarkShape>> Shapes = [];

    public static bool TaskbarIsLight()
    {
        using var key = Registry.CurrentUser.OpenSubKey(@"Software\Microsoft\Windows\CurrentVersion\Themes\Personalize");
        return key?.GetValue("SystemUsesLightTheme") is not int value || value != 0;
    }

    public static int SmallIconSize() => NativeMethods.GetSystemMetricsForDpi(NativeMethods.SM_CXSMICON, NativeMethods.GetDpiForSystem());

    /// <summary>An icon handle the caller owns and must release with <c>DestroyIcon</c>.</summary>
    public static IntPtr Create(string state, int size, bool darkGlyph)
    {
        var shapes = Load(state);
        using var bitmap = new Bitmap(size, size, System.Drawing.Imaging.PixelFormat.Format32bppArgb);
        using (var graphics = Graphics.FromImage(bitmap))
        {
            graphics.SmoothingMode = SmoothingMode.AntiAlias;
            graphics.Clear(Color.Transparent);
            graphics.ScaleTransform((float)(size / MarkGeometry.Grid), (float)(size / MarkGeometry.Grid));
            // Pure black or white on purpose: the glyph must contrast with the taskbar, which is near-black or near-white,
            // and not follow the app's palette, so a token color would be wrong here.
            using var brush = new SolidBrush(darkGlyph ? Color.Black : Color.White);
            foreach (var shape in shapes)
            {
                using var path = new GraphicsPath(shape.EvenOdd ? FillMode.Alternate : FillMode.Winding);
                foreach (var polygon in shape.Polygons) path.AddPolygon(polygon.Select(p => new PointF((float)p.X, (float)p.Y)).ToArray());
                graphics.FillPath(brush, path);
            }
        }
        return bitmap.GetHicon();
    }

    internal static IReadOnlyList<MarkShape> Load(string state)
    {
        if (Shapes.TryGetValue(state, out var cached)) return cached;
        var name = $"mark.{state}.svg";
        using var stream = Assembly.GetExecutingAssembly().GetManifestResourceStream(name)
            ?? throw new InvalidOperationException($"The mark for the state \"{state}\" is not embedded ({name}).");
        using var reader = new StreamReader(stream);
        return Shapes[state] = MarkGeometry.FromSvg(reader.ReadToEnd());
    }
}
