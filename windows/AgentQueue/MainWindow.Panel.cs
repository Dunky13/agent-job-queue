namespace AgentQueue;

public sealed partial class MainWindow
{
    /// <summary>Shows a job's detail on the Queue page, as a click on its row in the quick panel asks.</summary>
    internal void ShowJob(int id)
    {
        ShowPage("queue");
        queuePage?.ShowJob(id);
    }

#if TEST_HOOKS
    /// <summary>The page the window is on, and the job whose detail is open on the Queue page: what a click in the quick panel is proved to have opened.</summary>
    internal string? SelectedPageId => (Navigation.SelectedItem as Microsoft.UI.Xaml.Controls.NavigationViewItem)?.Tag as string;

    internal int? OpenDetailId => queuePage?.OpenDetailId;
#endif
}
