using AgentQueue.Core.Shell;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Pages;

/// <summary>The page header every page shares: the title and, where the Mac shows one, its subtitle.</summary>
internal static class PageScaffold
{
    public static Grid Header(AppDestination page, UIElement? trailing = null)
    {
        var grid = new Grid { ColumnSpacing = Ui.Space(3) };
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var titles = Ui.Column(Ui.Space(1));
        var title = Ui.Text(page.Title, "TitleTextBlockStyle");
        Microsoft.UI.Xaml.Automation.AutomationProperties.SetHeadingLevel(title, Microsoft.UI.Xaml.Automation.Peers.AutomationHeadingLevel.Level1);
        titles.Children.Add(title);
        if (page.Subtitle.Length > 0) titles.Children.Add(Ui.Secondary(page.Subtitle, caption: false));
        grid.Children.Add(titles);
        if (trailing is not null)
        {
            Grid.SetColumn((FrameworkElement)trailing, 1);
            grid.Children.Add(trailing);
        }
        return grid;
    }

    /// <summary>A page whose feature port is still to come: it keeps its place and says so.</summary>
    public static UIElement Placeholder(AppDestination page, UIElement? action = null)
    {
        var column = Ui.Column(Ui.Space(4));
        column.Padding = new Thickness(Ui.Space(5));
        column.MaxWidth = (double)Ui.Resources["AqContentWidth"];
        column.HorizontalAlignment = HorizontalAlignment.Left;
        column.Children.Add(Header(page));
        column.Children.Add(Ui.Text("This page is not available in this build of Agent Queue for Windows yet.", "BodyTextBlockStyle"));
        if (action is not null) column.Children.Add(action);
        return new ScrollViewer { Content = column };
    }
}
