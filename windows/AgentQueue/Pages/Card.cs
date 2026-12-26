using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Pages;

/// <summary>A card: a title with the line under it, then its content, on the surface Windows 11 gives a group of settings.</summary>
internal sealed class Card
{
    public Card(string title)
    {
        var heading = Ui.Text(title, "BodyStrongTextBlockStyle");
        AutomationProperties.SetHeadingLevel(heading, AutomationHeadingLevel.Level2);
        Subtitle = Ui.Secondary("");
        var header = Ui.Column(0);
        header.Children.Add(heading);
        header.Children.Add(Subtitle);
        var column = Ui.Column(Ui.Space(3));
        column.Children.Add(header);
        column.Children.Add(Body);
        Root = new Border { Child = column, Padding = new Thickness(Ui.Space(4)), CornerRadius = Ui.Radius("M"), Style = Ui.Style("AqRowCardStyle") };
    }

    public Border Root { get; }
    public StackPanel Body { get; } = Ui.Column(Ui.Space(3));
    public TextBlock Subtitle { get; }
}
