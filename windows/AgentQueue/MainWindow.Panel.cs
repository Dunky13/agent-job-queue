namespace AgentQueue;

public sealed partial class MainWindow
{
    /// <summary>Shows a job's detail on the Queue page, as a click on its row in the quick panel asks.</summary>
    internal void ShowJob(int id)
    {
        ShowPage("queue");
        queuePage?.ShowJob(id);
    }

    /// <summary>The Queue page at Finished, as the panel's "N failed recently" asks.</summary>
    internal void ShowFinished()
    {
        ShowPage("queue");
        queuePage?.ShowFinished();
    }

#if TEST_HOOKS
    internal bool FinishedAtTop => queuePage?.FinishedAtTop ?? false;

    internal bool DetailIsAPage => queuePage?.InspectorIsAPage ?? false;

    internal double ListsOffset => queuePage?.ListsOffset ?? 0;

    /// <summary>The badge on Queue and the item's name, which the launch check reads.</summary>
    internal object QueueBadgeShown()
    {
        var item = Navigation.MenuItems.OfType<Microsoft.UI.Xaml.Controls.NavigationViewItem>().First(i => (string)i.Tag == "queue");
        return new { Value = item.InfoBadge?.Value, Name = Microsoft.UI.Xaml.Automation.AutomationProperties.GetName(item) };
    }

    /// <summary>The page the window is on, and the job whose detail is open on the Queue page: what a click in the quick panel is proved to have opened.</summary>
    internal string? SelectedPageId => (Navigation.SelectedItem as Microsoft.UI.Xaml.Controls.NavigationViewItem)?.Tag as string;

    internal int? OpenDetailId => queuePage?.OpenDetailId;
#endif
}
