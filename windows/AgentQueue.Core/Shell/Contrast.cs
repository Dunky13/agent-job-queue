namespace AgentQueue.Core.Shell;

/// <summary>A color as the brushes resolve it: channels 0 to 255, alpha 0 to 1.</summary>
public readonly record struct Rgba(double R, double G, double B, double A = 1)
{
    /// <summary>This color drawn over an opaque one.</summary>
    public Rgba Over(Rgba below) => new(R * A + below.R * (1 - A), G * A + below.G * (1 - A), B * A + below.B * (1 - A));
}

/// <summary>WCAG 2 relative luminance and contrast ratio, for the launch check's proof that a meter's parts can be told apart in a theme.</summary>
public static class Contrast
{
    public static double Luminance(Rgba color)
    {
        static double Linear(double channel)
        {
            var value = channel / 255;
            return value <= 0.04045 ? value / 12.92 : Math.Pow((value + 0.055) / 1.055, 2.4);
        }
        return 0.2126 * Linear(color.R) + 0.7152 * Linear(color.G) + 0.0722 * Linear(color.B);
    }

    /// <summary>From 1 (the same lightness) to 21 (black on white); both colors are taken as opaque.</summary>
    public static double Ratio(Rgba a, Rgba b)
    {
        var (high, low) = (Luminance(a), Luminance(b));
        if (high < low) (high, low) = (low, high);
        return (high + 0.05) / (low + 0.05);
    }
}
