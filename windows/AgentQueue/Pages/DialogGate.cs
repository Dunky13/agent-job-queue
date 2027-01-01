using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Pages;

/// <summary>
/// One dialog at a time on each root. <see cref="ContentDialog.ShowAsync"/> throws when another dialog is open on the same <see cref="XamlRoot"/>, which ends the app, and two presses
/// can arrive in the same dispatcher turn. A dialog asked for while another is open on its root is not opened: it counts as declined (nothing is done, nothing is said, nothing throws).
/// The window and the quick panel are two roots, so a question in the panel does not decline the window's, nor the other way round. Ask agent, the Queue's confirmations,
/// Learning's questions and the panel's confirmation all go through here.
/// </summary>
internal static class DialogGate
{
    private static readonly HashSet<XamlRoot> Open = [];

    /// <summary>Whether a dialog is open now on this root.</summary>
    public static bool IsOpen(XamlRoot? root) => root is not null && Open.Contains(root);

    /// <summary>Shows the dialog, or answers <see cref="ContentDialogResult.None"/> at once when another one is open on its root.</summary>
    public static async Task<ContentDialogResult> ShowAsync(ContentDialog dialog)
    {
        var root = dialog.XamlRoot;
        if (!Open.Add(root)) return ContentDialogResult.None;
        try
        {
            return await dialog.ShowAsync();
        }
        finally
        {
            _ = Open.Remove(root);
        }
    }
}
