using AgentQueue.Core.Mark;

namespace AgentQueue.Core.Tests;

public class MarkTests
{
    private static string Svg(string state) => File.ReadAllText(Path.Combine(Repository.Root, "design", "mark", state + ".svg"));

    public static TheoryData<string> States => ["idle", "running", "paused", "draining", "attention"];

    [Theory]
    [MemberData(nameof(States))]
    public void EveryGeneratedStateFlattensInsideTheGrid(string state)
    {
        var shapes = MarkGeometry.FromSvg(Svg(state));
        Assert.NotEmpty(shapes);
        foreach (var point in shapes.SelectMany(s => s.Polygons).SelectMany(p => p))
        {
            Assert.InRange(point.X, -0.5, MarkGeometry.Grid + 0.5);
            Assert.InRange(point.Y, -0.5, MarkGeometry.Grid + 0.5);
        }
        Assert.All(shapes.SelectMany(s => s.Polygons), polygon => Assert.True(polygon.Count >= 3));
    }

    [Fact]
    public void SolidStatesFillTheirPlateWithHolesAndTheOutlineDoesNot()
    {
        Assert.Contains(MarkGeometry.FromSvg(Svg("paused")), s => s.EvenOdd);
        Assert.Contains(MarkGeometry.FromSvg(Svg("attention")), s => s.EvenOdd);
        Assert.DoesNotContain(MarkGeometry.FromSvg(Svg("idle")), s => s.EvenOdd);
        Assert.True(MarkGeometry.FromSvg(Svg("draining"))[0].Polygons.Count > MarkGeometry.FromSvg(Svg("idle"))[0].Polygons.Count);
    }

    [Fact]
    public void ARoundCapIsACircleOfItsRadius()
    {
        var circle = MarkGeometry.Flatten("M1.25 8 a0.75 0.75 0 1 0 1.5 0 a0.75 0.75 0 1 0 -1.5 0 Z").Single();
        Assert.All(circle.Skip(1), p => Assert.Equal(0.75, Math.Sqrt(((p.X - 2) * (p.X - 2)) + ((p.Y - 8) * (p.Y - 8))), 3));
    }

    [Theory]
    [InlineData("M0 0 C1 1 2 2 3 3")]
    [InlineData("L1 1")]
    [InlineData("M0 0 1")]
    [InlineData("M0 0 A1 1 30 0 0 2 0")]
    public void UnsupportedPathDataIsRefused(string data)
    {
        Assert.Throws<FormatException>(() => MarkGeometry.Flatten(data));
    }
}
