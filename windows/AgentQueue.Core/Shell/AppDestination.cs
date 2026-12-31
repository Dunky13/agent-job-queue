namespace AgentQueue.Core.Shell;

/// <summary>
/// The sidebar's pages, in order: three sections and the Settings group (spec section 1, <c>AppDestination</c> in
/// the macOS app). A page that does not apply on Windows keeps its place and explains why.
/// </summary>
public sealed record AppDestination(string Id, string Title, string Subtitle, string Glyph, bool InSettings)
{
    // The glyph is a code point both Segoe MDL2 Assets (Windows 10) and Segoe Fluent Icons (Windows 11) have, chosen to stand where the Mac uses an SF Symbol.
    public static IReadOnlyList<AppDestination> All { get; } =
    [
        new("queue", "Queue", "", "\uE8FD", false), // list.bullet.rectangle: BulletedList
        new("learning", "Learning", "Measured costs, and how future jobs share them.", "\uE9D9", false), // chart.bar.doc.horizontal: Diagnostic
        new("system", "System", "This computer's memory and CPU as the scheduler sees them.", "\uE7F4", false), // gauge: TVMonitor
        new("general", "General", "How Agent Queue starts.", "\uE713", true), // gearshape: Setting
        new("scheduling", "Scheduling", "How many jobs run, and how much of the computer stays free.", "\uE9E9", true), // slider.horizontal.3: Equalizer
        new("agents", "Agents", "Help your coding agents share the heavy-command queue.", "\uE756", true), // terminal: CommandPrompt
        new("phoneAccess", "Phone access", "Open the queue from your phone over your home network or existing VPN.", "\uE8EA", true), // iphone: CellPhone
        new("updates", "About and updates", "The running version and its updates.", "\uE946", true), // info.circle: Info
        new("permissions", "Permissions", "What Windows may ask about, and why.", "\uE72E", true), // hand.raised: Lock
    ];

    public static IEnumerable<AppDestination> Sections => All.Where(d => !d.InSettings);
    public static IEnumerable<AppDestination> Settings => All.Where(d => d.InSettings);
}
