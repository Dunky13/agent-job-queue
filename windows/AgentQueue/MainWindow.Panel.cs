namespace AgentQueue;

public sealed partial class MainWindow
{
    /// <summary>Shows a job's detail on the Queue page, as a click on its row in the quick panel asks.</summary>
    internal void ShowJob(int id)
    {
        ShowPage("queue");
        queuePage?.ShowJob(id);
    }
}
