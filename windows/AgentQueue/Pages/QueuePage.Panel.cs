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

    /// <summary>Brings Finished to the top of the lists, as the Mac does for the panel's failed count.</summary>
    internal void ShowFinished()
    {
        if (!IsLoaded)
        {
            RoutedEventHandler? once = null;
            once = (_, _) =>
            {
                Loaded -= once;
                ShowFinished();
            };
            Loaded += once;
            return;
        }
        // The panel's question about what is on screen goes, as the Mac declines it, and so does a detail that stands where the lists are.
        asking?.Hide();
        if (InspectorIsAPage) CloseDetails();
        // The controls may move into or out of the lists as the page comes back: that happens before the distance is measured.
        UpdateLayout();
        PlaceHead();
        UpdateLayout();
        var top = finished.Root.TransformToVisual(body).TransformPoint(new Windows.Foundation.Point(0, 0)).Y;
        _ = lists.ChangeView(null, top, null, disableAnimation: true);
    }

#if TEST_HOOKS
    /// <summary>Whether Finished is at the top of the lists, or as near as the list's length lets it be.</summary>
    internal bool FinishedAtTop
    {
        get
        {
            UpdateLayout();
            var top = finished.Root.TransformToVisual(body).TransformPoint(new Windows.Foundation.Point(0, 0)).Y;
            return Math.Abs(lists.VerticalOffset - Math.Min(top, lists.ScrollableHeight)) < 2;
        }
    }

    internal double ListsOffset => lists.VerticalOffset;

    internal int? OpenDetailId => detailId;
#endif
}
