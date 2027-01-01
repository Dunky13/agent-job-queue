using Microsoft.UI.Xaml;

namespace AgentQueue.Pages;

internal sealed partial class QueuePage
{
    /// <summary>
    /// Opens a job's detail beside the page, as a click on its row in the quick panel asks. A page that has not been shown yet does it once it is
    /// (the window shows a page when it is first selected); a job that has left the queue's lists leaves the page as it is.
    /// </summary>
    internal void ShowJob(int id)
    {
        if (!IsLoaded)
        {
            RoutedEventHandler? once = null;
            once = (_, _) =>
            {
                Loaded -= once;
                ShowJob(id);
            };
            Loaded += once;
            return;
        }
        if (shown?.Jobs.FirstOrDefault(job => job.Id == id) is { } job) ShowDetails(job, moveFocus: true);
    }

#if TEST_HOOKS
    internal int? OpenDetailId => detailId;
#endif
}
