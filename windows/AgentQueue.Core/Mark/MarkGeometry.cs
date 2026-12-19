using System.Globalization;
using System.Text.RegularExpressions;
using System.Xml.Linq;

namespace AgentQueue.Core.Mark;

public readonly record struct MarkPoint(double X, double Y);

/// <summary>One filled shape of the mark: closed polygons on the 16-unit grid and the rule that fills them.</summary>
public sealed record MarkShape(IReadOnlyList<IReadOnlyList<MarkPoint>> Polygons, bool EvenOdd);

/// <summary>
/// Reads a generated <c>design/mark/*.svg</c> (filled shapes only, from <c>design/tokens.json</c>) into polygons a
/// platform can fill, so the notification-area icon draws the shared mark and not a copy of its geometry. The
/// generator writes only M, L, H, V, A and Z commands, absolute or relative; anything else is refused.
/// </summary>
public static partial class MarkGeometry
{
    public const double Grid = 16;
    private const double ArcStepRadians = Math.PI / 12;

    public static IReadOnlyList<MarkShape> FromSvg(string svg)
    {
        XDocument document;
        try { document = XDocument.Parse(svg); }
        catch (System.Xml.XmlException error) { throw new FormatException("The mark is not valid SVG: " + error.Message, error); }
        var shapes = new List<MarkShape>();
        foreach (var path in document.Descendants().Where(e => e.Name.LocalName == "path"))
        {
            var data = (string?)path.Attribute("d") ?? throw new FormatException("A mark path has no data.");
            var rule = (string?)path.Attribute("fill-rule") ?? "nonzero";
            if (rule is not ("nonzero" or "evenodd")) throw new FormatException($"Unknown fill rule {rule}.");
            shapes.Add(new MarkShape(Flatten(data), rule == "evenodd"));
        }
        if (shapes.Count == 0) throw new FormatException("The mark has no path.");
        return shapes;
    }

    public static IReadOnlyList<IReadOnlyList<MarkPoint>> Flatten(string data)
    {
        var tokens = Token().Matches(data).Select(m => m.Value).ToList();
        var polygons = new List<IReadOnlyList<MarkPoint>>();
        List<MarkPoint>? current = null;
        MarkPoint at = default, start = default;
        var index = 0;
        char command = ' ';

        double Number()
        {
            if (index >= tokens.Count || !double.TryParse(tokens[index], NumberStyles.Float, CultureInfo.InvariantCulture, out var value))
                throw new FormatException($"Expected a number in mark path data near token {index}.");
            index++;
            return value;
        }

        while (index < tokens.Count)
        {
            if (char.IsLetter(tokens[index][0])) command = tokens[index++][0];
            else if (command is ' ' or 'Z' or 'z') throw new FormatException("Mark path data has a number without a command.");
            var relative = char.IsLower(command);
            switch (char.ToUpperInvariant(command))
            {
                case 'M':
                    {
                        var (x, y) = (Number(), Number());
                        at = relative ? new(at.X + x, at.Y + y) : new(x, y);
                        start = at;
                        current = [at];
                        polygons.Add(current);
                        command = relative ? 'l' : 'L'; // further pairs after a move are lines
                        break;
                    }
                case 'L':
                    {
                        var (x, y) = (Number(), Number());
                        at = relative ? new(at.X + x, at.Y + y) : new(x, y);
                        (current ?? throw new FormatException("A line before any move.")).Add(at);
                        break;
                    }
                case 'H':
                    {
                        var x = Number();
                        at = new(relative ? at.X + x : x, at.Y);
                        (current ?? throw new FormatException("A line before any move.")).Add(at);
                        break;
                    }
                case 'V':
                    {
                        var y = Number();
                        at = new(at.X, relative ? at.Y + y : y);
                        (current ?? throw new FormatException("A line before any move.")).Add(at);
                        break;
                    }
                case 'A':
                    {
                        double rx = Number(), ry = Number(), rotation = Number(), large = Number(), sweep = Number(), x = Number(), y = Number();
                        if (rotation != 0) throw new FormatException("A rotated arc is not part of the mark.");
                        var end = relative ? new MarkPoint(at.X + x, at.Y + y) : new MarkPoint(x, y);
                        AddArc(current ?? throw new FormatException("An arc before any move."), at, end, rx, ry, large != 0, sweep != 0);
                        at = end;
                        break;
                    }
                case 'Z':
                    at = start;
                    current = null;
                    break;
                default:
                    throw new FormatException($"Mark path command {command} is not supported.");
            }
        }
        return polygons;
    }

    // SVG implementation notes F.6.5: the endpoint form of an arc to its center form, then points along it.
    private static void AddArc(List<MarkPoint> into, MarkPoint from, MarkPoint to, double rx, double ry, bool large, bool sweep)
    {
        if (from == to) return;
        rx = Math.Abs(rx);
        ry = Math.Abs(ry);
        if (rx == 0 || ry == 0) { into.Add(to); return; }
        double dx = (from.X - to.X) / 2, dy = (from.Y - to.Y) / 2;
        var lambda = dx * dx / (rx * rx) + dy * dy / (ry * ry);
        if (lambda > 1) { var scale = Math.Sqrt(lambda); rx *= scale; ry *= scale; }
        var numerator = rx * rx * ry * ry - rx * rx * dy * dy - ry * ry * dx * dx;
        var denominator = rx * rx * dy * dy + ry * ry * dx * dx;
        var factor = Math.Sqrt(Math.Max(0, numerator / denominator)) * (large == sweep ? -1 : 1);
        double cxp = factor * rx * dy / ry, cyp = -factor * ry * dx / rx;
        double cx = cxp + (from.X + to.X) / 2, cy = cyp + (from.Y + to.Y) / 2;
        var start = Math.Atan2((dy - cyp) / ry, (dx - cxp) / rx);
        var end = Math.Atan2((-dy - cyp) / ry, (-dx - cxp) / rx);
        var delta = end - start;
        if (sweep && delta < 0) delta += 2 * Math.PI;
        else if (!sweep && delta > 0) delta -= 2 * Math.PI;
        var steps = Math.Max(2, (int)Math.Ceiling(Math.Abs(delta) / ArcStepRadians));
        for (var step = 1; step < steps; step++)
        {
            var angle = start + delta * step / steps;
            into.Add(new MarkPoint(cx + rx * Math.Cos(angle), cy + ry * Math.Sin(angle)));
        }
        into.Add(to);
    }

    [GeneratedRegex(@"[A-Za-z]|[-+]?(?:\d+\.?\d*|\.\d+)(?:[eE][-+]?\d+)?")]
    private static partial Regex Token();
}
